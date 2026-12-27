package voiceapi_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"connectrpc.com/connect/v2/connectproto"
	"github.com/lowaa/go-server-kit/clock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pb "github.com/lowaa/slop-factory/slop-voice/api/gen/slopvoice/v1"
	"github.com/lowaa/slop-factory/slop-voice/internal/config"
	"github.com/lowaa/slop-factory/slop-voice/internal/content"
	"github.com/lowaa/slop-factory/slop-voice/internal/provider"
	"github.com/lowaa/slop-factory/slop-voice/internal/service"
	"github.com/lowaa/slop-factory/slop-voice/internal/summary"
	"github.com/lowaa/slop-factory/slop-voice/internal/voiceapi"
	"github.com/lowaa/slop-factory/slop-voice/internal/voicetest"
)

const (
	console = "https://desk.example.test"
	wifi    = "http://192.0.2.20:7842"
)

// syncBuffer takes logs from many goroutines.
type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

type running struct {
	api  *voiceapi.API
	url  string
	logs *syncBuffer
}

func serve(t *testing.T, change func(*voiceapi.Options)) *running {
	t.Helper()
	logs := &syncBuffer{}
	logger := slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	r := voicetest.Registry()
	c, err := config.Parse([]byte(voicetest.Config), &config.Source{Adapters: r.Infos()})
	require.NoError(t, err)
	svc := service.New(&service.Options{Config: c, Builder: &provider.Builder{Registry: r}, Logger: logger})
	require.NoError(t, svc.Load(t.Context()))
	o := &voiceapi.Options{Voice: svc, Prepare: voicetest.AsWritten{}, Names: summary.New(&provider.Caller{Logger: logger, Clock: clock.Real{}}), Origins: []config.Origin{console, wifi}, Logger: logger.Handler()}
	if change != nil {
		change(o)
	}
	api, err := voiceapi.New(o)
	require.NoError(t, err)
	srv := httptest.NewServer(api)
	t.Cleanup(func() { api.Close(); srv.Close(); require.NoError(t, svc.Close()) })
	return &running{api: api, url: srv.URL, logs: logs}
}

// headers adds to every request, the WebSocket's handshake included.
type headers http.Header

func (h headers) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	for name, values := range h {
		r.Header[name] = values
	}
	return http.DefaultTransport.RoundTrip(r)
}

func (r *running) client(h http.Header) pb.VoiceServiceClient {
	return pb.NewVoiceServiceClient(connect.NewClient(connecthttp.NewTransport(&http.Client{Transport: headers(h)}, r.url,
		connecthttp.WithWebSocket(), connecthttp.WithCodecs(connectproto.NewBinaryCodec()))))
}

func from(origin string) http.Header { return http.Header{"Origin": {origin}} }

func open(ctx context.Context, c pb.VoiceServiceClient) (pb.VoiceServiceConverseClientStream, error) {
	s, err := c.Converse(ctx)
	if err != nil {
		return s, err
	}
	pcm := func(rate int32) *pb.AudioFormat {
		return &pb.AudioFormat{Encoding: pb.Encoding_ENCODING_PCM_S16LE, SampleRate: rate}
	}
	_ = s.Send(&pb.ConverseRequest{Kind: &pb.ConverseRequest_Start{Start: &pb.Start{Input: pcm(16000), Output: pcm(24000), Mode: pb.Mode_MODE_PUSH_TO_TALK}}})
	m, err := s.Receive() // says why, if the send failed
	if err == nil && m.GetReady() == nil {
		err = errors.New("not ready first")
	}
	return s, err
}

