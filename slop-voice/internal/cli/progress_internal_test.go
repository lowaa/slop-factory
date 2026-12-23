package cli

import (
	"bytes"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"

	"github.com/lowaa/slop-factory/slop-voice/internal/config"
)

func TestProgressOfALargeFile(t *testing.T) {
	t.Parallel()
	var out bytes.Buffer
	c := &cobra.Command{}
	c.SetErr(&out)
	f := &config.File{Name: "f", URL: "https://models.example/f?sig=SECRET", Size: 1_600_000_000}
	say := progress(c, &config.Model{Name: "m"})
	for _, n := range []int64{1, 200_000_000, 200_000_001, 1_600_000_000} {
		say(f, n)
	}
	assert.Equal(t, "m: downloading f, 1.6 GB, from models.example\nm: f 10%\nm: f 100%\n", out.String())
}

func TestSize(t *testing.T) {
	t.Parallel()
	assert.Equal(t, []string{"", "1 kB", "92 MB", "1.6 GB"}, []string{size(0), size(1), size(92_000_000), size(1_624_555_275)})
}
