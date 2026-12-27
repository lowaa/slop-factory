// Package voiceapi is the API a page speaks: a two-way stream of audio over
// a WebSocket, and a call for whether voice can be used.
package voiceapi

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"connectrpc.com/connect/v2/connectproto"
	"github.com/lowaa/go-server-kit/web/rpc"
	"google.golang.org/protobuf/reflect/protoreflect"

	pb "github.com/lowaa/slop-factory/slop-voice/api/gen/slopvoice/v1"
	"github.com/lowaa/slop-factory/slop-voice/internal/config"
	"github.com/lowaa/slop-factory/slop-voice/internal/content"
	"github.com/lowaa/slop-factory/slop-voice/internal/metrics"
	"github.com/lowaa/slop-factory/slop-voice/internal/originguard"
	"github.com/lowaa/slop-factory/slop-voice/internal/provider"
	"github.com/lowaa/slop-factory/slop-voice/internal/service"
)

const (
	// Path is what the API's routes are under.
	Path = "/" + pb.VoiceServiceName + "/"
	// SecretHeader carries the secret, when the config names one. A browser
	// can't set it on a WebSocket: the gateway in front does.
	SecretHeader = "X-Slop-Voice-Secret" // #nosec G101 -- the header's name

	// maxMessage has room for a long reply. Audio is held to maxChunk.
	maxMessage = 1 << 20
	maxChunk   = 64 << 10
)

var (
	errStreamLimit = errors.New("this stream has lasted as long as it may: open another")
	errTooSlow     = errors.New("the connection is too slow to keep up")
	errSilent      = errors.New("nothing has been heard from the client")
	errBadMessage  = errors.New("the message isn't one the voice API allows here")
	errBusy        = errors.New("too many voice streams are open")
)

// wireErrors have Connect codes of their own, which is what the browser's
// client goes by.
var wireErrors = rpc.NewErrors(
	rpc.ErrorCode{Err: errStreamLimit, Code: "stream_limit", Connect: connect.CodeAborted},
	rpc.ErrorCode{Err: errTooSlow, Code: "too_slow", Connect: connect.CodeResourceExhausted},
	rpc.ErrorCode{Err: errSilent, Code: "silent", Connect: connect.CodeDeadlineExceeded},
	rpc.ErrorCode{Err: errBadMessage, Code: "bad_message", Connect: connect.CodeInvalidArgument},
	rpc.ErrorCode{Err: errBusy, Code: "busy", Connect: connect.CodeResourceExhausted},
)

// Voice is the running service's providers.
type Voice interface {
	provider.Source
	Readiness(ctx context.Context) *service.Readiness
	Choices(ctx context.Context) *service.Choices
}

// Limits bound a stream.
type Limits struct {
	// Renew is when a client is told to move to a new stream, Stream when one
	// is ended if nobody is speaking, and Grace how much longer it gets if
	// somebody is. A gateway checks who is calling only as a stream opens.
	Renew, Stream, Grace time.Duration
	// Heartbeat is how often each side says something, and Silence how long
	// the server waits for it.
	Heartbeat, Silence time.Duration
	// Write is how long one message may take to be sent.
	Write time.Duration
	// Ahead is how much speech is sent before it is heard, and how much
	// microphone audio a client may have unconfirmed.
	Ahead time.Duration
	// Streams is how many may be open. A renewal briefly has two.
	Streams int
}

// DefaultLimits are production's.
func DefaultLimits() *Limits {
	return &Limits{
		Renew: 28 * time.Minute, Stream: 30 * time.Minute, Grace: time.Minute,
		Heartbeat: 5 * time.Second, Silence: 20 * time.Second, Write: 10 * time.Second,
		Ahead: 2 * time.Second, Streams: 16,
	}
}

// Options configures New. All but Secret, Limits and Metrics are required.
type Options struct {
	Voice Voice
	// Prepare decides what is said for each Speak. It has no default: a page
	// must not reach a synthesiser unfiltered because nobody chose one.
	Prepare Preparer
	// Names thinks of names for conversations.
	Names   Namer
	Origins []config.Origin
	// Secret is asked for on every call, unless it is empty.
	Secret content.Text
	Logger slog.Handler
	Limits *Limits
	// Metrics counts what happens.
	Metrics *metrics.Metrics
}

// API serves the voice API. Close it before the providers.
type API struct {
	voice   Voice
	prepare Preparer
	names   Namer
	limits  *Limits
	log     *slog.Logger
	metrics *metrics.Metrics
	rpc     *rpc.Server
	handler http.Handler

	mu     sync.Mutex
	open   int
	owed   int // turns that a page has yet to report on
	closed bool
	served sync.WaitGroup
}