func TestWhoMayUseTheAPI(t *testing.T) {
	t.Parallel()
	with := func(h http.Header, secret string) http.Header { h.Set(voiceapi.SecretHeader, secret); return h }
	for name, tc := range map[string]struct {
		secret string
		header http.Header
		want   connect.Code // zero: admitted
	}{
		"a listed page":                {header: from(console)},
		"another listed page":          {header: from(wifi)},
		"an unlisted page":             {header: from("https://evil.example"), want: connect.CodePermissionDenied},
		"the same name, another port":  {header: from(console + ":8443"), want: connect.CodePermissionDenied},
		"the same name, plain http":    {header: from("http://desk.example.test"), want: connect.CodePermissionDenied},
		"no origin":                    {header: http.Header{}, want: connect.CodePermissionDenied},
		"a blank origin":               {header: from(""), want: connect.CodePermissionDenied},
		"null":                         {header: from("null"), want: connect.CodePermissionDenied},
		"two origins":                  {header: http.Header{"Origin": {console, console}}, want: connect.CodePermissionDenied},
		"a secret nobody asked for":    {header: with(from(console), "x")},
		"the secret":                   {secret: "open sesame", header: with(from(console), "open sesame")},
		"the wrong secret":             {secret: "open sesame", header: with(from(console), "open"), want: connect.CodeUnauthenticated},
		"no secret":                    {secret: "open sesame", header: from(console), want: connect.CodeUnauthenticated},
		"the secret from another page": {secret: "open sesame", header: with(from("https://evil.example"), "open sesame"), want: connect.CodePermissionDenied},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := serve(t, func(o *voiceapi.Options) {
				if tc.secret != "" {
					o.Secret = content.NewText(tc.secret)
				}
			})
			c := r.client(tc.header)
			ready, unary := c.GetReadiness(t.Context(), &pb.GetReadinessRequest{})
			s, stream := open(t.Context(), c)
			if tc.want == 0 {
				require.NoError(t, unary)
				require.NoError(t, stream)
				assert.True(t, ready.GetReady())
				require.NoError(t, s.CloseSend())
				_, err := s.Receive()
				require.ErrorIs(t, err, io.EOF)
				return
			}
			assert.Equal(t, tc.want, connect.CodeOf(unary))
			assert.Equal(t, tc.want, connect.CodeOf(stream))
			assert.NotContains(t, r.logs.String(), "sesame")
		})
	}
}

// The host a request is sent to isn't allowed because of that: with a name
// an attacker controls (DNS rebinding), it is their page's own origin.
func TestThePagesOwnHostIsNoExcuse(t *testing.T) {
	t.Parallel()
	r := serve(t, nil)
	_, err := open(t.Context(), r.client(from(r.url)))
	assert.Equal(t, connect.CodePermissionDenied, connect.CodeOf(err))
}

func TestAPageOnAnotherPort(t *testing.T) {
	t.Parallel()
	r := serve(t, nil)
	ask := func(origin string) *http.Response {
		req, err := http.NewRequestWithContext(t.Context(), http.MethodOptions, r.url+voiceapi.Path+"GetReadiness", nil)
		require.NoError(t, err)
		req.Header.Set("Origin", origin)
		req.Header.Set("Access-Control-Request-Method", "POST")
		res, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		require.NoError(t, res.Body.Close())
		return res
	}
	res := ask(wifi)
	assert.Equal(t, http.StatusNoContent, res.StatusCode)
	assert.Equal(t, wifi, res.Header.Get("Access-Control-Allow-Origin"))
	assert.Empty(t, res.Header.Get("Access-Control-Allow-Credentials"))
	assert.Equal(t, "Origin", res.Header.Get("Vary"))
	res = ask("https://evil.example")
	assert.Equal(t, http.StatusForbidden, res.StatusCode)
	assert.Empty(t, res.Header.Get("Access-Control-Allow-Origin"))
}

const marker = "MARKER"

