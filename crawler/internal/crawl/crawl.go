// Package crawl walks the P2P network breadth-first: probe every known
// endpoint, add the addresses it gossips, repeat until nothing new is found.
package crawl

import (
	"context"
	"log/slog"
	"net"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/gcash/bchd/wire"

	"github.com/bch-nodemap/bch-nodemap/crawler/internal/network"
	"github.com/bch-nodemap/bch-nodemap/crawler/internal/probe"
)

type Config struct {
	Net     network.Params
	Workers int
	Probe   probe.Options
	Direct  probe.Dialer
	Tor     probe.Dialer // nil disables .onion probing
	// Onion probes run on their own small pool: one Tor client builds a
	// circuit per onion service, and hundreds at once would time each other
	// out. They also get a longer dial timeout and more than one attempt,
	// because a first circuit often fails or takes tens of seconds.
	TorWorkers     int           // concurrent .onion probes (at least 1)
	TorDialTimeout time.Duration // replaces Probe.DialTimeout for .onion; 0 keeps it
	TorAttempts    int           // tries per .onion endpoint (at least 1)
	// TorBudget bounds the time spent on .onion endpoints, counted from the
	// start of the crawl; 0 means no limit. A dead onion address costs up to
	// TorAttempts dial timeouts, and addresses are free to gossip, so without
	// it one peer announcing a thousand made-up ones would hold a crawl up for
	// hours. Endpoints still queued when it runs out are skipped. Those the
	// crawl started from are queued first, so known nodes are probed before
	// newly gossiped addresses.
	TorBudget    time.Duration
	MaxAddrAge   time.Duration // ignore gossiped addresses older than this
	MaxEndpoints int           // safety cap on the crawl set
	AllowPrivate bool          // accept private/loopback addresses (regtest)
	// ExcludeUserAgents drops nodes whose user agent contains any of these
	// strings (e.g. eCash nodes that share the BCH network magic). Their
	// gossip is not followed either.
	ExcludeUserAgents []string
	// Nodes that fail the probe's chain check (Probe.ChainCheck) are dropped
	// the same way, whatever user agent they advertise.
}

type Endpoint struct {
	Host string // IP literal or onion/i2p hostname
	Port uint16
	Net  string // ipv4 | ipv6 | onion | i2p | cjdns
}

func (e Endpoint) String() string { return net.JoinHostPort(e.Host, strconv.Itoa(int(e.Port))) }

type Reachable struct {
	Endpoint
	*probe.Result
}

type Result struct {
	Started    time.Time
	Duration   time.Duration
	Reachable  []Reachable
	Discovered int            // distinct endpoints learned (probed or not)
	Excluded   map[string]int // user agent -> count, reachable but filtered
	TorSkipped int            // .onion endpoints not probed because TorBudget ran out
}

// Run crawls from the given starting endpoints until the frontier is empty.
func Run(ctx context.Context, cfg Config, start []Endpoint) *Result {
	res := &Result{Started: time.Now(), Excluded: map[string]int{}}

	var (
		mu      sync.Mutex
		seen    = map[Endpoint]bool{}
		pending sync.WaitGroup
		queue   = make(chan Endpoint, cfg.MaxEndpoints)
		// .onion endpoints wait here so they never hold up a clearnet worker
		torQueue chan Endpoint
	)
	if cfg.Tor != nil {
		torQueue = make(chan Endpoint, cfg.MaxEndpoints)
	}
	torCtx := ctx
	if cfg.TorBudget > 0 {
		var cancel context.CancelFunc
		torCtx, cancel = context.WithTimeout(ctx, cfg.TorBudget)
		defer cancel()
	}

	enqueue := func(e Endpoint) {
		mu.Lock()
		defer mu.Unlock()
		if seen[e] || len(seen) >= cfg.MaxEndpoints {
			return
		}
		seen[e] = true
		if e.Net == "i2p" || e.Net == "cjdns" || (e.Net == "onion" && cfg.Tor == nil) {
			return // recorded as discovered, but we have no transport for it
		}
		pending.Add(1)
		if e.Net == "onion" {
			torQueue <- e
		} else {
			queue <- e
		}
	}

	for _, e := range start {
		enqueue(e)
	}

	var workers sync.WaitGroup
	work := func(ctx context.Context, n int, q <-chan Endpoint) {
		for range n {
			workers.Add(1)
			go func() {
				defer workers.Done()
				for e := range q {
					if e.Net == "onion" && ctx.Err() != nil {
						mu.Lock()
						res.TorSkipped++
						mu.Unlock()
					} else {
						visit(ctx, cfg, e, res, &mu, enqueue)
					}
					pending.Done()
				}
			}()
		}
	}
	work(ctx, cfg.Workers, queue)
	if cfg.Tor != nil {
		work(torCtx, max(cfg.TorWorkers, 1), torQueue)
	}

	pending.Wait()
	close(queue)
	if torQueue != nil {
		close(torQueue)
	}
	workers.Wait()

	res.Discovered = len(seen)
	res.Duration = time.Since(res.Started)
	return res
}

