package cli_test

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pb "github.com/lowaa/slop-factory/slop-voice/api/gen/slopvoice/v1"
	"github.com/lowaa/slop-factory/slop-voice/internal/cli"
	"github.com/lowaa/slop-factory/slop-voice/internal/config"
	"github.com/lowaa/slop-factory/slop-voice/internal/metrics"
	"github.com/lowaa/slop-factory/slop-voice/internal/metricstest"
	"github.com/lowaa/slop-factory/slop-voice/internal/provider"
	"github.com/lowaa/slop-factory/slop-voice/internal/voicetest"
)

var servedMetrics = regexp.MustCompile(`msg="serving metrics" address=(\S+)`)

// watched is a service and what monitoring reads of it.
type watched struct {
	*running
	t *testing.T
}

func (w *watched) scrape() *metricstest.Scrape {
	w.t.Helper()
	m := servedMetrics.FindStringSubmatch(w.text())
	require.NotNil(w.t, m, w.text())
	status, body := get(w.t, "http://"+m[1]+metrics.Path)
	require.Equal(w.t, http.StatusOK, status)
	return metricstest.Parse(w.t, body)
}

// until waits for a value that follows from something already done.
func (w *watched) until(series string, want float64) {
	w.t.Helper()
	require.EventuallyWithT(w.t, func(c *assert.CollectT) {
		got, ok := w.scrape().Values["slop_voice_"+series]
		assert.True(c, ok, series)
		assert.InDelta(c, want, got, 0, series)
	}, waitFor, tick)
}

func get(t *testing.T, url string) (int, string) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, url, nil)
	require.NoError(t, err)
	res, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer func() { _ = res.Body.Close() }()
	body, err := io.ReadAll(res.Body)
	require.NoError(t, err)
	return res.StatusCode, string(body)
}

// cable is a connection that can be cut, with no goodbye.
type cable struct {
	*http.Transport
	mu    sync.Mutex
	conns []net.Conn
}

func newCable(t *testing.T) *cable {
	t.Helper()
	c := &cable{}
	c.Transport = &http.Transport{DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
		conn, err := (&net.Dialer{}).DialContext(ctx, network, address)
		c.mu.Lock()
		defer c.mu.Unlock()
		c.conns = append(c.conns, conn)
		return conn, err
	}}
	t.Cleanup(c.CloseIdleConnections)
	return c
}

func (c *cable) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Origin", page)
	return c.Transport.RoundTrip(r)
}

func (c *cable) cut() {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, conn := range c.conns {
		_ = conn.Close()
	}
}

const allowPage = "allowed_origins: ['" + page + "']\n"

func TestAConversationIsCountedAndNothingOfItIsKept(t *testing.T) {
	const marker = "MARKER"
	w := &watched{t: t, running: serve(t, &cli.Options{Registry: voicetest.Registry(marker + " words"), Prepare: voicetest.AsWritten{}}, voicetest.Config+allowPage)}
	w.until("ready", 1)

	c := call(t, w.running)
	m, err := c.Receive()
	require.NoError(t, err)
	assert.True(t, m.GetReady().GetTakesTimings())
	require.NoError(t, c.Send(&pb.ConverseRequest{Kind: &pb.ConverseRequest_InputAudio{InputAudio: &pb.InputAudio{Pcm: loud(1600)}}}))
	require.NoError(t, c.Send(&pb.ConverseRequest{Kind: &pb.ConverseRequest_EndOfInput{EndOfInput: &pb.EndOfInput{}}}))
	for m.GetTranscript() == nil {
		m, err = c.Receive()
		require.NoError(t, err)
	}
	require.Equal(t, marker+" words", m.GetTranscript().GetText())
	c.speak(marker+"-id", marker+" reply")
	c.hear(marker+"-id", nil, 1<<20)
	took := int32(500)
	require.NoError(t, c.Send(&pb.ConverseRequest{Kind: &pb.ConverseRequest_TurnReport{TurnReport: &pb.TurnReport{
		Input: pb.Mode_MODE_PUSH_TO_TALK, Outcome: pb.TurnOutcome_TURN_OUTCOME_SPOKEN, SpeechToPromptMs: &took, ReplyToAudioMs: &took,
	}}}))
	w.until(`browser_overhead_seconds_bucket{input="push_to_talk",le="1"}`, 1)
	c.speak(marker+"-bad", voicetest.Fail+" "+marker)
	c.hear(marker+"-bad", nil, 1<<20)
	assert.InDelta(t, 1, w.scrape().Values["slop_voice_active_streams"], 0)
	require.NoError(t, c.Close())
	w.until("active_streams", 0)

	now := w.scrape()
	assert.NotContains(t, now.Text, marker)
	assert.Equal(t, map[string]float64{
		`sessions{input="push_to_talk"}`: 1, `streams_ended{reason="closed"}`: 1,
		`utterances{input="push_to_talk",outcome="transcribed"}`:       1,
		`server_turn_detection_seconds_count{input="push_to_talk"}`:    1,
		`server_transcription_seconds_count{input="push_to_talk"}`:     1,
		`utterance_speech_seconds_count{input="push_to_talk"}`:         1,
		`server_summary_seconds_count`:                                 2,
		`server_first_audio_seconds_count`:                             1,
		`failures{reason="internal",stage="synthesis"}`:                1,
		`browser_turns{input="push_to_talk",outcome="spoken"}`:         1,
		`browser_speech_to_prompt_seconds_count{input="push_to_talk"}`: 1,
		`browser_reply_to_audio_seconds_count{input="push_to_talk"}`:   1,
		`browser_overhead_seconds_count{input="push_to_talk"}`:         1,
	}, now.Counted())
}

