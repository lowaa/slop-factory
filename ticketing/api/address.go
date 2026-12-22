package api

import (
	"fmt"
	"net/netip"
)

// What Tailscale gives its nodes. The IPv4 range is also what some internet
// providers put their customers' routers on, but such an address is the
// router's, not that of a host behind it.
var tailscale = []netip.Prefix{netip.MustParsePrefix("100.64.0.0/10"), netip.MustParsePrefix("fd7a:115c:a1e0::/48")}

// CheckPlainHTTP refuses an "ip:port" that a token may not be sent to in
// the clear: any but this host's own and Tailscale's, whose traffic
// WireGuard encrypts from one node to the other.
func CheckPlainHTTP(address string) error {
	ap, err := netip.ParseAddrPort(address)
	if err != nil {
		return fmt.Errorf("%q isn't an IP address and a port", address)
	}
	ip := ap.Addr().Unmap()
	if ip.IsLoopback() {
		return nil
	}
	for _, p := range tailscale {
		if p.Contains(ip) {
			return nil
		}
	}
	return fmt.Errorf("%s is neither this host's own address (127.0.0.1) nor a Tailscale one: "+
		"plain HTTP there would show the token to the network", address)
}
