package devices_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-voice/internal/config"
	"github.com/lowaa/slop-factory/slop-voice/internal/devices"
)

type card struct{ name, address, vendor, memory, render string }

// sysfs lays cards out as the kernel does.
func sysfs(t *testing.T, cards ...card) *devices.Finder {
	t.Helper()
	sys := t.TempDir()
	class := filepath.Join(sys, "class", "drm")
	require.NoError(t, os.MkdirAll(class, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(class, "version"), nil, 0o600))
	for _, c := range cards {
		at := filepath.Join(sys, "devices", c.address)
		require.NoError(t, os.MkdirAll(filepath.Join(at, "drm", c.name), 0o700))
		if c.render != "" {
			require.NoError(t, os.MkdirAll(filepath.Join(at, "drm", c.render), 0o700))
		}
		for name, value := range map[string]string{"vendor": c.vendor, "device": "0x7550", "mem_info_vram_total": c.memory} {
			if value != "" {
				require.NoError(t, os.WriteFile(filepath.Join(at, name), []byte(value+"\n"), 0o600))
			}
		}
		require.NoError(t, os.MkdirAll(filepath.Join(class, c.name), 0o700))
		require.NoError(t, os.Symlink(at, filepath.Join(class, c.name, "device")))
		require.NoError(t, os.MkdirAll(filepath.Join(class, c.name+"-HDMI-A-1"), 0o700))
	}
	return &devices.Finder{Sys: sys}
}

// The kernel's order is the other way round: this is the machine that
// "take the first card" gets wrong.
var (
	small = card{"card0", "0000:12:00.0", "0x1002", "536870912", "renderD129"}
	large = card{"card1", "0000:03:00.0", "0x1002", "17095983104", "renderD128"}
)

func TestWhatIsInUse(t *testing.T) {
	t.Parallel()
	f := sysfs(t, large, small)
	at := filepath.Join(f.Sys, "devices", large.address)
	require.NoError(t, os.WriteFile(filepath.Join(at, "mem_info_vram_used"), []byte("1048576\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(at, "gpu_busy_percent"), []byte("37\n"), 0o600))
	cards, err := f.Cards()
	require.NoError(t, err)
	require.NotNil(t, cards[0].InUse)
	assert.Equal(t, int64(1048576), *cards[0].InUse)
	require.NotNil(t, cards[0].Busy)
	assert.InDelta(t, 0.37, *cards[0].Busy, 1e-9)
	assert.Nil(t, cards[1].InUse, "a driver that doesn't say isn't an idle card")
	assert.Nil(t, cards[1].Busy)
}

func TestCards(t *testing.T) {
	t.Parallel()
	cards, err := sysfs(t, small, large,
		card{"card2", "0000:01:00.0", "0x1a03", "", ""},             // drives a display, and no more
		card{"card3", "simple-framebuffer.0", "", "", "renderD130"}, // isn't on PCI
	).Cards()
	require.NoError(t, err)
	assert.Equal(t, []*devices.Card{
		{Number: 0, Address: "0000:03:00.0", Vendor: "AMD", ID: "1002:7550", Memory: 17095983104},
		{Number: 1, Address: "0000:12:00.0", Vendor: "AMD", ID: "1002:7550", Memory: 536870912},
	}, cards)
}

func TestFind(t *testing.T) {
	t.Parallel()
	silent := card{"card0", "0000:12:00.0", "0x9999", "", "renderD129"}
	for name, tc := range map[string]struct {
		cards  []card
		device config.Device
		want   string
		err    error
	}{
		"cpu":                       {cards: []card{large}, device: "cpu"},
		"the largest":               {cards: []card{small, large}, device: "gpu", want: large.address},
		"the largest, listed first": {cards: []card{large, {"card0", "0000:01:00.0", "0x1002", "1", "renderD1"}}, device: "gpu", want: large.address},
		"by number":                 {cards: []card{small, large}, device: "gpu:1", want: small.address},
		"no such number":            {cards: []card{small, large}, device: "gpu:2", err: devices.ErrNone},
		"none":                      {device: "gpu", err: devices.ErrNone},
		"the only one":              {cards: []card{silent}, device: "gpu", want: silent.address},
		"can't tell":                {cards: []card{silent, large}, device: "gpu", err: devices.ErrUnclear},
		"can't tell, but told":      {cards: []card{silent, large}, device: "gpu:0", want: large.address},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			got, err := sysfs(t, tc.cards...).Find(tc.device)
			require.ErrorIs(t, err, tc.err)
			if tc.want == "" {
				assert.Nil(t, got)
				return
			}
			assert.Equal(t, tc.want, got.Address)
		})
	}
}

func TestWithoutADriver(t *testing.T) {
	t.Parallel()
	f := &devices.Finder{Sys: t.TempDir()}
	cards, err := f.Cards()
	require.NoError(t, err)
	assert.Empty(t, cards)

	require.NoError(t, os.MkdirAll(filepath.Join(f.Sys, "class"), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(f.Sys, "class", "drm"), nil, 0o600))
	_, err = f.Find("gpu")
	require.Error(t, err)
}
