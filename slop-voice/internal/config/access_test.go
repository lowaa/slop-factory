package config_test

import (
	"net/netip"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-voice/internal/config"
)

func TestAccessDefaults(t *testing.T) {
	t.Parallel()
	c, err := config.Parse(nil, &config.Source{})
	require.NoError(t, err)
	assert.Equal(t, "127.0.0.1:7440", c.Listen)
	assert.False(t, c.Exposed())
	assert.Empty(t, c.AllowedOrigins)
	assert.Empty(t, c.SecretFile)
	assert.Empty(t, c.AdminSecretFile)
}

func TestAccess(t *testing.T) {
	t.Parallel()
	c, err := config.Parse([]byte(`
listen: 0.0.0.0:7440
allowed_origins: ["https://desk.example.ts.net", "http://192.168.1.20:7842", "http://[fd00::1]:7842"]
secret_file: secret
admin_secret_file: admin-secret
`), &config.Source{Path: "/etc/slop-voice/config.yaml"})
	require.NoError(t, err)
	assert.Len(t, c.AllowedOrigins, 3)
	assert.Equal(t, filepath.Join("/etc/slop-voice", "secret"), c.SecretFile)
	assert.Equal(t, filepath.Join("/etc/slop-voice", "admin-secret"), c.AdminSecretFile)
}

func TestExposed(t *testing.T) {
	t.Parallel()
	for listen, want := range map[string]bool{
		"127.0.0.1:1": false, "127.9.9.9:1": false, "[::1]:1": false, "[::ffff:127.0.0.1]:1": false,
		"0.0.0.0:1": true, "[::]:1": true, "192.168.1.20:1": true, "100.64.0.1:1": true,
	} {
		assert.Equal(t, want, (&config.Config{Listen: listen}).Exposed(), listen)
	}
}

func TestAccessThatIsWrong(t *testing.T) {
	t.Parallel()
	for yaml, want := range map[string]string{
		"listen: localhost:7440":                      "listen: expected an IP address and port",
		"listen: ':7440'":                             "listen: expected an IP address and port",
		"allowed_origins: ['*']":                      "no wildcard",
		"allowed_origins: ['https://*.example.test']": "no wildcard",
		"allowed_origins: ['desk.example.test']":      "expected an address",
		"allowed_origins: ['null']":                   "expected an address",
		"allowed_origins: ['ftp://desk']":             "expected an address",
		"allowed_origins: ['https://desk.test/']":     "no path or slash",
		"allowed_origins: ['https://a@desk.test']":    "no path or slash",
		"allowed_origins: ['https://Desk.test']":      "lower case",
		"allowed_origins: ['https://desk.test:443']":  "leave out the port",
		"allowed_origins: ['http://desk.test:80']":    "leave out the port",
	} {
		_, err := config.Parse([]byte(yaml), &config.Source{})
		require.ErrorContains(t, err, want, yaml)
	}
}

func TestWhatNeedsARestart(t *testing.T) {
	t.Parallel()
	was := &config.Config{Listen: "127.0.0.1:1", AllowedOrigins: []config.Origin{"https://a.test"}, LogLevel: "info"}
	assert.Empty(t, was.NeedsRestart(&config.Config{Listen: "127.0.0.1:1", AllowedOrigins: []config.Origin{"https://a.test"}, LogLevel: "debug"}))
	assert.Equal(t, []string{"metrics.listen", "metrics.allowed_clients"}, was.NeedsRestart(&config.Config{Listen: "127.0.0.1:1",
		AllowedOrigins: []config.Origin{"https://a.test"}, Metrics: config.Metrics{Listen: "0.0.0.0:2", AllowedClients: []config.Client{"10.0.0.1"}}}))
	assert.Equal(t, []string{"listen", "allowed_origins", "secret_file", "admin_secret_file"}, was.NeedsRestart(&config.Config{Listen: "0.0.0.0:1", SecretFile: "/s", AdminSecretFile: "/a"}))
}

func TestWhoMayReadTheMetrics(t *testing.T) {
	t.Parallel()
	parse := func(yaml string) (*config.Config, error) { return config.Parse([]byte(yaml), &config.Source{}) }
	c, err := parse("")
	require.NoError(t, err)
	assert.Equal(t, config.DefaultMetricsListen, c.Metrics.Listen)
	assert.Empty(t, c.Metrics.Clients())

	c, err = parse("metrics: {listen: '0.0.0.0:7442', allowed_clients: [192.168.1.30, 10.1.2.3/16, 'fd00::/8', '::ffff:192.168.1.31']}")
	require.NoError(t, err)
	assert.Equal(t, []netip.Prefix{netip.MustParsePrefix("192.168.1.30/32"), netip.MustParsePrefix("10.1.0.0/16"),
		netip.MustParsePrefix("fd00::/8"), netip.MustParsePrefix("192.168.1.31/32")}, c.Metrics.Clients())

	for yaml, want := range map[string]string{
		"listen: here":                 "metrics.listen: expected an IP address and port",
		"listen: '0.0.0.0:7442'":       "metrics.allowed_clients: metrics.listen lets other machines",
		"listen: '192.168.1.2:7442'":   "metrics.allowed_clients: metrics.listen lets other machines",
		"allowed_clients: [desk.lan]":  `metrics.allowed_clients: "desk.lan": expected an IP address`,
		"allowed_clients: [0.0.0.0/0]": "that is everybody",
		"allowed_clients: ['::/0']":    "that is everybody",
	} {
		_, err := parse("metrics: {" + yaml + "}")
		require.ErrorContains(t, err, want, yaml)
	}
}
