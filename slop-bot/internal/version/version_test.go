package version

import (
	"runtime/debug"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestStringDefaultsToDev(t *testing.T) {
	t.Parallel()
	assert.Equal(t, "dev", String())
}

func TestRevisionReadsTheBuildInfo(t *testing.T) {
	t.Parallel()
	info, ok := debug.ReadBuildInfo()
	want := ""
	if ok {
		want = revisionFrom(info)
	}
	assert.Equal(t, want, Revision())
}

func TestRevisionFromBuildInfo(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		info *debug.BuildInfo
		want string
	}{
		{"revision present among other settings", &debug.BuildInfo{Settings: []debug.BuildSetting{
			{Key: "-ldflags", Value: "-X example/value=1"},
			{Key: "vcs.revision", Value: "2ac26c1a684af"},
			{Key: "vcs.time", Value: "2026-12-24T20:44:00Z"},
		}}, "2ac26c1a684af"},
		{"no settings", &debug.BuildInfo{}, ""},
		{"other vcs settings only", &debug.BuildInfo{Settings: []debug.BuildSetting{
			{Key: "vcs.time", Value: "2026-12-24T20:44:00Z"},
			{Key: "vcs.modified", Value: "false"},
		}}, ""},
		{"lookalike key is not the revision", &debug.BuildInfo{Settings: []debug.BuildSetting{
			{Key: "vcs.revision-time", Value: "2026-12-24T20:44:00Z"},
		}}, ""},
		{"nil build info", nil, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, c.want, revisionFrom(c.info))
		})
	}
}
