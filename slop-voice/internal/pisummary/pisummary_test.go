package pisummary_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/lowaa/go-server-kit/clock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-voice/internal/config"
	"github.com/lowaa/slop-factory/slop-voice/internal/content"
	"github.com/lowaa/slop-factory/slop-voice/internal/pisummary"
	"github.com/lowaa/slop-factory/slop-voice/internal/pitest"
	"github.com/lowaa/slop-factory/slop-voice/internal/provider"
)

const (
	marker       = "MARKER-private-words"
	instructions = "You summarise."
)

func TestMain(m *testing.M) {
	pitest.Main()
	os.Exit(m.Run())
}

type setup struct {
	binary  string
	profile string // more of the profile's YAML
	environ []string
	clock   clock.Clock
}

func summariser(t *testing.T, m *pitest.Model, o *setup) (provider.Summariser, *config.Profile) {
	t.Helper()
	if o.binary == "" {
		o.binary = pitest.Binary(t, "", "")
	}
	environ := func() []string { return append([]string{"PATH=" + os.Getenv("PATH")}, o.environ...) }
	r := provider.Registry{pisummary.Name: pisummary.Adapter(&pisummary.Options{Binary: o.binary, Environ: environ, Clock: o.clock})}
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "key"), []byte("the-real-key"), 0o600))
	c, err := config.Parse([]byte(fmt.Sprintf("selected: {summary: s}\nsummary:\n  s: {adapter: pi, model: %q, endpoint: %q, %s}\n", pitest.ModelName, m.URL, o.profile)),
		&config.Source{Path: filepath.Join(dir, "c.yaml"), Adapters: r.Infos()})
	require.NoError(t, err)
	set, err := (&provider.Builder{Registry: r}).Build(t.Context(), c, nil)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, set.Close()) })
	s, p, err := set.Summariser("")
	require.NoError(t, err)
	return s, p
}

func ask(ctx context.Context, s provider.Summariser) (string, error) {
	got, err := s.Summarise(ctx, &provider.Prompt{Instructions: instructions, Text: content.NewText(marker)})
	return got.Reveal(), err
}

func assertReason(t *testing.T, err error, want provider.Reason) {
	t.Helper()
	var known *provider.Error
	require.ErrorAs(t, err, &known)
	assert.Equal(t, want, known.Reason)
	assert.NotContains(t, err.Error(), "MARKER")
}

func TestASummaryReachesOnlyTheConfiguredModel(t *testing.T) {
	t.Parallel()
	m := pitest.NewModel(t, "Said briefly.")
	s, p := summariser(t, m, &setup{profile: "credential_file: key"})
	assert.Equal(t, 10*time.Second, p.Timeout)
	require.NoError(t, s.Ready(t.Context()))
	assert.Empty(t, m.Requests(), "being ready asks the model nothing")
	for range 2 {
		got, err := ask(t.Context(), s)
		require.NoError(t, err)
		assert.Equal(t, "Said briefly.", got)
	}
	require.Len(t, m.Requests(), 2)
	for _, r := range m.Requests() {
		assert.Equal(t, pitest.ModelName, r.Model)
		assert.Equal(t, "Bearer the-real-key", r.Authorization)
		assert.Equal(t, instructions, r.System)
		assert.Equal(t, marker, r.User, "and nothing of the summary before")
		assert.NotContains(t, r.Raw, "tools")
	}
}

func TestPiGetsOnlyTheEnvironmentItNeeds(t *testing.T) {
	t.Parallel()
	seen := filepath.Join(t.TempDir(), "environ")
	m := pitest.NewModel(t, "Said.")
	s, _ := summariser(t, m, &setup{
		binary: pitest.Binary(t, "", seen), profile: "credential_file: key",
		environ: []string{"HTTP_PROXY=http://proxy.example", "OPENAI_API_KEY=sk-x", "NODE_OPTIONS=--require=/x", "MY_SECRET=x", "LANG=en_AU.UTF-8"},
	})
	_, err := ask(t.Context(), s)
	require.NoError(t, err)
	raw, err := os.ReadFile(seen)
	require.NoError(t, err)
	for _, no := range []string{"proxy.example", "sk-x", "--require", "MY_SECRET", "MARKER", "the-real-key", pitest.ModelName, m.URL} {
		assert.NotContains(t, string(raw), no)
	}
	for _, yes := range []string{"LANG=en_AU.UTF-8", "PI_OFFLINE=1", "--no-session", "--no-tools", "--system-prompt " + instructions} {
		assert.Contains(t, string(raw), yes)
	}
}

