package devices_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-voice/internal/devices"
)

func TestHolding(t *testing.T) {
	t.Parallel()
	const card = "0000:03:00.0"
	for name, tc := range map[string]struct {
		files []string
		want  string
	}{
		"nothing open":           {nil, ""},
		"no card's file":         {[]string{"pos:\t0\nflags:\t02\n"}, ""},
		"bytes":                  {[]string{"drm-pdev:\t" + card + "\ndrm-memory-vram:\t99000000\n"}, card},
		"KiB":                    {[]string{"drm-pdev:\t" + card + "\ndrm-resident-vram0:\t99000 KiB\n"}, card},
		"MiB":                    {[]string{"drm-pdev:\t" + card + "\ndrm-resident-vram:\t99 MiB\n"}, card},
		"only looked at":         {[]string{"drm-pdev:\t" + card + "\ndrm-memory-vram:\t31 MiB\n"}, ""},
		"not a number":           {[]string{"drm-pdev:\t" + card + "\ndrm-memory-vram:\tmuch MiB\n"}, ""},
		"not what it holds":      {[]string{"drm-pdev:\t" + card + "\ndrm-engine-gfx:\t99000000 ns\n"}, ""},
		"looks at one, on other": {[]string{"drm-pdev:\t0000:12:00.0\ndrm-memory-vram:\t1 MiB\n", "drm-pdev:\t" + card + "\ndrm-memory-vram:\t99 MiB\n"}, card},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			proc := t.TempDir()
			dir := filepath.Join(proc, "7", "fdinfo")
			require.NoError(t, os.MkdirAll(dir, 0o700))
			for i, f := range tc.files {
				require.NoError(t, os.WriteFile(filepath.Join(dir, string(rune('0'+i))), []byte(f), 0o600))
			}
			assert.Equal(t, tc.want, devices.Holding(proc, 7))
			assert.Empty(t, devices.Holding(proc, 8), "another process")
		})
	}
}

func TestHoldingPassesOverWhatItCannotRead(t *testing.T) {
	t.Parallel()
	const card = "0000:03:00.0"
	proc := t.TempDir()
	// A directory can't be read as a file, as one that was closed meanwhile can't.
	require.NoError(t, os.MkdirAll(filepath.Join(proc, "7", "fdinfo", "0"), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(proc, "7", "fdinfo", "1"), []byte("drm-pdev:\t"+card+"\ndrm-memory-vram:\t99 MiB\n"), 0o600))
	assert.Equal(t, card, devices.Holding(proc, 7))
}

func TestThisTestHoldsNoCard(t *testing.T) {
	t.Parallel()
	assert.Empty(t, devices.Holding("", os.Getpid()))
}
