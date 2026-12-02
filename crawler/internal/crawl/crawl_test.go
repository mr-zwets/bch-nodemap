package crawl

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"sync"
	"testing"
	"time"

	"github.com/gcash/bchd/wire"
)

func TestRoutable(t *testing.T) {
	cases := map[string]bool{
		"1.2.3.4":        true,
		"2a01:4f8::1":    true,
		"10.0.0.1":       false,
		"192.168.1.1":    false,
		"127.0.0.1":      false,
		"100.64.1.1":     false, // CGNAT
		"203.0.113.9":    false, // TEST-NET-3
		"0.1.2.3":        false,
		"::1":            false,
		"fe80::1":        false,
		"fd00::1":        false,
		"2001:db8::1":    false,
		"2002:102:304::": false, // 6to4
	}
	for ip, want := range cases {
		if got := Routable(netip.MustParseAddr(ip)); got != want {
			t.Errorf("Routable(%s) = %v, want %v", ip, got, want)
		}
	}
}

func TestEndpointFrom(t *testing.T) {
	v4mapped := wire.NewNetAddressV2IPPort(net.ParseIP("::ffff:1.2.3.4"), 8333, 0)
	e, ok := endpointFrom(v4mapped, false)
	if !ok || e.Host != "1.2.3.4" || e.Net != "ipv4" {
		t.Errorf("v4-mapped: got %+v %v", e, ok)
	}

	private := wire.NewNetAddressV2IPPort(net.ParseIP("192.168.1.10"), 18444, 0)
	if _, ok := endpointFrom(private, false); ok {
		t.Error("private address accepted without allowPrivate")
	}
	if _, ok := endpointFrom(private, true); !ok {
		t.Error("private address rejected with allowPrivate")
	}

	torv2 := wire.NewNetAddressV2(wire.NetworkTorV2, make([]byte, 10), 8333, 0)
	if _, ok := endpointFrom(torv2, false); ok {
		t.Error("tor v2 should be ignored")
	}
}

func TestCleanUserAgent(t *testing.T) {
	cases := map[string]string{
		"/Bitcoin Cash Node:29.2.0/":         "/Bitcoin Cash Node:29.2.0/",
		"/Bitcoin Cash Node:29.2.0(EB32.0)/": "/Bitcoin Cash Node:29.2.0(EB32.0)/",
		"":                                   "",
		"/evil\x00node/":                     "/evilnode/",
		"/bad\xff\xfeutf8/":                  "/bad�utf8/",
		"/line\r\nbreak\t/":                  "/linebreak/",
		"/c1\u0085control/":                  "/c1control/",
		"/naïve 日本 ok/":                      "/naïve 日本 ok/",
	}
	for in, want := range cases {
		if got := cleanUserAgent(in); got != want {
			t.Errorf("cleanUserAgent(%q) = %q, want %q", in, got, want)
		}
	}
}

// hangingDialer never connects: it waits for the dial to be cancelled, like a
// Tor client asked for a hidden service that does not exist.
type hangingDialer struct{}

func (hangingDialer) DialContext(ctx context.Context, _, _ string) (net.Conn, error) {
	<-ctx.Done()
	return nil, ctx.Err()
}

func TestRunOnionBudget(t *testing.T) {
	var start []Endpoint
	for i := range 40 {
		start = append(start, Endpoint{Host: fmt.Sprintf("dead%d.onion", i), Port: 8333, Net: "onion"})
	}
	cfg := Config{
		Workers: 5, MaxEndpoints: 1000, Direct: hangingDialer{}, Tor: hangingDialer{},
		TorWorkers: 2, TorAttempts: 2, TorDialTimeout: time.Minute, TorBudget: 100 * time.Millisecond,
	}
	began := time.Now()
	res := Run(context.Background(), cfg, start)
	// without the budget: 40 endpoints / 2 workers * 2 attempts * 1 min
	if took := time.Since(began); took > 5*time.Second {
		t.Errorf("crawl took %v, want it to stop at the 100 ms onion budget", took)
	}
	// the two probes under way when the budget ran out were started, the rest skipped
	if res.TorSkipped != 38 {
		t.Errorf("skipped %d onion endpoints, want 38", res.TorSkipped)
	}
}

// countingDialer refuses every connection and records what it was asked for.
type countingDialer struct {
	mu      sync.Mutex
	dials   map[string]int
	active  int
	maxSeen int
}

func (d *countingDialer) DialContext(ctx context.Context, _, addr string) (net.Conn, error) {
	d.mu.Lock()
	d.dials[addr]++
	d.active++
	d.maxSeen = max(d.maxSeen, d.active)
	d.mu.Unlock()
	time.Sleep(5 * time.Millisecond) // long enough for the pool to fill up
	d.mu.Lock()
	d.active--
	d.mu.Unlock()
	return nil, errors.New("refused")
}

func TestRunOnionPool(t *testing.T) {
	var start []Endpoint
	for i := range 20 {
		start = append(start, Endpoint{Host: fmt.Sprintf("node%d.onion", i), Port: 8333, Net: "onion"})
	}
	start = append(start,
		Endpoint{Host: "1.2.3.4", Port: 8333, Net: "ipv4"},
		Endpoint{Host: "node.b32.i2p", Port: 8333, Net: "i2p"},
	)
	cfg := Config{Workers: 50, MaxEndpoints: 1000, TorWorkers: 3, TorAttempts: 2}

	direct := &countingDialer{dials: map[string]int{}}
	tor := &countingDialer{dials: map[string]int{}}
	cfg.Direct, cfg.Tor = direct, tor
	res := Run(context.Background(), cfg, start)

	if res.Discovered != len(start) || len(res.Reachable) != 0 {
		t.Errorf("discovered %d reachable %d, want %d and 0", res.Discovered, len(res.Reachable), len(start))
	}
	if len(direct.dials) != 1 || direct.dials["1.2.3.4:8333"] != 1 {
		t.Errorf("direct dials = %v, want one try of the IPv4 node only", direct.dials)
	}
	if len(tor.dials) != 20 {
		t.Errorf("tor dialled %d endpoints, want the 20 onion ones", len(tor.dials))
	}
	for addr, n := range tor.dials {
		if n != 2 {
			t.Errorf("%s tried %d times, want 2", addr, n)
		}
	}
	if tor.maxSeen > 3 {
		t.Errorf("%d onion probes at once, want at most TorWorkers = 3", tor.maxSeen)
	}

	// without a Tor dialer onion addresses are counted but never dialled
	direct = &countingDialer{dials: map[string]int{}}
	cfg.Direct, cfg.Tor = direct, nil
	res = Run(context.Background(), cfg, start)
	if res.Discovered != len(start) || len(direct.dials) != 1 {
		t.Errorf("no tor: discovered %d, direct dials %v", res.Discovered, direct.dials)
	}
}
