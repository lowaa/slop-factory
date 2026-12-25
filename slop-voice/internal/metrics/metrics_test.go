package metrics_test

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-voice/internal/config"
	"github.com/lowaa/slop-factory/slop-voice/internal/metrics"
	"github.com/lowaa/slop-factory/slop-voice/internal/metricstest"
	"github.com/lowaa/slop-factory/slop-voice/internal/provider"
	"github.com/lowaa/slop-factory/slop-voice/internal/service"
)

func took(d time.Duration) *time.Duration { return &d }

func TestATurnThatAPageReports(t *testing.T) {
	t.Parallel()
	m := metrics.New(&metrics.Options{})
	// On a boundary: a turn of exactly the target is within it.
	require.NoError(t, m.TurnOver(&metrics.Turn{Input: metrics.HandsFree, Outcome: metrics.Spoken,
		ToPrompt: took(time.Second), AgentWait: took(time.Hour), ToSpeech: took(1500 * time.Millisecond)}))
	now := metricstest.Of(t, m).Values
	overhead := func(le string) float64 {
		series := `slop_voice_browser_overhead_seconds_bucket{input="hands_free",le="` + le + `"}`
		require.Contains(t, now, series)
		return now[series]
	}
	assert.InDelta(t, 0, overhead("2"), 0)
	assert.InDelta(t, 1, overhead("2.5"), 0)

	// What a person held up says nothing of voice, but the agent's time counts.
	require.NoError(t, m.TurnOver(&metrics.Turn{Input: metrics.HandsFree, Outcome: metrics.AwaitedUser,
		ToPrompt: took(time.Minute), AgentWait: took(time.Second), ToSpeech: took(time.Second)}))
	// Nor is there a total of half a turn.
	require.NoError(t, m.TurnOver(&metrics.Turn{Input: metrics.PushToTalk, Outcome: metrics.Spoken, ToSpeech: took(time.Second)}))
	assert.Equal(t, map[string]float64{
		`browser_turns{input="hands_free",outcome="spoken"}`: 1, `browser_turns{input="hands_free",outcome="awaited_user"}`: 1,
		`browser_turns{input="push_to_talk",outcome="spoken"}`:       1,
		`browser_speech_to_prompt_seconds_count{input="hands_free"}`: 1,
		`browser_agent_wait_seconds_count{input="hands_free"}`:       2,
		`browser_reply_to_audio_seconds_count{input="hands_free"}`:   1,
		`browser_reply_to_audio_seconds_count{input="push_to_talk"}`: 1,
		`browser_overhead_seconds_count{input="hands_free"}`:         1,
	}, metricstest.Of(t, m).Counted())
}

func TestReportsThatCantBeTrue(t *testing.T) {
	t.Parallel()
	m := metrics.New(&metrics.Options{})
	for name, turn := range map[string]*metrics.Turn{
		"no input":          {Outcome: metrics.Spoken},
		"dictation":         {Input: metrics.Dictation, Outcome: metrics.Spoken},
		"no outcome":        {Input: metrics.HandsFree},
		"before it began":   {Input: metrics.HandsFree, Outcome: metrics.Spoken, ToPrompt: took(-1)},
		"an hour to speak":  {Input: metrics.HandsFree, Outcome: metrics.Spoken, ToSpeech: took(time.Hour)},
		"a week's thinking": {Input: metrics.HandsFree, Outcome: metrics.Spoken, AgentWait: took(7 * 24 * time.Hour)},
	} {
		require.ErrorIs(t, m.TurnOver(turn), metrics.ErrRefused, name)
	}
	m.Audible(-time.Millisecond)
	m.Audible(time.Hour)
	assert.Equal(t, map[string]float64{"browser_reports_refused": 8}, metricstest.Of(t, m).Counted())
}

// Whatever a label is given, it takes a value from its list.
func TestLabelsAreBounded(t *testing.T) {
	t.Parallel()
	m := metrics.New(&metrics.Options{})
	before := len(metricstest.Of(t, m).Values)
	for _, marker := range []string{"MARKER-1", "MARKER-2", "MARKER-3"} {
		m.StreamOpened(metrics.First, metrics.Input(marker))
		m.StreamEnded(metrics.Ending(marker))
		m.Utterance(metrics.Input(marker), metrics.Heard(marker))
		m.Strayed(metrics.Input(marker), metrics.Stray(marker))
		m.SpeechHeard(metrics.Input(marker), time.Second)
		m.TurnDetected(metrics.Input(marker), time.Second)
		m.TranscriptReady(metrics.Input(marker), time.Second)
		m.Failed(marker, provider.Reason(marker))
	}
	now := metricstest.Of(t, m)
	assert.NotContains(t, now.Text, "MARKER")
	assert.Len(t, now.Values, before+5, "one more for each that was counted")
	assert.InDelta(t, 3, now.Values[`slop_voice_failures_total{reason="other",stage="other"}`], 0)
	for _, r := range provider.Reasons() {
		m.Failed(string(config.Summary), r)
		assert.Contains(t, metricstest.Of(t, m).Counted(), `failures{reason="`+string(r)+`",stage="summary"}`)
	}
}