func TestReadySaysWhatIsWrong(t *testing.T) {
	t.Parallel()
	for as, want := range map[string]provider.Reason{
		pitest.Old: provider.ReasonNotToolFree, pitest.Command: provider.ReasonNotToolFree,
		"/none": provider.ReasonHarnessUnavailable,
	} {
		o := &setup{binary: as}
		if as != "/none" {
			o.binary = pitest.Binary(t, as, "")
		}
		m := pitest.NewModel(t, "Said.")
		s, _ := summariser(t, m, o)
		assertReason(t, s.Ready(t.Context()), want)
		_, err := ask(t.Context(), s)
		assertReason(t, err, want)
		assert.Zero(t, m.Hits(), "nothing was sent")
	}
}

func TestReadyTriesEachPiOnce(t *testing.T) {
	t.Parallel()
	seen := filepath.Join(t.TempDir(), "environ")
	binary := pitest.Binary(t, "", seen)
	s, _ := summariser(t, pitest.NewModel(t, ""), &setup{binary: binary})
	starts := func() int {
		raw, err := os.ReadFile(seen)
		require.NoError(t, err)
		return strings.Count(string(raw), "ARGS --mode rpc")
	}
	require.NoError(t, s.Ready(t.Context()))
	require.NoError(t, s.Ready(t.Context()))
	assert.Equal(t, 1, starts())
	require.NoError(t, os.Chtimes(binary, time.Time{}, time.Unix(1, 0)))
	require.NoError(t, s.Ready(t.Context()))
	assert.Equal(t, 2, starts(), "another pi took its place")
}

func TestFailures(t *testing.T) {
	t.Parallel()
	quoting := func(status int) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) { http.Error(w, marker, status) }
	}
	for name, tc := range map[string]struct {
		as     string
		serve  http.HandlerFunc
		want   provider.Reason
		unsent bool
	}{
		"the model refuses": {serve: quoting(400), want: provider.ReasonRejected},
		"the model is down": {serve: quoting(503), want: provider.ReasonRejected},
		"the key is wrong":  {serve: quoting(401), want: provider.ReasonUnauthorised},
		"not an answer":     {serve: quoting(200), want: provider.ReasonBadResponse},
		"a blank answer":    {serve: func(w http.ResponseWriter, _ *http.Request) { pitest.Say(w, false, " ") }, want: provider.ReasonBadResponse},
		"cut off":           {serve: func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) }, want: provider.ReasonUnreachable},
		"a redirect": {serve: func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, "/v1/models", http.StatusTemporaryRedirect)
		}, want: provider.ReasonRejected},
		"too long":                  {serve: func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, strings.Repeat("x", 1<<20+1)) }, want: provider.ReasonBadResponse},
		"pi offers the model tools": {as: pitest.Tools, want: provider.ReasonNotToolFree, unsent: true},
		"pi runs a tool":            {as: pitest.RunsTool, want: provider.ReasonNotToolFree, unsent: true},
		"pi dies while asking": {as: pitest.DiesAsking, want: provider.ReasonHarnessUnavailable,
			serve: func(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() }},
		"pi dies": {as: pitest.Dies, want: provider.ReasonHarnessUnavailable, unsent: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m := pitest.NewModel(t, "Said.")
			m.Serve = tc.serve
			s, _ := summariser(t, m, &setup{binary: pitest.Binary(t, tc.as, "")})
			got, err := ask(t.Context(), s)
			assert.Empty(t, got)
			assertReason(t, err, tc.want)
			if !tc.unsent {
				assert.Len(t, m.Requests(), 1, "no second try")
			} else if tc.as != pitest.RunsTool { // its request can win the race with its end
				assert.Empty(t, m.Requests())
			}
		})
	}
}

func TestASessionAsksOnce(t *testing.T) {
	t.Parallel()
	m := pitest.NewModel(t, "Said.")
	s, _ := summariser(t, m, &setup{binary: pitest.Binary(t, pitest.Again, "")})
	_, err := ask(t.Context(), s)
	require.Error(t, err)
	assert.Len(t, m.Requests(), 1)
}

func TestALocalNameThatLeadsAwayIsRefused(t *testing.T) {
	t.Parallel()
	m := pitest.NewModel(t, "Said.")
	// Loopback to the config, so only the check on dialling can tell.
	s, p := summariser(t, m, &setup{})
	c, err := config.Parse([]byte("summary: {s: {adapter: pi, model: m, endpoint: 'https://192.0.2.1:9'}}"),
		&config.Source{Adapters: provider.Registry{pisummary.Name: pisummary.Adapter(&pisummary.Options{})}.Infos()})
	require.NoError(t, err)
	p.Endpoint = c.Summary["s"].Endpoint
	_, err = ask(t.Context(), s)
	assertReason(t, err, provider.ReasonDestinationRefused)
	assert.Empty(t, m.Requests(), "and no other model stood in")
}

