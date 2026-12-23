// Package netguard is the only way Slop Voice calls a provider. It holds
// each connection to the destination the user agreed to.
package netguard

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"syscall"
	"time"
)

// ErrDestination means a local provider's address led off this machine.
var ErrDestination = errors.New("netguard: refused to leave this machine")

// Client is an HTTP client for one provider. Without offHost it connects
// to loopback alone, checked on the address dialled, so a name that
// resolves elsewhere is refused.
//
// It takes no proxy from the environment, which would carry local voice
// data elsewhere, and follows no redirect: the answer is the redirect.
func Client(offHost bool) *http.Client {
	d := &net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}
	if !offHost {
		d.ControlContext = loopbackOnly
	}
	return &http.Client{
		Transport: &http.Transport{
			DialContext:         d.DialContext,
			TLSHandshakeTimeout: 10 * time.Second,
			IdleConnTimeout:     90 * time.Second,
			MaxIdleConnsPerHost: 4,
			ForceAttemptHTTP2:   true,
		},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

func loopbackOnly(_ context.Context, _, address string, _ syscall.RawConn) error {
	at, err := netip.ParseAddrPort(address)
	if err != nil || !at.Addr().Unmap().IsLoopback() {
		return ErrDestination
	}
	return nil
}
