package cli_test

import (
	"context"
	"fmt"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pb "github.com/lowaa/slop-factory/slop-voice/api/gen/slopvoice/v1"
	"github.com/lowaa/slop-factory/slop-voice/internal/cli"
	"github.com/lowaa/slop-factory/slop-voice/internal/openaispeech"
	"github.com/lowaa/slop-factory/slop-voice/internal/pisummary"
	"github.com/lowaa/slop-factory/slop-voice/internal/pitest"
	"github.com/lowaa/slop-factory/slop-voice/internal/provider"
	"github.com/lowaa/slop-factory/slop-voice/internal/speechtest"
)

// spoken is the real service, with stand-ins for pi, its model and the
// speech server.
type spoken struct {
	*bench
	speech *speechtest.Server
	run    *running
	page   *caller
}

func speaking(t *testing.T) *spoken {
	t.Helper()
	s := &spoken{bench: newBench(t), speech: speechtest.New(t)}
	s.speech.Audio = make([]byte, 4800)
	return s
}

func (s *spoken) start(t *testing.T) {
	t.Helper()
	s.run = serve(t, &cli.Options{Registry: provider.Registry{
		openaispeech.Name: openaispeech.Adapter(&openaispeech.Options{}),
		pisummary.Name:    pisummary.Adapter(&pisummary.Options{Binary: pitest.Binary(t, "", "")}),
	}}, fmt.Sprintf(`
log_level: debug
allowed_origins: [%q]
selected: {synthesis: say, summary: here}
synthesis: {say: {adapter: openai-compatible, model: %q, endpoint: %q, voices: [amy]}}
summary:
  here: {adapter: pi, model: %q, endpoint: %q%s}
  cloud: {adapter: pi, model: %q, endpoint: %q, sends_off_host: true}
`, page, speechtest.Model, s.speech.URL, pitest.ModelName, s.local.URL, s.profile, pitest.ModelName, s.cloud.URL))
	require.EventuallyWithT(t, func(c *assert.CollectT) { assert.Contains(c, s.run.text(), "profile=here") }, waitFor, tick)
	s.page = call(t, s.run)
}

// ask sends a Speak and gives what comes back before and after its audio.
func (s *spoken) ask(t *testing.T, speak *pb.Speak) (*pb.SpeechPrepared, *pb.PlaybackEnded) {
	t.Helper()
	require.NoError(t, s.page.Send(&pb.ConverseRequest{Kind: &pb.ConverseRequest_Speak{Speak: speak}}))
	var prepared *pb.SpeechPrepared
	for {
		m, err := s.page.Receive()
		require.NoError(t, err)
		if m.GetSpeechPrepared() != nil {
			prepared = m.GetSpeechPrepared()
		}
		if m.GetPlaybackEnded() != nil {
			return prepared, m.GetPlaybackEnded()
		}
	}
}

func reply(id, text string) *pb.Speak {
	return &pb.Speak{PlaybackId: id, Source: &pb.Speak_Reply{Reply: &pb.ReplySource{Text: text}}}
}

// said are the bodies of what was asked of the speech server.
func (s *spoken) said() []string {
	var all []string
	for _, r := range s.speech.Requests() {
		if r.Form["input"] != "" {
			all = append(all, r.Form["input"])
		}
	}
	return all
}

// end stops the service, and checks that nothing of a reply was kept or went
// anywhere but to the chosen model.
func (s *spoken) end(t *testing.T) {
	t.Helper()
	_ = s.page.Close()
	s.run.stop()
	require.NoError(t, <-s.run.done)
	assert.NotContains(t, s.run.text(), private)
	assert.NotContains(t, s.run.text(), failed)
	assert.Zero(t, s.cloud.Hits())
	assert.Zero(t, s.assertNotOnDisk(t))
}

