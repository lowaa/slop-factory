package forge_test

import (
	"context"
	"errors"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/forge"
)

func TestParseRemote(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name, raw, host, path string
	}{
		{"https with .git", "https://github.com/o/r.git", "github.com", "o/r"},
		{"https without .git", "https://github.com/o/r", "github.com", "o/r"},
		{"trailing slash", "https://github.com/o/r/", "github.com", "o/r"},
		{"https user", "https://user@host/o/r", "host", "o/r"},
		{"ssh url", "ssh://git@github.com/o/r.git", "github.com", "o/r"},
		{"ssh url port dropped", "ssh://git@host:2222/o/r.git", "host", "o/r"},
		{"scp-like", "git@github.com:o/r.git", "github.com", "o/r"},
		{"scp-like without user", "host:o/r", "host", "o/r"},
		{"nested groups", "https://gitlab.example/g/sub/r.git", "gitlab.example", "g/sub/r"},
		{"git protocol", "git://host/o/r", "host", "o/r"},
		{"host lowercased", "https://GitHub.COM/O/R.git", "github.com", "O/R"},
		{"surrounding space", "  https://host/o/r\n", "host", "o/r"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			r, err := forge.ParseRemote(tt.raw)
			require.NoError(t, err)
			assert.Equal(t, &forge.Remote{Host: tt.host, Path: tt.path}, r)
		})
	}
}

func TestParseRemoteRefused(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name, raw string
		notRemote bool
	}{
		{"absolute path", "/abs/path", true},
		{"relative path", "../rel", true},
		{"file url", "file:///x/y", true},
		{"empty", "", true},
		{"empty path", "https://host/", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			r, err := forge.ParseRemote(tt.raw)
			require.Error(t, err)
			assert.Nil(t, r)
			assert.Equal(t, tt.notRemote, errors.Is(err, forge.ErrNotRemote))
		})
	}
}

// fakeForge detects one host and decides nothing else.
type fakeForge struct{ name string }

func (f *fakeForge) Name() string { return f.name }

func (f *fakeForge) Detect(r *forge.Remote) (*forge.Project, bool) {
	if r.Host != "forge.example" {
		return nil, false
	}
	return &forge.Project{Host: r.Host, Path: r.Path}, true
}

func (*fakeForge) FindReview(context.Context, *forge.Project, string) (*forge.Review, error) {
	return nil, nil
}

func (*fakeForge) Review(context.Context, *forge.Project, string) (*forge.Review, error) {
	return nil, nil
}

func (*fakeForge) Checks(context.Context, *forge.Project, *forge.Review) ([]forge.CheckRun, error) {
	return nil, nil
}

func (*fakeForge) ReviewURL(p *forge.Project, n int) string {
	return "https://" + p.Host + "/" + p.Path + "/pull/" + strconv.Itoa(n)
}

func (*fakeForge) RequiredChecks(context.Context, *forge.Project, string) ([]string, bool, error) {
	return nil, false, nil
}

func TestSetResolve(t *testing.T) {
	t.Parallel()
	fake := &fakeForge{name: "fake"}
	other := &fakeForge{name: "other"}
	set := forge.NewSet(fake, other)

	tests := []struct {
		name    string
		raw     string
		st      forge.Setting
		want    forge.Forge
		project *forge.Project
		errHas  string
	}{
		{name: "auto-detect hit", raw: "https://forge.example/o/r.git", want: fake,
			project: &forge.Project{Host: "forge.example", Path: "o/r"}},
		{name: "auto-detect unknown host", raw: "https://elsewhere.example/o/r", errHas: "elsewhere.example"},
		{name: "auto with no remote", raw: "", errHas: "no origin remote"},
		{name: "none with a good remote", raw: "https://forge.example/o/r", st: forge.Setting{Forge: forge.None}, errHas: "none"},
		{name: "explicit forge on unknown host", raw: "https://elsewhere.example/o/r", st: forge.Setting{Forge: "other"}, want: other,
			project: &forge.Project{Host: "elsewhere.example", Path: "o/r"}},
		{name: "project overrides path when auto", raw: "https://forge.example/o/r", st: forge.Setting{Project: "x/y"}, want: fake,
			project: &forge.Project{Host: "forge.example", Path: "x/y"}},
		{name: "project overrides path when explicit", raw: "https://elsewhere.example/o/r", st: forge.Setting{Forge: "other", Project: "x/y"}, want: other,
			project: &forge.Project{Host: "elsewhere.example", Path: "x/y"}},
		{name: "explicit forge with no remote", raw: "", st: forge.Setting{Forge: "fake"}, errHas: "no origin remote"},
		{name: "unknown forge name", raw: "https://forge.example/o/r", st: forge.Setting{Forge: "nope"}, errHas: "known: fake, other"},
		{name: "local path remote", raw: "/srv/repo", errHas: forge.ErrNotRemote.Error()},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			f, p, err := set.Resolve(tt.raw, &tt.st)
			if tt.errHas != "" {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tt.errHas)
				assert.Nil(t, f)
				assert.Nil(t, p)
				return
			}
			require.NoError(t, err)
			assert.Same(t, tt.want, f)
			assert.Equal(t, tt.project, p)
		})
	}
}

func TestSetNamesAndLookup(t *testing.T) {
	t.Parallel()
	set := forge.NewSet(&fakeForge{name: "a"}, &fakeForge{name: "b"})
	assert.Equal(t, []string{"a", "b"}, set.Names())
	f, ok := set.Lookup("b")
	require.True(t, ok)
	assert.Equal(t, "b", f.Name())
	_, ok = set.Lookup("c")
	assert.False(t, ok)
}