// TestAConversation has every message cross a real WebSocket.
func TestAConversation(t *testing.T) {
	t.Parallel()
	r := serve(t, nil)
	s, err := open(t.Context(), r.client(from(console)))
	require.NoError(t, err)
	require.NoError(t, s.Send(&pb.ConverseRequest{Kind: &pb.ConverseRequest_InputAudio{InputAudio: &pb.InputAudio{Pcm: bytes.Repeat([]byte(marker), 32000/len(marker))}}}))
	require.NoError(t, s.Send(&pb.ConverseRequest{Kind: &pb.ConverseRequest_EndOfInput{EndOfInput: &pb.EndOfInput{}}}))
	say := func(id, text string) {
		require.NoError(t, s.Send(&pb.ConverseRequest{Kind: &pb.ConverseRequest_Speak{Speak: &pb.Speak{PlaybackId: id, Source: &pb.Speak_Reply{Reply: &pb.ReplySource{Text: text}}}}}))
	}
	say("good", marker+" two words")
	say("bad", marker+" "+voicetest.Fail)
	var transcript string
	var samples int
	ends := map[string]*pb.PlaybackEnded{}
	for transcript == "" || len(ends) < 2 {
		m, err := s.Receive()
		require.NoError(t, err)
		if m.GetTranscript() != nil {
			transcript = m.GetTranscript().GetText()
		}
		if a := m.GetSpeechAudio(); a.GetPlaybackId() == "good" {
			samples += len(a.GetPcm()) / 2
		}
		if e := m.GetPlaybackEnded(); e != nil {
			ends[e.GetPlaybackId()] = e
		}
	}
	assert.Equal(t, "heard 1.0 seconds", transcript)
	assert.Equal(t, 3*24000/5, samples)
	assert.Equal(t, pb.PlaybackEndReason_PLAYBACK_END_REASON_FINISHED, ends["good"].GetReason())
	assert.Equal(t, "internal", ends["bad"].GetFailure())

	r.api.EndStreams()
	for err == nil {
		_, err = s.Receive()
	}
	assert.Equal(t, connect.CodeUnavailable, connect.CodeOf(err), "stopping")
	r.api.Close()
	_, err = open(t.Context(), r.client(from(console)))
	assert.Equal(t, connect.CodeUnavailable, connect.CodeOf(err))
	assert.Contains(t, r.logs.String(), "provider call failed")
	for _, content := range []string{marker, "heard 1", "two words"} {
		assert.NotContains(t, r.logs.String(), content)
	}
}

func TestALongReplyFitsAndAnEndlessOneDoesnt(t *testing.T) {
	t.Parallel()
	r := serve(t, nil)
	for size, want := range map[int]connect.Code{900 << 10: 0, 1100 << 10: connect.CodeResourceExhausted} {
		s, err := open(t.Context(), r.client(from(console)))
		require.NoError(t, err)
		_ = s.Send(&pb.ConverseRequest{Kind: &pb.ConverseRequest_Speak{Speak: &pb.Speak{PlaybackId: "a", Source: &pb.Speak_Reply{Reply: &pb.ReplySource{Text: string(bytes.Repeat([]byte("x"), size))}}}}})
		var m *pb.ConverseResponse
		for err == nil && m.GetPlaybackEnded() == nil {
			m, err = s.Receive()
		}
		if want == 0 {
			require.NoError(t, err)
			require.NoError(t, s.Close())
			continue
		}
		assert.Equal(t, want, connect.CodeOf(err))
	}
}

func TestOnlySoManyStreams(t *testing.T) {
	t.Parallel()
	r := serve(t, func(o *voiceapi.Options) { o.Limits = voiceapi.DefaultLimits(); o.Limits.Streams = 1 })
	c := r.client(from(console))
	first, err := open(t.Context(), c)
	require.NoError(t, err)
	_, err = open(t.Context(), c)
	assert.Equal(t, connect.CodeResourceExhausted, connect.CodeOf(err))
	require.NoError(t, first.CloseSend())
	_, err = first.Receive()
	require.ErrorIs(t, err, io.EOF)
	next, err := open(t.Context(), c)
	require.NoError(t, err)
	require.NoError(t, next.Close())
}

func TestWhatNewNeeds(t *testing.T) {
	t.Parallel()
	_, err := voiceapi.New(&voiceapi.Options{Voice: &service.Service{}, Logger: slog.DiscardHandler})
	require.ErrorContains(t, err, "Prepare")
}
