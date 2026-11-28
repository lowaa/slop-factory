package textfmt

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTableAlignsByDisplayWidth(t *testing.T) {
	t.Parallel()
	var b strings.Builder
	require.NoError(t, Table(&b, "  ", [][]string{
		{"ID", "TITLE", "NOTE"},
		{"1", "日本", "x"},
		{"22", "ab"},
	}))
	assert.Equal(t, "  ID  TITLE  NOTE\n  1   日本   x\n  22  ab\n", b.String())
}

func TestDuration(t *testing.T) {
	t.Parallel()
	for d, want := range map[time.Duration]string{
		-time.Second: "0s", 42 * time.Second: "42s", 5*time.Minute + 10*time.Second: "5m",
		3*time.Hour + 20*time.Minute: "3h20m", 50 * time.Hour: "2d",
	} {
		assert.Equal(t, want, Duration(d), d.String())
	}
	assert.Equal(t, "-", Dash(""))
	assert.Equal(t, "x", Dash("x"))
}
