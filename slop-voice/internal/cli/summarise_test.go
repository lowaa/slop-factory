package cli_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/iotest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-voice/internal/cli"
	"github.com/lowaa/slop-factory/slop-voice/internal/pisummary"
	"github.com/lowaa/slop-factory/slop-voice/internal/pitest"
	"github.com/lowaa/slop-factory/slop-voice/internal/provider"
)

func TestMain(m *testing.M) {
	pitest.Main()
	os.Exit(m.Run())
}

const (
	private = "MARKER-private-words"
	failed  = "The integration check failed."
	// agentReply has something of each kind that a listener is or isn't told.
	agentReply = "I tidied the store, " + private + ".\n\n```diff\n--- a/x.go\n+++ b/x.go\n@@ -1 +1 @@\n-DIFFLINE\n```\n\n" + failed + "\n"
)

// bench is the summarise command with a stand-in pi, a model on this machine,
// and another that stands for a cloud.
type bench struct {
	local, cloud *pitest.Model
	disk         string // where all that is written goes
	profile      string // more of the local profile
	selected     string
	config       string
	input        io.Reader // agentReply, if nil
}

func newBench(t *testing.T) *bench {
	t.Helper()
	b := &bench{local: pitest.NewModel(t, "I tidied the store. "+failed), cloud: pitest.NewModel(t, "CLOUD"), disk: t.TempDir(), selected: "here"}
	t.Setenv("TMPDIR", b.disk)
	t.Setenv("HOME", b.disk)
	return b
}

func (b *bench) summarise(ctx context.Context, t *testing.T, args ...string) (stdout, stderr string, err error) {
	t.Helper()
	path := write(t, fmt.Sprintf(`%s
selected: {summary: %s}
summary:
  here: {adapter: pi, model: %q, endpoint: %q%s}
  cloud: {adapter: pi, model: %q, endpoint: %q, sends_off_host: true}
`, b.config, b.selected, pitest.ModelName, b.local.URL, b.profile, pitest.ModelName, b.cloud.URL))
	var out, errs bytes.Buffer
	c := cli.New(&cli.Options{Registry: provider.Registry{pisummary.Name: pisummary.Adapter(&pisummary.Options{Binary: pitest.Binary(t, "", "")})}})
	c.SetArgs(append([]string{"summarise", "--config", path}, args...))
	c.SetIn(b.input)
	if b.input == nil {
		c.SetIn(strings.NewReader(agentReply))
	}
	c.SetOut(&out)
	c.SetErr(&errs)
	err = c.ExecuteContext(ctx)
	return out.String(), errs.String(), err
}

// assertNotOnDisk looks through every file for the conversation, and says how
// many there were.
func (b *bench) assertNotOnDisk(t *testing.T) int {
	t.Helper()
	files := 0
	assert.NoError(t, filepath.WalkDir(b.disk, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		files++
		raw, err := os.ReadFile(path)
		assert.NotContains(t, string(raw), private, path)
		return err
	}))
	return files
}

func TestSummarise(t *testing.T) {
	b := newBench(t)
	during := -1
	b.local.Answer = func(*pitest.Request) string {
		during = b.assertNotOnDisk(t)
		return "I tidied the store."
	}
	out, logs, err := b.summarise(t.Context(), t, "--preset", "coach")
	require.NoError(t, err)
	assert.Equal(t, "I tidied the store. "+failed+" The details are on screen.\n", out)
	assert.Contains(t, logs, "class: failure")
	assert.NotContains(t, logs, private)
	require.Len(t, b.local.Requests(), 1)
	assert.NotContains(t, b.local.Requests()[0].Raw, "DIFFLINE")
	assert.Zero(t, b.cloud.Hits())
	assert.Positive(t, during, "pi's configuration is there while it runs")
	assert.Zero(t, b.assertNotOnDisk(t), "and nothing is afterwards")
}