func visit(ctx context.Context, cfg Config, e Endpoint, res *Result, mu *sync.Mutex, enqueue func(Endpoint)) {
	if ctx.Err() != nil {
		return
	}
	dialer, opts, attempts := cfg.Direct, cfg.Probe, 1
	if e.Net == "onion" {
		dialer, attempts = cfg.Tor, max(cfg.TorAttempts, 1)
		if cfg.TorDialTimeout > 0 {
			opts.DialTimeout = cfg.TorDialTimeout
		}
	}
	var (
		r   *probe.Result
		err error
	)
	for range attempts {
		if r, err = probe.Probe(ctx, dialer, e.String(), opts); r != nil || ctx.Err() != nil {
			break
		}
	}
	if r == nil {
		slog.Debug("unreachable", "addr", e, "err", err)
		return
	}
	r.UserAgent = cleanUserAgent(r.UserAgent)

	for _, s := range cfg.ExcludeUserAgents {
		if strings.Contains(r.UserAgent, s) {
			mu.Lock()
			res.Excluded[r.UserAgent]++
			mu.Unlock()
			return
		}
	}

	if r.Chain == probe.ChainOther {
		mu.Lock()
		res.Excluded[r.UserAgent+" (other chain)"]++
		mu.Unlock()
		return
	}

	mu.Lock()
	res.Reachable = append(res.Reachable, Reachable{Endpoint: e, Result: r})
	mu.Unlock()

	cutoff := time.Now().Add(-cfg.MaxAddrAge)
	for _, na := range r.Addrs {
		if na.Timestamp.Before(cutoff) {
			continue
		}
		if ne, ok := endpointFrom(na, cfg.AllowPrivate); ok {
			enqueue(ne)
		}
	}
}

func endpointFrom(na *wire.NetAddressV2, allowPrivate bool) (Endpoint, bool) {
	if na.Port == 0 {
		return Endpoint{}, false
	}
	switch na.Network {
	case wire.NetworkIPv4, wire.NetworkIPv6:
		ip, ok := netip.AddrFromSlice(na.IP())
		if !ok {
			return Endpoint{}, false
		}
		ip = ip.Unmap()
		if !allowPrivate && !Routable(ip) {
			return Endpoint{}, false
		}
		n := "ipv4"
		if ip.Is6() {
			n = "ipv6"
		}
		return Endpoint{Host: ip.String(), Port: na.Port, Net: n}, true
	case wire.NetworkTorV3:
		return Endpoint{Host: na.Host(), Port: na.Port, Net: "onion"}, true
	case wire.NetworkI2P:
		return Endpoint{Host: na.Host(), Port: na.Port, Net: "i2p"}, true
	case wire.NetworkCJDNS:
		return Endpoint{Host: na.Host(), Port: na.Port, Net: "cjdns"}, true
	}
	return Endpoint{}, false // Tor v2 and unknown networks
}

var nonRoutable = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("198.51.100.0/24"),
	netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("2001:db8::/32"),
	netip.MustParsePrefix("2001::/32"), // Teredo
	netip.MustParsePrefix("2002::/16"), // 6to4
	netip.MustParsePrefix("64:ff9b::/96"),
	netip.MustParsePrefix("fc00::/7"), // also covers CJDNS fc00::/8 as IPv6
}

// Routable reports whether ip is a public unicast address.
func Routable(ip netip.Addr) bool {
	if !ip.IsGlobalUnicast() || ip.IsPrivate() {
		return false
	}
	for _, p := range nonRoutable {
		if p.Contains(ip) {
			return false
		}
	}
	return true
}

// cleanUserAgent makes a peer-supplied user agent safe to store and show. It is
// arbitrary bytes from the network: Postgres rejects NUL and invalid UTF-8 in
// text, which would fail the whole snapshot's COPY, so one hostile node could
// stop every snapshot. Invalid UTF-8 becomes U+FFFD and control characters
// (NUL included) are dropped. The wire decoder already caps the length.
func cleanUserAgent(ua string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, strings.ToValidUTF8(ua, "�"))
}
