package config

import (
	"errors"
	"net/netip"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v3"
)

// Endpoint is an API's base URL. Its problems are described without
// quoting it, as a key pasted into it would then be shown.
type Endpoint struct {
	raw string
	url *url.URL
}

// UnmarshalYAML keeps the text for check, which reports it with the rest.
func (e *Endpoint) UnmarshalYAML(n *yaml.Node) error {
	if n.Kind != yaml.ScalarNode {
		return errors.New("endpoint: expected a URL")
	}
	e.raw = n.Value
	return nil
}

func (e *Endpoint) set() bool { return e.raw != "" }

// Host is the host and port, or "" for no endpoint.
func (e *Endpoint) Host() string {
	if e.url == nil {
		return ""
	}
	return e.url.Host
}

// URL is the address of path under the endpoint.
func (e *Endpoint) URL(path ...string) string { return e.url.JoinPath(path...).String() } // #nosec G125 -- path is the adapters' own constants

// OffHost reports whether the endpoint is another machine. A name other
// than localhost counts as one, whatever it resolves to today.
func (e *Endpoint) OffHost() bool {
	if e.url == nil {
		return false
	}
	name := e.url.Hostname()
	if name == "localhost" {
		return false
	}
	ip, err := netip.ParseAddr(name)
	return err != nil || !ip.Unmap().IsLoopback()
}

// tailscale is the range Tailscale gives its machines (RFC 6598).
var tailscale = netip.MustParsePrefix("100.64.0.0/10")

func (e *Endpoint) check() error {
	if !e.set() {
		return errors.New("required")
	}
	u, err := url.Parse(e.raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.Opaque != "" {
		return errors.New("expected http://host:port/path or https://host/path")
	}
	if u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return errors.New("takes no user name, password, query or fragment: a key goes in credential_file")
	}
	e.url = u
	if u.Scheme == "http" && e.OffHost() && !privateAddress(u.Hostname()) {
		e.url = nil
		return errors.New("needs https: voice and keys would cross the network unencrypted. Plain http is for this machine, or a private or Tailscale IP address")
	}
	return nil
}

func privateAddress(host string) bool {
	ip, err := netip.ParseAddr(host)
	ip = ip.Unmap()
	return err == nil && (ip.IsPrivate() || tailscale.Contains(ip))
}

// Device is where a local model runs: cpu, gpu or gpu:<number>. Package
// devices says which card a number is.
type Device string

// CPU is the default.
const CPU Device = "cpu"

const gpu = "gpu"

var gpuNumber = regexp.MustCompile(`^gpu(:(0|[1-9][0-9]{0,2}))?$`)

func (d Device) valid() bool { return d == CPU || gpuNumber.MatchString(string(d)) }

// GPU reports whether the device is a graphics card. A provider given one
// uses it or fails: it never falls back to the CPU.
func (d Device) GPU() bool { return strings.HasPrefix(string(d), gpu) }

// Number is the card that gpu:<number> asks for. Plain gpu names none.
func (d Device) Number() (int, bool) {
	n, ok := strings.CutPrefix(string(d), gpu+":")
	if !ok {
		return 0, false
	}
	i, err := strconv.Atoi(n)
	return i, err == nil
}
