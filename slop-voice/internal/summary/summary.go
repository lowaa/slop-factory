// Package summary turns what an agent wrote into what is said of it. A model
// words it; package speakable's rules decide what must be in it and what
// can't be. When the model fails, what must be heard is still said.
package summary

import (
	"context"
	"errors"
	"strings"

	"github.com/lowaa/slop-factory/slop-voice/internal/config"
	"github.com/lowaa/slop-factory/slop-voice/internal/content"
	"github.com/lowaa/slop-factory/slop-voice/internal/provider"
	"github.com/lowaa/slop-factory/slop-voice/internal/speakable"
)

const (
	onScreen     = "The reply is on screen."
	detailsThere = "The details are on screen."
	approval     = "Approval needed."
	// maxFixed is the longest that is said of a text no model has seen.
	maxFixed = 200
)

// Kind is what a source is.
type Kind string

const (
	// Reply is an agent's finished reply.
	Reply Kind = "reply"
	// Progress is a message the agent sends while it works.
	Progress Kind = "progress"
	// Approval is the harness asking whether it may do something. Its text
	// says what, in words the page has chosen.
	Approval Kind = "approval"
	// Announcement is the page's own short text, never an agent's.
	Announcement Kind = "announcement"
)

// Source is what is to be spoken about.
type Source struct {
	Kind    Kind
	Text    content.Text
	Options *Options
	// NoMilestone leaves out progress that needn't be heard.
	NoMilestone bool
	// Consents are what the user has agreed to, as config.Profile.Consent.
	// Without its own, a summariser that sends data off this machine isn't
	// used, and the request ends with provider.ErrConsent.
	Consents []string
}

// Speech is what to say.
type Speech struct {
	// Class says what it is. For None there is nothing to say.
	Class speakable.Class
	Text  content.Text
	// Fallback is why the model's words weren't used, or blank.
	Fallback provider.Reason
	// Refused is the rule that the model's words broke, or blank.
	Refused speakable.Refusal
}

// ErrKind means a source is of no known kind.
var ErrKind = errors.New("summary: no such kind of source")

// Speaker prepares speech. It keeps nothing between requests.
type Speaker struct{ calling *provider.Caller }

// New is a Speaker that logs its calls with calling.
func New(calling *provider.Caller) *Speaker { return &Speaker{calling: calling} }

// Prepare says what is to be said of src, with set's selected summariser.
// It never tries another. Its error is ErrKind, ErrOptions,
// provider.ErrConsent or ctx's.
func (s *Speaker) Prepare(ctx context.Context, set *provider.Set, src *Source) (*Speech, error) {
	o, err := src.Options.filled()
	if err != nil {
		return nil, err
	}
	switch src.Kind {
	case Approval:
		return fixed(speakable.Decision, approval, src.Text), nil
	case Announcement:
		return fixed(speakable.Announcement, "", src.Text), nil
	case Reply:
		return s.reply(ctx, set, src, o)
	case Progress:
		return s.progress(ctx, set, src, o)
	}
	return nil, ErrKind
}

// fixed is text that no model has a part in.
func fixed(class speakable.Class, before string, text content.Text) *Speech {
	said := speakable.Limit(speakable.Clean(text), maxFixed).Reveal()
	said = strings.TrimSpace(before + " " + said)
	if said == "" {
		class = speakable.None
	}
	return &Speech{Class: class, Text: content.NewText(said)}
}

func (s *Speaker) reply(ctx context.Context, set *provider.Set, src *Source, o *Options) (*Speech, error) {
	d := speakable.Parse(src.Text)
	speech := &Speech{Class: d.Class(speakable.Reply)}
	if d.Prose.Empty() && (o.Code != Described || d.Code.Empty()) {
		speech.Text = without(d)
		return speech, nil
	}
	answer, err := s.ask(ctx, set, src.Consents, prompt(d, o))
	if err != nil {
		return fallBack(speech, err, without(d))
	}
	held, refused := d.Hold(answer, o.limit())
	if refused != "" {
		speech.Refused = refused
		return fallBack(speech, errUnusable, without(d))
	}
	said := held.Reveal()
	if d.OnScreen && o.Code == Cue && !strings.Contains(strings.ToLower(said), "on screen") {
		said = cue(said, speech.Class)
	}
	speech.Text = content.NewText(said)
	return speech, nil
}

// cue mentions the screen, but never after a question: the listener's turn
// comes right after that.
func cue(said string, class speakable.Class) string {
	if class == speakable.Decision {
		return detailsThere + " " + said
	}
	return said + " " + detailsThere
}

// without is what is said of a reply that has no summary.
func without(d *speakable.Document) content.Text {
	return content.NewText(strings.TrimSpace(onScreen + " " + d.Notices().Reveal()))
}

func (s *Speaker) progress(ctx context.Context, set *provider.Set, src *Source, o *Options) (*Speech, error) {
	d := speakable.Parse(src.Text)
	if d.Urgent() {
		// In its own words, and with no model that could play it down.
		return &Speech{Class: d.Class(speakable.None), Text: d.Notices()}, nil
	}
	quiet := &Speech{Class: speakable.None}
	if src.NoMilestone || d.Prose.Empty() || speakable.Intends(d.Prose) {
		return quiet, nil
	}
	answer, err := s.ask(ctx, set, src.Consents, milestonePrompt(d, o))
	if err != nil {
		return fallBack(quiet, err, content.Text{})
	}
	if strings.Contains(answer.Reveal(), nothing) || speakable.Intends(speakable.Clean(answer)) {
		return quiet, nil
	}
	said, refused := d.Hold(answer, maxFixed)
	if refused != "" {
		quiet.Refused = refused
		return fallBack(quiet, errUnusable, content.Text{})
	}
	return &Speech{Class: speakable.Milestone, Text: said}, nil
}

// errUnusable is an answer that broke the rules.
var errUnusable = &provider.Error{Kind: config.Summary, Reason: provider.ReasonBadResponse}

// fallBack is speech with text in place of the model's words, unless the
// request is over or was refused.
func fallBack(speech *Speech, err error, text content.Text) (*Speech, error) {
	if errors.Is(err, context.Canceled) || errors.Is(err, provider.ErrConsent) {
		return nil, err
	}
	speech.Text, speech.Fallback = text, provider.ReasonOf(err)
	return speech, nil
}

// ask gets the model's answer.
func (s *Speaker) ask(ctx context.Context, set *provider.Set, consents []string, p *provider.Prompt) (content.Text, error) {
	with, profile, err := set.Summariser("")
	if errors.Is(err, provider.ErrNoProfile) {
		return content.Text{}, &provider.Error{Kind: config.Summary, Reason: provider.ReasonUnconfigured}
	}
	if err != nil {
		return content.Text{}, err
	}
	if !profile.Agreed(consents) {
		return content.Text{}, provider.ErrConsent
	}
	var answer content.Text
	err = s.calling.Call(profile, func() (err error) {
		answer, err = with.Summarise(ctx, p)
		return err
	})
	return answer, err
}