// New is the API, ready to serve requests under Path.
func New(o *Options) (*API, error) {
	if o.Voice == nil || o.Prepare == nil || o.Names == nil || o.Logger == nil {
		return nil, errors.New("voiceapi: Voice, Prepare, Names and Logger are required")
	}
	a := &API{voice: o.Voice, prepare: o.Prepare, names: o.Names, limits: o.Limits, log: slog.New(o.Logger), metrics: o.Metrics}
	if a.metrics == nil {
		a.metrics = metrics.New(&metrics.Options{})
	}
	if a.limits == nil {
		a.limits = DefaultLimits()
	}
	// Ready gives a page these in whole seconds.
	if a.limits.Heartbeat < time.Second || a.limits.Renew < time.Second || a.limits.Renew > a.limits.Stream {
		return nil, errors.New("voiceapi: Heartbeat and Renew are at least a second, and Renew comes before Stream")
	}
	var err error
	a.rpc, err = rpc.NewServer(&rpc.Config{
		// Whoever passes the checks below may use all of it.
		Access:        func(protoreflect.MethodDescriptor) (*rpc.Rule, error) { return rpc.Authenticated(), nil },
		Authenticator: newGate(o.Secret),
		Errors:        wireErrors,
		Logger:        o.Logger,
	})
	if err != nil {
		return nil, err
	}
	pb.RegisterVoiceServiceHandler(a.rpc.Connect(), a)
	mux := http.NewServeMux()
	// The kit's own Mount refuses a two-way stream and has no WebSockets, as
	// any site can open one with a visitor's cookies. No cookie counts here,
	// and originguard turns away every page that isn't listed. The calls keep the
	// kit's rules, errors and logging, which are the server's and not Mount's.
	connecthttp.Mount(mux, a.rpc.Connect(),
		connecthttp.WithCodecs(connectproto.NewBinaryCodec()),
		connecthttp.WithReadMaxBytes(maxMessage),
		connecthttp.WithWebSocket(),
		// Connect would refuse a listed origin that isn't the host it was
		// called at. It allows the host itself, which originguard doesn't.
		connecthttp.WithWebSocketAllowedOrigins(asStrings(o.Origins)...))
	a.handler = originguard.New(o.Origins, mux)
	return a, nil
}

func asStrings(origins []config.Origin) []string {
	all := make([]string, len(origins))
	for i, o := range origins {
		all[i] = string(o)
	}
	return all
}

// ServeHTTP implements http.Handler.
func (a *API) ServeHTTP(w http.ResponseWriter, r *http.Request) { a.handler.ServeHTTP(w, r) }

// EndStreams tells every open stream that the server is stopping.
func (a *API) EndStreams() { a.rpc.EndStreams() }

// Close ends the streams and waits for them: nothing uses a provider
// afterwards. http.Server's own shutdown doesn't know about WebSockets.
func (a *API) Close() {
	a.mu.Lock()
	a.closed = true
	a.mu.Unlock()
	a.EndStreams()
	a.served.Wait()
}

func (a *API) enter() error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.closed {
		return rpc.ErrStopping
	}
	if a.open >= a.limits.Streams {
		return errBusy
	}
	a.open++
	a.served.Add(1)
	return nil
}

func (a *API) leave() {
	a.mu.Lock()
	a.open--
	a.mu.Unlock()
	a.served.Done()
}

// Converse implements the generated handler.
func (a *API) Converse(ctx context.Context, stream pb.VoiceServiceConverseServerStream) error {
	if err := a.enter(); err != nil {
		return err
	}
	defer a.leave()
	a.metrics.StreamConnected()
	defer a.metrics.StreamGone()
	c := newConversation(a, stream)
	err := c.run(ctx)
	if c.listener != nil {
		a.metrics.StreamEnded(endingOf(err, c.goodbye))
	}
	return err
}

var states = map[service.State]pb.ComponentState{
	service.Unconfigured: pb.ComponentState_COMPONENT_STATE_UNCONFIGURED,
	service.Loading:      pb.ComponentState_COMPONENT_STATE_LOADING,
	service.Ready:        pb.ComponentState_COMPONENT_STATE_READY,
	service.Failed:       pb.ComponentState_COMPONENT_STATE_FAILED,
}

// GetReadiness implements the generated handler.
func (a *API) GetReadiness(ctx context.Context, _ *pb.GetReadinessRequest) (*pb.GetReadinessResponse, error) {
	now := a.voice.Readiness(ctx)
	res := &pb.GetReadinessResponse{Ready: now.Ready}
	for _, kind := range config.Kinds() {
		if c := now.Components[kind]; c != nil {
			res.Components = append(res.Components, ComponentOf(kind, c))
		}
	}
	return res, nil
}

// ComponentOf is c as a page is told it.
func ComponentOf(kind config.Kind, c *service.Component) *pb.Component {
	return &pb.Component{Kind: string(kind), State: states[c.State], Reason: string(c.Reason)}
}

// gate is the kit's Authenticator for a secret that is optional.
type gate struct {
	asks bool
	want [sha256.Size]byte
}

func newGate(secret content.Text) *gate {
	return &gate{asks: !secret.Empty(), want: sha256.Sum256([]byte(secret.Reveal()))}
}

// Authenticate implements rpc.Authenticator.
func (g *gate) Authenticate(ctx context.Context, call *rpc.Call) (context.Context, error) {
	if !g.asks {
		return ctx, nil
	}
	given := sha256.Sum256([]byte(call.Header(SecretHeader)))
	if subtle.ConstantTimeCompare(given[:], g.want[:]) != 1 {
		return nil, rpc.ErrUnauthenticated
	}
	return ctx, nil
}

// Anonymous implements rpc.Authenticator. No method is public.
func (*gate) Anonymous(context.Context, *rpc.Call) error { return rpc.ErrForbidden }