func TestStoppingEndsTheRequest(t *testing.T) {
	t.Parallel()
	for name, stop := range map[string]bool{"cancelled": true, "too slow": false} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m := pitest.NewModel(t, "")
			asked, gone := make(chan struct{}), make(chan struct{})
			m.Serve = func(_ http.ResponseWriter, r *http.Request) {
				close(asked)
				<-r.Context().Done()
				close(gone)
			}
			clk := clock.NewFake(time.Now())
			s, p := summariser(t, m, &setup{profile: "timeout: 1h", clock: clk}) // an hour, so as to hang in real time
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			ended := make(chan error, 1)
			go func() { _, err := ask(ctx, s); ended <- err }()
			<-asked
			if stop {
				cancel()
			} else {
				clk.Advance(p.Timeout)
			}
			err := <-ended
			<-gone
			if stop {
				require.ErrorIs(t, err, context.Canceled)
				return
			}
			assertReason(t, err, provider.ReasonTimeout)
		})
	}
}

func TestAModelIsLoadedBeforeItIsNeeded(t *testing.T) {
	t.Parallel()
	m := pitest.NewModel(t, "Said.")
	clk := clock.NewFake(time.Now())
	s, _ := summariser(t, m, &setup{clock: clk})
	warm := s.(provider.Warmer).Warm
	require.NoError(t, warm(t.Context()))
	require.NoError(t, warm(t.Context()))
	require.Len(t, m.Loads(), 1, "it is loaded now")
	assert.Equal(t, pitest.ModelName, m.Loads()[0].Model)

	clk.Advance(3 * time.Minute)
	_, err := ask(t.Context(), s)
	require.NoError(t, err)
	clk.Advance(3 * time.Minute)
	require.NoError(t, warm(t.Context()))
	require.Len(t, m.Loads(), 1, "a summary keeps it loaded too")
	clk.Advance(3 * time.Minute)
	require.NoError(t, warm(t.Context()))
	require.Len(t, m.Loads(), 2)
	assert.NotContains(t, m.Loads()[1].Raw, marker)
}

func TestOneIsLoadedOnlyOnceAtATime(t *testing.T) {
	t.Parallel()
	m := pitest.NewModel(t, "")
	asked, answer := make(chan struct{}, 2), make(chan struct{})
	m.Load = func(http.ResponseWriter, *http.Request) { asked <- struct{}{}; <-answer }
	s, _ := summariser(t, m, &setup{})
	first := make(chan error, 1)
	go func() { first <- s.(provider.Warmer).Warm(t.Context()) }()
	<-asked
	require.NoError(t, s.(provider.Warmer).Warm(t.Context()))
	close(answer)
	require.NoError(t, <-first)
	assert.Len(t, m.Loads(), 1)
}

func TestAModelThatDidntLoadIsLoadedNextTime(t *testing.T) {
	t.Parallel()
	m := pitest.NewModel(t, "")
	s, _ := summariser(t, m, &setup{})
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	require.Error(t, s.(provider.Warmer).Warm(ctx))
	require.NoError(t, s.(provider.Warmer).Warm(t.Context()))
	assert.Len(t, m.Loads(), 1)
}

func TestAModelIsntLoadedUntilItAnswers(t *testing.T) {
	t.Parallel()
	m := pitest.NewModel(t, "")
	m.Load = func(w http.ResponseWriter, _ *http.Request) {
		_ = http.NewResponseController(w).Flush()
		panic(http.ErrAbortHandler)
	}
	s, _ := summariser(t, m, &setup{})
	for range 2 {
		require.Error(t, s.(provider.Warmer).Warm(t.Context()))
	}
	assert.Len(t, m.Loads(), 2)
}

func TestAModelElsewhereIsLeftAlone(t *testing.T) {
	t.Parallel()
	r := provider.Registry{pisummary.Name: pisummary.Adapter(&pisummary.Options{})}
	c, err := config.Parse([]byte("local_only: false\nselected: {summary: s}\nsummary: {s: {adapter: pi, model: m, endpoint: 'https://model.invalid/v1', sends_off_host: true}}"),
		&config.Source{Adapters: r.Infos()})
	require.NoError(t, err)
	set, err := (&provider.Builder{Registry: r}).Build(t.Context(), c, nil)
	require.NoError(t, err)
	defer func() { require.NoError(t, set.Close()) }()
	s, _, err := set.Summariser("")
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(t.Context())
	cancel() // a request would fail with this
	require.NoError(t, s.(provider.Warmer).Warm(ctx))
}

