package install

import (
	"crypto/tls"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"testing"
	"time"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"connectrpc.com/connect/v2/connectproto"
	"github.com/stretchr/testify/require"

	pb "github.com/lowaa/slop-factory/slop-voice/api/gen/slopvoice/v1"
	"github.com/lowaa/slop-factory/slop-voice/internal/speechtest"
)

// What the tests need beside slop-voice runs in the containers too, as this
// same binary with one of these as its test. Each serves until its input
// ends, which it does when the test that started it is over.
const (
	speechRole  = "TestRoleSpeech"
	gatewayRole = "TestRoleGateway"
	pageRole    = "TestRolePage"
)

const (
	secretHeader = "X-Slop-Voice-Secret"
	cookie       = "session=signed-in"
	speechAt     = "127.0.0.1:8000"
	gatewayAt    = "0.0.0.0:8443"
	up           = "ROLE UP"
	outcome      = "OUTCOME "
	said         = "words nobody may log"
)

func role(t *testing.T, name string) {
	t.Helper()
	if os.Getenv("ROLE") != name {
		t.Skip("run by the tests, in a container")
	}
}

func serveUntilInputEnds(t *testing.T, srv *httptest.Server, address string, start func()) {
	t.Helper()
	l, err := net.Listen("tcp", address)
	require.NoError(t, err)
	_ = srv.Listener.Close()
	srv.Listener = l
	start()
	defer srv.Close()
	fmt.Println(up)
	_, _ = io.Copy(io.Discard, os.Stdin)
	srv.CloseClientConnections()
}

func forward(t *testing.T, to string, change func(*httputil.ProxyRequest)) http.Handler {
	t.Helper()
	u, err := url.Parse(to)
	require.NoError(t, err)
	return &httputil.ReverseProxy{Rewrite: func(r *httputil.ProxyRequest) {
		r.SetURL(u)
		change(r)
	}}
}

// TestRoleSpeech is a speech model's server.
func TestRoleSpeech(t *testing.T) {
	role(t, speechRole)
	stub := speechtest.New(t)
	stub.Transcript = said
	u, err := url.Parse(stub.URL)
	require.NoError(t, err)
	srv := httptest.NewUnstartedServer(forward(t, "http://"+u.Host, func(*httputil.ProxyRequest) {}))
	serveUntilInputEnds(t, srv, speechAt, srv.Start)
}

// TestRoleGateway is the HTTPS address in front of BACKEND: it asks for a
// sign-in, and sends SECRET in place of any that the browser claims to know.
func TestRoleGateway(t *testing.T) {
	role(t, gatewayRole)
	to := forward(t, os.Getenv("BACKEND"), func(r *httputil.ProxyRequest) {
		r.Out.Header.Del("Cookie")
		r.Out.Header.Set(secretHeader, os.Getenv("SECRET"))
	})
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Cookie") != cookie {
			http.Error(w, "sign in first", http.StatusUnauthorized)
			return
		}
		to.ServeHTTP(w, r)
	}))
	serveUntilInputEnds(t, srv, gatewayAt, srv.StartTLS)
}

// page sends what a browser would with each request.
type page struct {
	headers http.Header
	next    http.RoundTripper
}

func (p *page) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	for name, values := range p.headers {
		r.Header[name] = values
	}
	return p.next.RoundTrip(r)
}

// gatewaysCertificate trusts the certificate that httptest gives every
// server, the gateway included.
func gatewaysCertificate() *tls.Config {
	srv := httptest.NewTLSServer(nil)
	defer srv.Close()
	c := srv.Client().Transport.(*http.Transport).TLSClientConfig.Clone()
	c.ServerName = "example.com"
	return c
}

// TestRolePage is Console's page: it asks URL whether voice is ready, says
// something over a stream and prints what came of it.
func TestRolePage(t *testing.T) {
	role(t, pageRole)
	headers := http.Header{"Origin": {os.Getenv("ORIGIN")}}
	for name, v := range map[string]string{"Cookie": os.Getenv("COOKIE"), secretHeader: os.Getenv("SECRET")} {
		if v != "" {
			headers.Set(name, v)
		}
	}
	client := &http.Client{Transport: &page{headers: headers, next: &http.Transport{TLSClientConfig: gatewaysCertificate()}}}
	c := pb.NewVoiceServiceClient(connect.NewClient(connecthttp.NewTransport(client, os.Getenv("URL"),
		connecthttp.WithWebSocket(), connecthttp.WithCodecs(connectproto.NewBinaryCodec()))))
	fmt.Println(outcome + "readiness " + asked(t, c))
	fmt.Println(outcome + "stream " + talked(t, c))
}

func asked(t *testing.T, c pb.VoiceServiceClient) string {
	t.Helper()
	res, err := c.GetReadiness(t.Context(), &pb.GetReadinessRequest{})
	if err != nil {
		return "refused: " + connect.CodeOf(err).String()
	}
	return fmt.Sprintf("ready: %t", res.GetReady())
}

func talked(t *testing.T, c pb.VoiceServiceClient) string {
	t.Helper()
	s, err := c.Converse(t.Context())
	if err != nil {
		return "refused: " + connect.CodeOf(err).String()
	}
	defer func() { _ = s.Close() }()
	pcm := func(rate int32) *pb.AudioFormat {
		return &pb.AudioFormat{Encoding: pb.Encoding_ENCODING_PCM_S16LE, SampleRate: rate}
	}
	half := make([]byte, 16000*2/2)
	for _, m := range []*pb.ConverseRequest{
		{Kind: &pb.ConverseRequest_Start{Start: &pb.Start{Input: pcm(16000), Output: pcm(24000), Mode: pb.Mode_MODE_PUSH_TO_TALK}}},
		{Kind: &pb.ConverseRequest_InputAudio{InputAudio: &pb.InputAudio{Pcm: half}}},
		{Kind: &pb.ConverseRequest_EndOfInput{EndOfInput: &pb.EndOfInput{}}},
	} {
		if s.Send(m) != nil {
			break // Receive has the reason
		}
	}
	for ended := time.After(30 * time.Second); ; {
		select {
		case <-ended:
			return "no transcript"
		default:
		}
		m, err := s.Receive()
		if err != nil {
			return "refused: " + connect.CodeOf(err).String()
		}
		if f := m.GetInputFailed(); f != nil {
			return "failed: " + f.GetReason()
		}
		if h := m.GetTranscript(); h != nil {
			return "heard: " + h.GetText()
		}
	}
}