func TestARepliesSummaryIsSpoken(t *testing.T) {
	s := speaking(t)
	s.local.Answer = func(*pitest.Request) string { return "I tidied the store." }
	s.start(t)
	prepared, ended := s.ask(t, reply("a", agentReply))
	assert.Equal(t, pb.SpeechClass_SPEECH_CLASS_FAILURE, prepared.GetSpeechClass())
	assert.Equal(t, pb.PlaybackEndReason_PLAYBACK_END_REASON_FINISHED, ended.GetReason())
	assert.Equal(t, []string{"I tidied the store. " + failed + " The details are on screen."}, s.said())

	prepared, _ = s.ask(t, &pb.Speak{PlaybackId: "b", Source: &pb.Speak_Approval{Approval: &pb.ApprovalSource{Text: "It wants to push."}}})
	assert.Equal(t, pb.SpeechClass_SPEECH_CLASS_DECISION, prepared.GetSpeechClass())
	prepared, ended = s.ask(t, &pb.Speak{PlaybackId: "c", Source: &pb.Speak_Progress{Progress: &pb.ProgressSource{Text: "Let me look at the store."}}})
	assert.Equal(t, pb.SpeechClass_SPEECH_CLASS_NONE, prepared.GetSpeechClass())
	assert.Equal(t, pb.PlaybackEndReason_PLAYBACK_END_REASON_FINISHED, ended.GetReason())
	require.Len(t, s.said(), 2)
	assert.Equal(t, "Approval needed. It wants to push.", s.said()[1])
	prepared, _ = s.ask(t, &pb.Speak{PlaybackId: "d", Source: &pb.Speak_Announcement{Announcement: &pb.AnnouncementSource{Text: "Now in Release planning."}}})
	assert.Equal(t, pb.SpeechClass_SPEECH_CLASS_ANNOUNCEMENT, prepared.GetSpeechClass())
	assert.Equal(t, "Now in Release planning.", s.said()[2])
	assert.Len(t, s.local.Requests(), 1, "only the reply needed a model")
	s.end(t)
}

// Two conversations are open, and each has the manner it asked for.
func TestOptionsStayInTheirConversation(t *testing.T) {
	s := speaking(t)
	s.start(t)
	first := s.page
	second := call(t, s.run)
	defer func() { _ = second.Close() }()
	coach := reply("a", agentReply)
	coach.Options = &pb.SpeechOptions{Preset: pb.SpeechPreset_SPEECH_PRESET_COACH}
	s.ask(t, coach)
	s.page = second
	s.ask(t, reply("a", agentReply))
	s.page = first
	s.ask(t, reply("b", agentReply))
	require.Len(t, s.local.Requests(), 3)
	assert.Contains(t, s.local.Requests()[0].User, "coach")
	assert.NotContains(t, s.local.Requests()[1].User, "coach")
	assert.NotContains(t, s.local.Requests()[2].User, "coach", "nor does it last")
	odd := reply("c", agentReply)
	odd.Options = &pb.SpeechOptions{Preset: 99}
	_, ended := s.ask(t, odd)
	assert.Equal(t, "no_such_option", ended.GetFailure())
	s.end(t)
}

func TestASummarisersFailureStillTellsTheFailure(t *testing.T) {
	s := speaking(t)
	s.local.Serve = func(w http.ResponseWriter, _ *http.Request) { http.Error(w, private, http.StatusInternalServerError) }
	s.start(t)
	prepared, _ := s.ask(t, reply("a", agentReply))
	assert.Equal(t, "rejected", prepared.GetFallback())
	assert.Equal(t, []string{"The reply is on screen. " + failed}, s.said())
	assert.Len(t, s.local.Requests(), 1)
	s.end(t)
}

func TestLeavingWhileASummaryIsMadeEndsIt(t *testing.T) {
	for name, leave := range map[string]func(*spoken){
		"stopped": func(s *spoken) {
			_ = s.page.Send(&pb.ConverseRequest{Kind: &pb.ConverseRequest_StopPlayback{StopPlayback: &pb.StopPlayback{PlaybackId: "a"}}})
		},
		"disconnected": func(s *spoken) { _ = s.page.Close() },
	} {
		t.Run(name, func(t *testing.T) {
			s := speaking(t)
			s.profile = ", timeout: 5m" // so that only leaving can end it
			asked, gone := make(chan struct{}), make(chan struct{})
			s.local.Serve = func(_ http.ResponseWriter, r *http.Request) { close(asked); <-r.Context().Done(); close(gone) }
			s.start(t)
			require.NoError(t, s.page.Send(&pb.ConverseRequest{Kind: &pb.ConverseRequest_Speak{Speak: reply("a", agentReply)}}))
			within(t, asked)
			leave(s)
			within(t, gone)
			s.end(t)
			assert.Empty(t, s.said())
		})
	}
}

func within(t *testing.T, done <-chan struct{}) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), waitFor)
	defer cancel()
	select {
	case <-done:
	case <-ctx.Done():
		require.FailNow(t, "it never happened")
	}
}