func TestAKeyThatCantBeReadIsSaidSo(t *testing.T) {
	t.Parallel()
	r := provider.Registry{pisummary.Name: pisummary.Adapter(&pisummary.Options{})}
	c, err := config.Parse([]byte("selected: {summary: s}\nsummary: {s: {adapter: pi, model: m, endpoint: 'http://127.0.0.1:1', credential_file: none}}"),
		&config.Source{Path: filepath.Join(t.TempDir(), "c.yaml"), Adapters: r.Infos()})
	require.NoError(t, err)
	set, err := (&provider.Builder{Registry: r}).Build(t.Context(), c, nil)
	require.NoError(t, err)
	defer func() { require.NoError(t, set.Close()) }()
	_, _, err = set.Summariser("")
	assertReason(t, err, provider.ReasonCredentialUnavailable)
}

func TestARequestThatIsOverStartsNothing(t *testing.T) {
	t.Parallel()
	m := pitest.NewModel(t, "Said.")
	s, _ := summariser(t, m, &setup{})
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err := ask(ctx, s)
	require.ErrorIs(t, err, context.Canceled)
	assert.Zero(t, m.Hits())
}

// Another account on this machine can reach the relay's port.
func TestTheRelayAnswersOnlyItsOwnSessions(t *testing.T) {
	t.Parallel()
	seen := filepath.Join(t.TempDir(), "environ")
	m := pitest.NewModel(t, "Said.")
	s, _ := summariser(t, m, &setup{binary: pitest.Binary(t, "", seen)})
	_, err := ask(t.Context(), s)
	require.NoError(t, err)
	raw, err := os.ReadFile(seen)
	require.NoError(t, err)
	url, used := relayOf(t, string(raw))
	for _, key := range []string{"", "guess", used} {
		req := httptest.NewRequest(http.MethodPost, url+"/chat/completions", strings.NewReader(`{}`))
		req.RequestURI = ""
		req.Header.Set("Authorization", "Bearer "+key)
		res, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		_ = res.Body.Close()
		assert.Equal(t, http.StatusUnauthorized, res.StatusCode)
	}
	assert.Len(t, m.Requests(), 1)
}

// relayOf finds the relay as pi does, and the key of the last session.
func relayOf(t *testing.T, environ string) (url, key string) {
	t.Helper()
	value := func(name string) string {
		_, rest, ok := strings.Cut(environ, "\n"+name+"=")
		require.True(t, ok, name)
		v, _, _ := strings.Cut(rest, "\n")
		return v
	}
	raw, err := os.ReadFile(filepath.Join(value("PI_CODING_AGENT_DIR"), "models.json"))
	require.NoError(t, err)
	var models struct {
		Providers map[string]struct{ BaseURL string }
	}
	require.NoError(t, json.Unmarshal(raw, &models))
	return models.Providers["slop-voice"].BaseURL, value("SLOP_VOICE_RELAY_KEY")
}

// realEnv has the tests here run the pi that is installed.
const realEnv = "SLOP_VOICE_REAL_PI"

func TestTheRealPi(t *testing.T) {
	if os.Getenv(realEnv) != "1" {
		t.Skipf("set %s=1 to run the pi that is installed", realEnv)
	}
	binary, err := exec.LookPath("pi")
	require.NoError(t, err)
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	m := pitest.NewModel(t, "Said briefly.")
	s, _ := summariser(t, m, &setup{binary: binary, profile: "credential_file: key", environ: []string{"HOME=" + os.Getenv("HOME")}})
	require.NoError(t, s.Ready(t.Context()))
	for _, text := range []string{marker, "/pwn " + marker, "!touch " + marker, "/skill:x " + marker} {
		got, err := s.Summarise(t.Context(), &provider.Prompt{Instructions: instructions, Text: content.NewText(text)})
		require.NoError(t, err)
		assert.Equal(t, "Said briefly.", got.Reveal())
		last := m.Requests()[len(m.Requests())-1]
		assert.Equal(t, text, last.User, "as written")
		assert.Contains(t, last.System, instructions)
		assert.Equal(t, pitest.ModelName, last.Model)
		assert.NotContains(t, last.Raw, `"tools"`)
	}
	require.NoError(t, filepath.WalkDir(tmp, func(path string, d fs.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() {
			return err
		}
		raw, err := os.ReadFile(path)
		assert.NotContains(t, string(raw), "MARKER", path)
		return err
	}))
	m.Serve = func(w http.ResponseWriter, _ *http.Request) { http.Error(w, marker, http.StatusServiceUnavailable) }
	_, err = ask(t.Context(), s)
	assertReason(t, err, provider.ReasonRejected)
}