func TestASummaryThatEndsBadlyLeavesNothing(t *testing.T) {
	for name, tc := range map[string]struct {
		profile string
		serve   func(stop context.CancelFunc) http.HandlerFunc
		reason  string // blank when nobody is there to listen
	}{
		"interrupted or disconnected": {serve: func(stop context.CancelFunc) http.HandlerFunc {
			return func(_ http.ResponseWriter, r *http.Request) { stop(); <-r.Context().Done() }
		}},
		"too slow": {profile: ", timeout: 1500ms", reason: "timeout", serve: func(context.CancelFunc) http.HandlerFunc {
			return func(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() }
		}},
		"an error that quotes the reply": {reason: "rejected", serve: func(context.CancelFunc) http.HandlerFunc {
			return func(w http.ResponseWriter, _ *http.Request) { http.Error(w, private, http.StatusInternalServerError) }
		}},
	} {
		t.Run(name, func(t *testing.T) {
			b := newBench(t)
			b.profile, b.config = tc.profile, "log_level: debug"
			ctx, stop := context.WithCancel(t.Context())
			defer stop()
			b.local.Serve = tc.serve(stop)
			out, logs, err := b.summarise(ctx, t)
			if tc.reason == "" {
				require.ErrorIs(t, err, context.Canceled)
				assert.Empty(t, out)
			} else {
				require.NoError(t, err)
				assert.Equal(t, "The reply is on screen. "+failed+"\n", out)
				assert.Contains(t, logs, "no summary: "+tc.reason)
			}
			assert.NotContains(t, logs, private)
			assert.Len(t, b.local.Requests(), 1, "it isn't tried again")
			assert.Zero(t, b.cloud.Hits(), "and no other provider stands in")
			assert.Zero(t, b.assertNotOnDisk(t))
		})
	}
}

func TestACloudSummariserIsRefusedUnlessChosen(t *testing.T) {
	b := newBench(t)
	b.selected = "cloud"
	_, _, err := b.summarise(t.Context(), t)
	require.ErrorContains(t, err, "local_only")
	assert.Zero(t, b.cloud.Hits())

	b.config = "local_only: false"
	b.cloud.Answer = func(*pitest.Request) string { return "I tidied the store. " + failed }
	out, _, err := b.summarise(t.Context(), t)
	require.NoError(t, err)
	assert.Contains(t, out, failed)
	assert.Len(t, b.cloud.Requests(), 1)
	assert.Zero(t, b.local.Hits())
}

func TestSummariseWithNoSummariser(t *testing.T) {
	b := newBench(t)
	b.selected = `""`
	out, logs, err := b.summarise(t.Context(), t)
	require.NoError(t, err)
	assert.Equal(t, "The reply is on screen. "+failed+"\n", out)
	assert.Contains(t, logs, "no summary: unconfigured")
	assert.Zero(t, b.local.Hits())
}

func TestSummariseRefusesWhatItCantRead(t *testing.T) {
	b := newBench(t)
	b.input = strings.NewReader(strings.Repeat("x", 1<<20+1))
	_, _, err := b.summarise(t.Context(), t)
	require.ErrorContains(t, err, "longer than 1 MiB")
	b.input = iotest.ErrReader(errors.New("gone"))
	_, _, err = b.summarise(t.Context(), t)
	require.EqualError(t, err, "gone")
	ctx, stop := context.WithCancel(t.Context())
	stop()
	b.input, b.profile = nil, ", credential_file: none"
	_, _, err = b.summarise(ctx, t)
	require.Error(t, err, "stopped while starting")
	b.config = "nonsense: true"
	_, _, err = b.summarise(t.Context(), t)
	require.ErrorContains(t, err, "nonsense")
	assert.Zero(t, b.local.Hits())
}

func TestSummariseProgressAndOptions(t *testing.T) {
	b := newBench(t)
	out, logs, err := b.summarise(t.Context(), t, "--progress")
	require.NoError(t, err)
	assert.Equal(t, failed+"\n", out)
	assert.Contains(t, logs, "class: failure")
	assert.Zero(t, b.local.Hits(), "a failure is told in its own words")
	b.input = strings.NewReader("Let me look at the store.")
	out, logs, err = b.summarise(t.Context(), t, "--progress")
	require.NoError(t, err)
	assert.Empty(t, out)
	assert.Contains(t, logs, "nothing to say")
	_, _, err = b.summarise(t.Context(), t, "--preset", "shouty")
	require.ErrorContains(t, err, "no such option")
}
