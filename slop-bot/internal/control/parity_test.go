package control

import (
	"encoding/json"
	"math/rand/v2"
	"reflect"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/api/rpc"
	"github.com/lowaa/slop-factory/slop-bot/internal/api/wire"
)

// Every route's request and answer arrive as they would as JSON, which --json
// prints, whatever they hold: each field, a list that is empty or absent, text
// that isn't UTF-8. One thing differs, so isn't tried: a nil list, null as
// JSON, is [] over an RPC, which has only the one. The daemon's answers hold none
// (TestJSONOutputGolden).
func TestEveryRouteCarriesWhatJSONWould(t *testing.T) {
	t.Parallel()
	parity(t, api.HealthRoute)
	parity(t, api.TellRoute)
	parity(t, api.InboxRoute)
	parity(t, api.InboxAckRoute)
	parity(t, api.InboxLogRoute)
	parity(t, api.AskRoute)
	parity(t, api.DiscussRoute)
	parity(t, api.ReadyToMergeRoute)
	parity(t, api.DoneRoute)
	parity(t, api.NoteRoute)
	parity(t, api.AsksRoute)
	parity(t, api.DiscussionsRoute)
	parity(t, api.ResolveRoute)
	parity(t, api.PermitRoute)
	parity(t, api.StatusRoute)
	parity(t, api.CordonRoute)
	parity(t, api.DrainRoute)
	parity(t, api.UncordonRoute)
	parity(t, api.AutonomyRoute)
	parity(t, api.SetAutonomyRoute)
	parity(t, api.ConcurrencyRoute)
	parity(t, api.SetConcurrencyRoute)
	parity(t, api.ResetConcurrencyRoute)
	parity(t, api.HarnessesRoute)
	parity(t, api.DefaultHarnessRoute)
	parity(t, api.SetDefaultHarnessRoute)
	parity(t, api.ResetDefaultHarnessRoute)
	parity(t, api.ReloadConfigRoute)
	parity(t, api.EventsRoute)
	parity(t, api.ActivityRoute)
	parity(t, api.TranscriptRoute)
	parity(t, api.WatchRoute)
	parity(t, api.PreToolRoute)
	parity(t, api.HookTUIRoute)
	parity(t, api.AttachRoute)
	parity(t, api.LaunchedRoute)
	parity(t, api.HandBackRoute)
	parity(t, api.DetachRoute)
	parity(t, api.WorktreesRoute)
	parity(t, api.CleanWorktreesRoute)
	parity(t, api.CreateTicketRoute)
	parity(t, api.ListTicketsRoute)
	parity(t, api.GetTicketRoute)
	parity(t, api.UpdateTicketRoute)
	parity(t, api.AssignRoute)
	parity(t, api.CommentRoute)
	parity(t, api.AddBlockerRoute)
	parity(t, api.RemoveBlockerRoute)
	parity(t, api.RefreshReviewsRoute)
	parity(t, api.MoveTicketRoute)
	parity(t, api.PreviewShareRoute)
	parity(t, api.ShareRoute)
	parity(t, api.UnshareRoute)
	parity(t, api.MoveOffHostRoute)
	parity(t, api.DebtAddRoute)
	parity(t, api.DebtListRoute)
	parity(t, api.DebtGetRoute)
	parity(t, api.DebtCloseRoute)
	parity(t, api.ArtifactListRoute)
	parity(t, api.ArtifactShowRoute)
}

