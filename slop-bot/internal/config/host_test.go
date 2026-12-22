package config

import (
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/ticketing/tickets"
)

func TestAHostProvidesItsNameAndCapabilities(t *testing.T) {
	t.Parallel()
	c, err := parse(t, "host: {name: den, provides: [gpu, blender, gpu]}\n")
	require.NoError(t, err)
	assert.Equal(t, []string{"blender", "gpu", "host:den"}, c.Host.Labels())

	c, err = parse(t, "")
	require.NoError(t, err)
	var want []string
	if name := DefaultHostName(); name != "" {
		want = []string{tickets.HostLabel(name)}
	}
	assert.Equal(t, want, c.Host.Labels(), "the hostname, by default")
	assert.Equal(t, "the machine's hostname", settingsByKey(c)["host.name"].Note)
}

func TestTheDefaultHostNameIsTheShortHostname(t *testing.T) {
	t.Parallel()
	for host, want := range map[string]string{
		"den": "den", "Den.example.net": "den", "render-01": "render-01",
		"": "", "it's mine": "", strings.Repeat("a", 64): "",
	} {
		assert.Equal(t, want, hostNameOf(host), "%q", host)
	}
}

func TestAHostsLabelsAreChecked(t *testing.T) {
	t.Parallel()
	many := make([]string, tickets.MaxLabels)
	for i := range many {
		many[i] = fmt.Sprintf("cap%d", i)
	}
	for yml, want := range map[string]string{
		"host: {name: My Den}\n":                                 "host.name",
		"host: {name: 'host:den'}\n":                             "host.name",
		"host: {provides: [GPU]}\n":                              "host.provides[0]",
		"host: {provides: [gpu, 'host:monopoly']}\n":             "host.provides[1]",
		"host: {provides: [" + strings.Join(many, ", ") + "]}\n": "at most 15",
	} {
		_, err := parse(t, yml)
		assert.ErrorContains(t, err, want, yml)
	}
	_, err := parse(t, "host: {provides: ["+strings.Join(many[1:], ", ")+"]}\n")
	require.NoError(t, err)
}

func TestAReloadAppliesTheHost(t *testing.T) {
	t.Parallel()
	c, err := parse(t, "host: {name: den}\n")
	require.NoError(t, err)
	next, err := parse(t, "host: {name: den, provides: [gpu]}\n")
	require.NoError(t, err)
	r, err := c.Reload(next)
	require.NoError(t, err)
	assert.Equal(t, []Change{{Key: KeyHost, What: Changed, Old: "host:den", New: "gpu, host:den"}}, r.Applied)
	assert.Empty(t, r.Pending)
	assert.Equal(t, []string{"gpu", "host:den"}, r.Running.Host.Labels())
	assert.Equal(t, FromFile, settingsByKey(r.Running)["host.provides"].Source)

	again, err := r.Running.Reload(next)
	require.NoError(t, err)
	assert.Empty(t, again.Applied)
}
