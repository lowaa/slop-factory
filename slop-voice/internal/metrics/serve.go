package metrics

import (
	"errors"
	"net"
	"net/http"
	"net/netip"

	"github.com/prometheus/client_golang/prometheus/promhttp"
)

// Path is the one page there is.
const Path = "/metrics"

// maxScrapes is how many may be under way at once.
const maxScrapes = 4

// Handler serves the metrics to this machine and to clients, and to nobody
// else. It goes by the address that the connection is from: a header that
// names another could be anybody's.
func (m *Metrics) Handler(clients []netip.Prefix) http.Handler {
	mux := http.NewServeMux()
	mux.Handle("GET "+Path, promhttp.HandlerFor(m.registry, promhttp.HandlerOpts{
		ErrorHandling: promhttp.HTTPErrorOnError, MaxRequestsInFlight: maxScrapes,
	}))
	return &door{clients: clients, next: mux}
}

type door struct {
	clients []netip.Prefix
	next    http.Handler
}

func (d *door) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if !d.admits(r) {
		http.Error(w, "this address isn't in slop-voice's metrics.allowed_clients", http.StatusForbidden)
		return
	}
	// Any website can have its own name lead here, and then a browser on this
	// machine would read it the page.
	if !numeric(r.Host) {
		http.Error(w, "ask for slop-voice's metrics by IP address, not by name", http.StatusForbidden)
		return
	}
	d.next.ServeHTTP(w, r)
}

func (d *door) admits(r *http.Request) bool {
	from, err := address(r.RemoteAddr)
	if err != nil {
		return false
	}
	if from.IsLoopback() {
		return true
	}
	// This machine may call itself by its address on the network.
	if at, ok := r.Context().Value(http.LocalAddrContextKey).(net.Addr); ok {
		if own, err := address(at.String()); err == nil && own == from {
			return true
		}
	}
	for _, c := range d.clients {
		if c.Contains(from) {
			return true
		}
	}
	return false
}

func address(s string) (netip.Addr, error) {
	at, err := netip.ParseAddrPort(s)
	return at.Addr().Unmap().WithZone(""), err
}

// numeric reports whether host is an IP address or localhost, which is never
// looked up.
func numeric(host string) bool {
	name, _, err := net.SplitHostPort(host)
	var missing *net.AddrError
	if errors.As(err, &missing) {
		name = host // it has no port
	}
	if len(name) > 1 && name[0] == '[' && name[len(name)-1] == ']' {
		name = name[1 : len(name)-1]
	}
	_, err = netip.ParseAddr(name)
	return err == nil || name == "localhost"
}