func TestReadiness(t *testing.T) {
	t.Parallel()
	now := &service.Readiness{Components: map[config.Kind]*service.Component{}}
	m := metrics.New(&metrics.Options{Readiness: func(context.Context) *service.Readiness { return now }})
	for _, s := range []service.State{service.Loading, service.Ready, service.Failed} {
		now.Ready = s == service.Ready
		now.Components[config.Synthesis] = &service.Component{State: s, Reason: "MARKER"}
		scrape := metricstest.Of(t, m)
		assert.NotContains(t, scrape.Text, "MARKER")
		for _, each := range []service.State{service.Unconfigured, service.Loading, service.Ready, service.Failed} {
			want := 0.0
			if each == s {
				want = 1
			}
			got, ok := scrape.Values[`slop_voice_provider_state{kind="synthesis",state="`+string(each)+`"}`]
			assert.True(t, ok)
			assert.InDelta(t, want, got, 0, "%s while %s", each, s)
		}
		want := 0.0
		if s == service.Ready {
			want = 1
		}
		assert.InDelta(t, want, scrape.Values["slop_voice_ready"], 0)
	}
}

func TestWhoIsAnswered(t *testing.T) {
	t.Parallel()
	h := metrics.New(&metrics.Options{}).Handler([]netip.Prefix{netip.MustParsePrefix("192.0.2.30/32"), netip.MustParsePrefix("2001:db8::/64")})
	own := &net.TCPAddr{IP: net.IPv4(192, 0, 2, 7), Port: 7442}
	for name, tc := range map[string]struct {
		from, host, method, path string
		header                   http.Header
		want                     int
	}{
		"this machine":                    {from: "127.0.0.1:9", want: 200},
		"this machine, over IPv6":         {from: "[::1]:9", host: "[::1]:7442", want: 200},
		"this machine, as others know it": {from: "192.0.2.7:9", host: "192.0.2.7:7442", want: 200},
		"localhost by name":               {from: "127.0.0.1:9", host: "localhost:7442", want: 200},
		"no port in the host":             {from: "127.0.0.1:9", host: "192.0.2.7", want: 200},
		"a listed address":                {from: "192.0.2.30:9", want: 200},
		"the same, as IPv6 puts it":       {from: "[::ffff:192.0.2.30]:9", want: 200},
		"in a listed range":               {from: "[2001:db8::5]:9", want: 200},
		"its neighbour":                   {from: "192.0.2.31:9", want: 403},
		"outside the range":               {from: "[2001:db8:0:1::5]:9", want: 403},
		"no address at all":               {from: "", want: 403},
		"one that says it is another": {from: "192.0.2.31:9", want: 403, header: http.Header{
			"X-Forwarded-For": {"127.0.0.1"}, "X-Real-Ip": {"192.0.2.30"}, "Forwarded": {"for=127.0.0.1"},
		}},
		"a website's name for this machine": {from: "127.0.0.1:9", host: "evil.example.test:7442", want: 403},
		"a name like an address":            {from: "127.0.0.1:9", host: "127.0.0.1.example.test", want: 403},
		"no host":                           {from: "127.0.0.1:9", host: "-", want: 403},
		"another page":                      {from: "127.0.0.1:9", path: "/", want: 404},
		"a change":                          {from: "127.0.0.1:9", method: http.MethodPost, want: 405},
	} {
		if tc.path == "" {
			tc.path = metrics.Path
		}
		if tc.method == "" {
			tc.method = http.MethodGet
		}
		r := httptest.NewRequestWithContext(context.WithValue(t.Context(), http.LocalAddrContextKey, own), tc.method, tc.path, nil)
		r.RemoteAddr, r.Host, r.Header = tc.from, "127.0.0.1:7442", tc.header
		if tc.host != "" {
			r.Host = tc.host
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		assert.Equal(t, tc.want, w.Code, name)
		if tc.want != http.StatusOK {
			assert.NotContains(t, w.Body.String(), "slop_voice_", name)
		}
	}
}
