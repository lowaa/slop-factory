package config

import (
	"errors"
	"net/netip"
	"net/url"
	"slices"
	"strings"
)

// Origin is where a page is served from, exactly as a browser names it in a
// request's Origin header.
type Origin string

// check wants the browser's own spelling, as anything else never matches.
func (o Origin) check() error {
	u, err := url.Parse(string(o))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || strings.Contains(u.Host, "*") {
		return errors.New("expected an address such as https://desk.example.ts.net or http://192.168.1.20:7842, with no wildcard")
	}
	if string(o) != u.Scheme+"://"+u.Host || strings.HasSuffix(u.Host, ":") {
		return errors.New("give the scheme, name and port alone, with no path or slash at the end")
	}
	if string(o) != strings.ToLower(string(o)) {
		return errors.New("write it in lower case, as browsers do")
	}
	if (u.Scheme == "http" && u.Port() == "80") || (u.Scheme == "https" && u.Port() == "443") {
		return errors.New("leave out the port: browsers don't send the usual one")
	}
	return nil
}

func (v *validation) access() {
	c := v.c
	if c.Listen == "" {
		c.Listen = DefaultListen
	}
	if _, err := netip.ParseAddrPort(c.Listen); err != nil {
		v.add("listen: expected an IP address and port, such as %s, or 0.0.0.0:7440 for every address", DefaultListen)
	}
	for _, o := range c.AllowedOrigins {
		if err := o.check(); err != nil {
			v.add("allowed_origins: %q: %w", string(o), err)
		}
	}
	if c.SecretFile != "" {
		c.SecretFile = v.file("secret_file", c.SecretFile)
	}
	if c.AdminSecretFile != "" {
		c.AdminSecretFile = v.file("admin_secret_file", c.AdminSecretFile)
		if c.AdminSecretFile == c.SecretFile {
			v.add("admin_secret_file: needs a file of its own: whoever may talk would be an administrator too")
		}
	}
}

// NeedsRestart is the settings in now that a service started with c can't
// take up while it runs.
func (c *Config) NeedsRestart(now *Config) []string {
	var keys []string
	if now.Listen != c.Listen {
		keys = append(keys, "listen")
	}
	if !slices.Equal(now.AllowedOrigins, c.AllowedOrigins) {
		keys = append(keys, "allowed_origins")
	}
	if now.SecretFile != c.SecretFile {
		keys = append(keys, "secret_file")
	}
	if now.AdminSecretFile != c.AdminSecretFile {
		keys = append(keys, "admin_secret_file")
	}
	return keys
}

// Exposed reports whether other machines can reach the service.
func (c *Config) Exposed() bool {
	at, err := netip.ParseAddrPort(c.Listen)
	return err != nil || !at.Addr().Unmap().IsLoopback()
}