func parity[In, Out any](t *testing.T, route api.Route[In, Out]) {
	t.Helper()
	t.Run(route.RPC.Procedure(), func(t *testing.T) {
		t.Parallel()
		w := wireOf(route)
		// Seeded, so a failure repeats.
		f := &filler{r: rand.New(rand.NewPCG(1, 2))}
		for range 50 {
			in, viaRPC := new(In), new(In)
			f.fill(reflect.ValueOf(in).Elem(), 0)
			m, err := encodeCall(w, route, in, []CallOption{Params(make([]string, paramsOf(t, w, route.RPC))...)})
			require.NoError(t, err)
			w.DecodeRequest(sent(t, m, route.RPC.NewRequest()), viaRPC)
			assertArrivesAlike(t, in, viaRPC)

			out, got := new(Out), new(Out)
			f.fill(reflect.ValueOf(out).Elem(), 0)
			if ok, is := any(out).(*api.OK); is {
				ok.OK = true
			}
			answer := route.RPC.NewResponse()
			require.NoError(t, w.EncodeAnswer(out, answer))
			assert.True(t, w.DecodeAnswer(sent(t, answer, route.RPC.NewResponse()), got))
			assertArrivesAlike(t, out, got)
		}
	})
}

// paramsOf is how many parameters m's request takes.
func paramsOf(t *testing.T, w *wire.Route, m *rpc.Method) int {
	t.Helper()
	return len(w.DecodeRequest(m.NewRequest(), nil).Params)
}

func sent(t *testing.T, m, into proto.Message) proto.Message {
	t.Helper()
	b, err := proto.Marshal(m)
	require.NoError(t, err)
	require.NoError(t, proto.Unmarshal(b, into))
	return into
}

// assertArrivesAlike checks that v's copy off the RPC is, as JSON, its copy
// off JSON itself.
func assertArrivesAlike[T any](t *testing.T, v, viaRPC *T) {
	t.Helper()
	b, err := json.Marshal(v)
	require.NoError(t, err)
	viaJSON := new(T)
	require.NoError(t, json.Unmarshal(b, viaJSON))
	want, err := json.Marshal(viaJSON)
	require.NoError(t, err)
	got, err := json.Marshal(viaRPC)
	require.NoError(t, err)
	require.Equal(t, string(want), string(got))
}

// filler makes values up, each field set about as often as not.
type filler struct{ r *rand.Rand }

func (f *filler) fill(v reflect.Value, depth int) {
	switch v.Interface().(type) {
	case time.Time:
		if f.r.IntN(3) > 0 {
			v.Set(reflect.ValueOf(time.Unix(f.r.Int64N(4e9), f.r.Int64N(1e9)).UTC()))
		}
		return
	case []byte:
		v.SetBytes([]byte(f.pick("", "raw \xff\x00")))
		return
	case json.RawMessage:
		v.SetBytes([]byte(f.pick(`{"a": [1, 2.50],  "b":null}`, `"<x>"`, `7`, `[]`)))
		return
	}
	switch v.Kind() {
	case reflect.String:
		v.SetString(f.pick("", "plain", "caf\xe9 \xff\xfe", "é\u2028\n<&>\x00🙂", "\xe2\x82"))
	case reflect.Bool:
		v.SetBool(f.r.IntN(2) == 0)
	case reflect.Int, reflect.Int64:
		v.SetInt(f.r.Int64N(1<<40) * int64(f.r.IntN(3)-1))
	case reflect.Float64:
		v.SetFloat(f.r.Float64() * float64(f.r.IntN(2)))
	case reflect.Struct:
		for i := range v.NumField() {
			if v.Field(i).CanSet() {
				f.fill(v.Field(i), depth+1)
			}
		}
	case reflect.Pointer:
		if depth < 8 && f.r.IntN(3) > 0 {
			v.Set(reflect.New(v.Type().Elem()))
			f.fill(v.Elem(), depth+1)
		}
	case reflect.Slice:
		n := f.r.IntN(3)
		v.Set(reflect.MakeSlice(v.Type(), n, n))
		for i := range n {
			f.fill(v.Index(i), depth+1)
		}
	case reflect.Map:
		v.Set(reflect.MakeMap(v.Type()))
		for range f.r.IntN(3) {
			k, e := reflect.New(v.Type().Key()).Elem(), reflect.New(v.Type().Elem()).Elem()
			k.SetString(f.pick("a", "b", "c"))
			f.fill(e, depth+1)
			v.SetMapIndex(k, e)
		}
	default:
		panic("fill: " + v.Type().String())
	}
}

func (f *filler) pick(of ...string) string { return of[f.r.IntN(len(of))] }
