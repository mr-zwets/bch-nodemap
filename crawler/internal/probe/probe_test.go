package probe

import (
	"context"
	"io"
	"net"
	"strconv"
	"testing"
	"time"

	"github.com/gcash/bchd/chaincfg/chainhash"
	"github.com/gcash/bchd/wire"
	"golang.org/x/net/proxy"

	"github.com/bch-nodemap/bch-nodemap/crawler/internal/network"
)

const torV3Host = "pg6mmjiyjmcrsslvykfwnntlaru7p5svn6y2ymmju6nubxndf4pscryd.onion"

// fakePeer accepts one connection and plays the node side of the handshake.
// It sends a single-entry self-announcement before the real getaddr answer,
// like BCHN does, and answers getaddr with addrv2 if we asked for it.
// getheaders is answered with one header that follows headerPrev[0], if given.
func fakePeer(t *testing.T, magic wire.BitcoinNet, userAgent string, headerPrev ...chainhash.Hash) (string, <-chan bool) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	gotSendAddrV2 := make(chan bool, 1)

	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		send := func(m wire.Message) { _ = wire.WriteMessage(c, m, wire.ProtocolVersion, magic) }
		wantsV2 := false
		for {
			msg, _, err := wire.ReadMessage(c, wire.ProtocolVersion, magic)
			if err != nil {
				return
			}
			switch msg.(type) {
			case *wire.MsgVersion:
				me := wire.NewNetAddressIPPort(net.IPv4(127, 0, 0, 1), 8333, wire.SFNodeNetwork)
				v := wire.NewMsgVersion(me, me, 42, 973532)
				v.UserAgent = userAgent
				v.Services = wire.SFNodeNetwork
				send(v)
				send(&wire.MsgPing{Nonce: 7}) // probe must answer pings
			case *wire.MsgSendAddrV2:
				wantsV2 = true
			case *wire.MsgVerAck:
				gotSendAddrV2 <- wantsV2
				send(wire.NewMsgVerAck())
				self := wire.NewMsgAddr()
				_ = self.AddAddress(wire.NewNetAddressIPPort(net.IPv4(127, 0, 0, 1), 8333, 0))
				send(self)
			case *wire.MsgGetAddr:
				tor, _ := wire.DecodeTorV3(torV3Host)
				resp := wire.NewMsgAddrV2()
				resp.AddrList = []*wire.NetAddressV2{
					wire.NewNetAddressV2IPPort(net.ParseIP("203.0.113.5"), 8333, 0),
					wire.NewNetAddressV2IPPort(net.ParseIP("1.2.3.4"), 8333, 0),
					wire.NewNetAddressV2(wire.NetworkTorV3, tor, 8333, 0),
				}
				if wantsV2 {
					send(resp)
				}
			case *wire.MsgGetHeaders:
				if len(headerPrev) > 0 {
					h := wire.NewMsgHeaders()
					_ = h.AddBlockHeader(&wire.BlockHeader{PrevBlock: headerPrev[0]})
					send(h)
				}
			}
		}
	}()
	return ln.Addr().String(), gotSendAddrV2
}

func opts(magic wire.BitcoinNet) Options {
	return Options{Magic: magic, DialTimeout: 2 * time.Second, HandshakeLimit: 2 * time.Second, AddrWait: 2 * time.Second}
}

func TestProbeHandshakeAndAddrV2(t *testing.T) {
	addr, sendAddrV2 := fakePeer(t, wire.MainNet, "/Bitcoin Cash Node:29.2.0/")

	res, err := Probe(context.Background(), &net.Dialer{}, addr, opts(wire.MainNet))
	if err != nil {
		t.Fatalf("probe: %v", err)
	}
	if !<-sendAddrV2 {
		t.Error("sendaddrv2 was not sent before verack")
	}
	if res.UserAgent != "/Bitcoin Cash Node:29.2.0/" || res.Height != 973532 || res.Services != uint64(wire.SFNodeNetwork) {
		t.Errorf("unexpected version info: %+v", res)
	}
	// 1 self-announcement + 3 from getaddr
	if len(res.Addrs) != 4 {
		t.Fatalf("got %d addrs, want 4", len(res.Addrs))
	}
	last := res.Addrs[3]
	if last.Network != wire.NetworkTorV3 || last.Host() != torV3Host {
		t.Errorf("tor v3 address decoded as %v %q", last.Network, last.Host())
	}
}