func loud(samples int) []byte { return []byte(strings.Repeat("\x00\x20", samples)) }

func TestALostConnectionIsToldFromAClosedOne(t *testing.T) {
	w := &watched{t: t, running: serve(t, &cli.Options{Registry: voicetest.Registry()}, voicetest.Config+allowPage)}
	first := newCable(t)
	c := callOver(t, w.running, first, pb.OpenReason_OPEN_REASON_FIRST)
	w.until(`sessions_total{input="push_to_talk"}`, 1)
	first.cut()
	w.until(`streams_ended_total{reason="lost"}`, 1)
	_ = c.Close()

	back := callOver(t, w.running, newCable(t), pb.OpenReason_OPEN_REASON_RECOVERY)
	w.until("reconnections_total", 1)
	next := callOver(t, w.running, newCable(t), pb.OpenReason_OPEN_REASON_RENEWAL)
	w.until("renewals_total", 1)
	w.until("active_streams", 2)
	require.NoError(t, back.Close())
	require.NoError(t, next.Close())
	w.until("active_streams", 0)
	w.until(`streams_ended_total{reason="closed"}`, 2)
	assert.Equal(t, map[string]float64{
		`sessions{input="push_to_talk"}`: 1, "reconnections": 1, "renewals": 1, `streams_ended{reason="lost"}`: 1, `streams_ended{reason="closed"}`: 2,
	}, w.scrape().Counted())
}

func TestReadinessIsWatchedAsItChanges(t *testing.T) {
	answer := make(chan error)
	registry := provider.Registry{"slow": {
		Info: config.AdapterInfo{Kinds: config.Kinds(), Local: true},
		New: func(ctx context.Context, _ *config.Profile) (provider.Provider, error) {
			select {
			case err := <-answer:
				return nil, err
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		},
	}}
	w := &watched{t: t, running: serve(t, &cli.Options{Registry: registry}, "selected: {transcription: a}\ntranscription: {a: {adapter: slow, model: m}}")}
	state := func(s string) string { return `provider_state{kind="transcription",state="` + s + `"}` }
	w.until(state("loading"), 1)
	w.until("ready", 0)
	w.until(`provider_state{kind="synthesis",state="unconfigured"}`, 1)
	answer <- errors.New("MARKER")
	w.until(state("failed"), 1)
	w.until(state("loading"), 0)
	assert.NotContains(t, w.scrape().Text, "MARKER")
}

// The two addresses have nothing of each other's.
func TestMetricsAreOnAnAddressOfTheirOwn(t *testing.T) {
	w := &watched{t: t, running: serve(t, &cli.Options{}, "")}
	own := servedMetrics.FindStringSubmatch(w.text())[1]
	assert.NotEqual(t, w.address, own)
	status, body := get(t, "http://"+w.address+metrics.Path)
	assert.Equal(t, http.StatusNotFound, status)
	assert.NotContains(t, body, "slop_voice")
	for _, path := range []string{"/", "/healthz", "/readyz", "/debug/pprof/"} {
		status, _ = get(t, "http://"+own+path)
		assert.Equal(t, http.StatusNotFound, status, path)
	}
	assert.Contains(t, w.scrape().Text, `slop_voice_cpu_seconds_total{process="slop_voice"}`)
}

func TestVoiceGoesOnWithoutItsMetrics(t *testing.T) {
	taken, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer func() { _ = taken.Close() }()
	r := serve(t, &cli.Options{}, "metrics: {listen: '"+taken.Addr().String()+"'}")
	assert.Contains(t, r.text(), "the metrics can't be read")
	status, _ := get(t, "http://"+r.address+"/healthz")
	assert.Equal(t, http.StatusOK, status)
	r.stop()
	require.NoError(t, <-r.done)
}

func TestExposedMetricsNeedAListOfReaders(t *testing.T) {
	_, err := run(t.Context(), &cli.Options{}, "serve", "--config", write(t, "listen: 127.0.0.1:0\nmetrics: {listen: '0.0.0.0:0'}"))
	require.ErrorContains(t, err, "metrics.allowed_clients")
	out, err := run(t.Context(), &cli.Options{}, "config", "check", "--config", write(t, "metrics: {listen: '0.0.0.0:7442', allowed_clients: [192.0.2.5]}"))
	require.NoError(t, err)
	assert.Contains(t, out, "metrics.listen: 0.0.0.0:7442")
	assert.Contains(t, out, "metrics.allowed_clients: 192.0.2.5")
}
