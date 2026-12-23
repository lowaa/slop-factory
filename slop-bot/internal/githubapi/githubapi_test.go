package githubapi_test

import (
	"context"
	"errors"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/config"
	"github.com/lowaa/slop-factory/slop-bot/internal/execx"
	"github.com/lowaa/slop-factory/slop-bot/internal/forge"
	"github.com/lowaa/slop-factory/slop-bot/internal/forge/forges"
	"github.com/lowaa/slop-factory/slop-bot/internal/githubapi"
)

type runner struct {
	answer func(*execx.Command) (*execx.Result, error)
	ran    []*execx.Command
}

func (r *runner) LookPath(string) (string, error) { return "gh", nil }
func (r *runner) Run(_ context.Context, c *execx.Command) (*execx.Result, error) {
	r.ran = append(r.ran, c)
	return r.answer(c)
}

func TestCall(t *testing.T) {
	t.Parallel()
	r := &runner{answer: func(*execx.Command) (*execx.Result, error) { return &execx.Result{Stdout: `{"n":3}`}, nil }}
	var out struct{ N int }
	require.NoError(t, (&githubapi.Client{Runner: r}).Call(t.Context(), "POST", "repos/o/app/issues", map[string]string{"title": "-x"}, &out))
	assert.Equal(t, 3, out.N)
	assert.Equal(t, []string{"api", "--hostname", "github.com", "--method", "POST", "repos/o/app/issues", "--input", "-"}, r.ran[0].Args)
	assert.JSONEq(t, `{"title":"-x"}`, r.ran[0].Input)
}

func TestOnlyADefiniteAnswerIsARefusal(t *testing.T) {
	t.Parallel()
	for stderr, want := range map[string]struct{ refused, missing bool }{
		"gh: Not Found (HTTP 404)":                                {true, true},
		"gh: Gone (HTTP 410)":                                     {true, true},
		"gh: Validation Failed (HTTP 422)":                        {true, false},
		"gh: Forbidden (HTTP 403)":                                {true, false},
		"gh: API rate limit exceeded (HTTP 403)":                  {},
		"gh: You have exceeded a secondary rate limit (HTTP 403)": {},
		"gh: Too Many Requests (HTTP 429)":                        {},
		"gh: Bad Gateway (HTTP 502)":                              {},
		"error connecting to api.github.com":                      {},
	} {
		r := &runner{answer: func(*execx.Command) (*execx.Result, error) { return &execx.Result{ExitCode: 1, Stderr: stderr}, nil }}
		err := (&githubapi.Client{Runner: r}).Call(t.Context(), "GET", "x", nil, nil)
		require.ErrorContains(t, err, stderr)
		assert.Equal(t, want.refused, errors.Is(err, githubapi.ErrRefused), stderr)
		assert.Equal(t, want.missing, errors.Is(err, githubapi.ErrNotFound), stderr)
	}
}

type pages []int

func (p pages) Call(_ context.Context, _, path string, _, out any) error {
	n, err := strconv.Atoi(path[len("x?a=b&per_page=100&page="):])
	if err != nil {
		return err
	}
	if n > len(p) {
		return errors.New("no such page")
	}
	*out.(*[]int) = make([]int, p[n-1])
	return nil
}

func TestPages(t *testing.T) {
	t.Parallel()
	all, err := githubapi.Pages[int](t.Context(), pages{100, 100, 1}, "x?a=b")
	require.NoError(t, err)
	assert.Len(t, all, 201)
	_, err = githubapi.Pages[int](t.Context(), pages{100}, "x?a=b")
	require.ErrorContains(t, err, "no such page")
}

type origin string

func (o origin) Run(context.Context, string, ...string) (string, error) {
	if o == "" {
		return "", errors.New("no remote")
	}
	return string(o) + "\n", nil
}

func TestProjects(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		repo config.Repo
		git  origin
		want string
	}{
		"named":          {config.Repo{Project: "Octo/App"}, "", "octo/app"},
		"its remote":     {config.Repo{}, "git@github.com:Octo/App.git", "octo/app"},
		"no remote":      {config.Repo{}, "", ""},
		"another host":   {config.Repo{}, "https://gitlab.com/octo/app.git", ""},
		"no forge":       {config.Repo{Forge: forge.None, Project: "octo/app"}, "", ""},
		"a path trick":   {config.Repo{Project: "octo/.."}, "", ""},
		"more than that": {config.Repo{Project: "octo/app/issues"}, "", ""},
	} {
		got, err := (&githubapi.Projects{Git: tc.git, Forges: forges.New(&runner{})}).Of(t.Context(), &tc.repo)
		if tc.want == "" {
			require.ErrorIs(t, err, githubapi.ErrNoProject, name)
			continue
		}
		require.NoError(t, err, name)
		assert.Equal(t, tc.want, got, name)
	}
}
