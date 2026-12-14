package driverkit

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/harness"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/versions"
)

func newDrift(tested versions.Range) *Drift {
	return NewDrift(&DriftOptions{Harness: "test", Unit: "hooks", Tested: tested})
}

func TestDriftChecksTheVersionOnce(t *testing.T) {
	t.Parallel()
	tested := versions.Range{Min: "1.4.0", Below: "1.5"}
	assert.Empty(t, newDrift(tested).Version("1.4.2"))
	assert.Empty(t, newDrift(versions.Range{}).Version("9.0"), "untested: nothing to check")
	d := newDrift(tested)
	got := d.Version("1.5.0")
	require.Len(t, got, 1)
	assert.Equal(t, harness.Warning, got[0].Kind)
	assert.False(t, got[0].At.IsZero())
	assert.Equal(t, "test 1.5.0 is outside the tested range (1.4.0 up to 1.5): its protocol may have changed", got[0].Text)
	assert.Empty(t, d.Version("1.6.0"), "once a session")
}

func TestDriftCountWarnsAtEachTenfoldThreshold(t *testing.T) {
	t.Parallel()
	d := newDrift(versions.Range{})
	var warned []int
	for i := 1; i <= 2000; i++ {
		if evs := d.Count("x"); len(evs) > 0 {
			warned = append(warned, i)
		}
	}
	assert.Equal(t, []int{20, 200, 2000}, warned)
	d = newDrift(versions.Range{})
	for range driftWarnAt - 1 {
		require.Empty(t, d.Count("x"))
	}
	got := d.Count("an unknown hook Foo")
	require.Len(t, got, 1)
	assert.Equal(t, "20 hooks from test this session were unknown or undecodable, the last an unknown hook Foo: its protocol may have changed", got[0].Text)
}