func TestProbeWrongMagicFails(t *testing.T) {
	addr, _ := fakePeer(t, wire.MainNet, "/x:1/")
	res, err := Probe(context.Background(), &net.Dialer{}, addr, opts(wire.TestNet4))
	if err == nil || res != nil {
		t.Fatalf("expected handshake failure across networks, got res=%v err=%v", res, err)
	}
}

func TestProbeChainCheck(t *testing.T) {
	check := network.Mainnet.ChainCheck
	cases := []struct {
		name string
		prev []chainhash.Hash
		want Chain
	}{
		{"same chain", []chainhash.Hash{check.Block}, ChainOK},
		{"other chain answers from its genesis", []chainhash.Hash{{0x6f, 0xe2}}, ChainOther},
		{"no answer", nil, ChainUnknown},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			addr, _ := fakePeer(t, wire.MainNet, "/bcash:2.2.5/", c.prev...)
			o := opts(wire.MainNet)
			o.ChainCheck = check
			res, err := Probe(context.Background(), &net.Dialer{}, addr, o)
			if err != nil || res == nil {
				t.Fatalf("probe: res=%v err=%v", res, err)
			}
			if res.Chain != c.want {
				t.Errorf("chain = %v, want %v", res.Chain, c.want)
			}
			if len(res.Addrs) != 4 {
				t.Errorf("got %d addrs, want 4", len(res.Addrs))
			}
		})
	}
}

// fakeSocks5 is a one-connection SOCKS5 proxy, standing in for a Tor client.
// It reports the destination it was asked for, forwards to target, and reports
// the address the first message (our version) claims the peer has.
func fakeSocks5(t *testing.T, target string) (addr string, askedFor <-chan string, youAddr <-chan net.IP) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	asked, you := make(chan string, 1), make(chan net.IP, 1)

	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		buf := make([]byte, 262)
		read := func(n int) []byte {
			if _, err := io.ReadFull(c, buf[:n]); err != nil {
				return nil
			}
			return buf[:n]
		}
		// greeting: version, method count, methods; answer "no authentication"
		if b := read(2); b == nil || read(int(b[1])) == nil {
			return
		}
		_, _ = c.Write([]byte{5, 0})
		// request: version, CONNECT, reserved, address type
		b := read(4)
		if b == nil {
			return
		}
		dest := "not a domain name"
		if b[3] == 3 { // a name the proxy resolves itself, as Tor needs for .onion
			n := read(1)
			if n == nil {
				return
			}
			host := string(read(int(n[0])))
			port := read(2)
			dest = net.JoinHostPort(host, strconv.Itoa(int(port[0])<<8|int(port[1])))
		}
		asked <- dest
		peer, err := net.Dial("tcp", target)
		if err != nil {
			return
		}
		defer peer.Close()
		_, _ = c.Write([]byte{5, 0, 0, 1, 0, 0, 0, 0, 0, 0})

		msg, _, err := wire.ReadMessage(c, wire.ProtocolVersion, wire.MainNet)
		if err != nil {
			return
		}
		if v, ok := msg.(*wire.MsgVersion); ok {
			you <- v.AddrYou.IP
		}
		_ = wire.WriteMessage(peer, msg, wire.ProtocolVersion, wire.MainNet)
		go func() { _, _ = io.Copy(peer, c) }()
		_, _ = io.Copy(c, peer)
	}()
	return ln.Addr().String(), asked, you
}

// An onion node is reached through a SOCKS5 proxy: the proxy must get the
// .onion name itself (resolving it locally would leak it to DNS and fail), and
// the proxy's own address must not be sent to the peer as its address.
func TestProbeThroughSocks(t *testing.T) {
	peer, _ := fakePeer(t, wire.MainNet, "/Bitcoin Cash Node:29.2.0/")
	socks, askedFor, youAddr := fakeSocks5(t, peer)
	d, err := proxy.SOCKS5("tcp", socks, nil, proxy.Direct)
	if err != nil {
		t.Fatal(err)
	}

	res, err := Probe(context.Background(), d.(proxy.ContextDialer), torV3Host+":8333", opts(wire.MainNet))
	if err != nil {
		t.Fatalf("probe: %v", err)
	}
	if res.UserAgent != "/Bitcoin Cash Node:29.2.0/" || len(res.Addrs) != 4 {
		t.Errorf("unexpected result through the proxy: %+v", res)
	}
	if got := <-askedFor; got != torV3Host+":8333" {
		t.Errorf("proxy was asked for %q, want the onion name", got)
	}
	if ip := <-youAddr; !ip.IsUnspecified() {
		t.Errorf("version names the peer as %v, want the unspecified address", ip)
	}
}
