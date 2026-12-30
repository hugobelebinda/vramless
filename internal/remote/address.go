package remote

import (
	"errors"
	"net"
	"net/netip"
)

// Port is where a host listens. It is the same on every computer, so that a
// person types an address and nothing more.
const Port = "47821"

// errPublic is what a public address gets, on both sides.
var errPublic = errors.New("that address is on the internet: Vramless only connects over your home network or a private one, such as Tailscale")

var shared = netip.MustParsePrefix("100.64.0.0/10")

// Private reports whether an address is one of a home or private network.
// 100.64.0.0/10 is Tailscale's, and some internet providers' too: see
// ownAddresses.
func Private(a netip.Addr) bool {
	a = a.Unmap()
	return a.IsPrivate() || shared.Contains(a)
}

// mayCall is Private, or this very computer: a tunnel the person made.
func mayCall(a netip.Addr) bool { return Private(a) || a.Unmap().IsLoopback() }

// addrOf is the address of a connection's end.
func addrOf(a net.Addr) netip.Addr {
	if t, ok := a.(*net.TCPAddr); ok {
		return t.AddrPort().Addr()
	}
	return netip.Addr{}
}

// ownAddresses are this computer's private addresses. One that is public is
// left out, and there is no setting for that.
func ownAddresses() []netip.Addr {
	nets, err := net.InterfaceAddrs()
	if err != nil {
		return nil
	}
	return privateOf(nets)
}

func privateOf(nets []net.Addr) []netip.Addr {
	var out []netip.Addr
	for _, n := range nets {
		ip, ok := n.(*net.IPNet)
		if !ok {
			continue
		}
		a, ok := netip.AddrFromSlice(ip.IP)
		if !ok || !Private(a) {
			continue
		}
		a = a.Unmap()
		// Tailscale gives a computer one address of its own. An internet provider
		// that uses the same range gives it a network, with strangers on it.
		if ones, bits := ip.Mask.Size(); shared.Contains(a) && ones != bits {
			continue
		}
		out = append(out, a)
	}
	return out
}
