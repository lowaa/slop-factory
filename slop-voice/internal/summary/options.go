package summary

import (
	"errors"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/lowaa/slop-factory/slop-voice/internal/content"
)

// Preset is a manner of speaking.
type Preset string

const (
	Concise         Preset = "concise"
	Coach           Preset = "coach"
	PairProgrammer  Preset = "pair_programmer"
	StatusOnly      Preset = "status_only"
	defaultPreset          = Concise
	maxHints               = 20
	maxHintLength          = 40
	charactersAWord        = 6
)

// Verbosity is how much is said, within what the preset allows.
type Verbosity string

const (
	Brief    Verbosity = "brief"
	Normal   Verbosity = "normal"
	Detailed Verbosity = "detailed"
)

// Tone is how it is said.
type Tone string

const (
	Neutral  Tone = "neutral"
	Friendly Tone = "friendly"
	Formal   Tone = "formal"
)

// Code is what is said of code, diffs and the like.
type Code string

const (
	// Cue only says that there is something on screen.
	Cue Code = "cue"
	// Described has a sentence on what the code does.
	Described Code = "described"
)

// Options are how one request wants to be spoken. They come with the request
// and are kept nowhere, so a conversation can't get another's.
type Options struct {
	Preset    Preset
	Verbosity Verbosity
	Tone      Tone
	Code      Code
	// Names are spellings to keep to, of people and projects.
	Names []content.Text
	// MoreDetail asks for more than was said the first time.
	MoreDetail bool
}

// ErrOptions means a request's options aren't ones there are.
var ErrOptions = errors.New("summary: no such option")

// style is what a preset stands for.
type style struct {
	manner string
	// words is about how many to say.
	words int
}

var styles = map[Preset]*style{
	Concise:        {"Be brief and plain.", 45},
	Coach:          {"Sound like an encouraging coach: say what was learned or why it matters, without praise that isn't earned.", 80},
	PairProgrammer: {"Sound like a colleague at the next desk, thinking it through together.", 80},
	StatusOnly:     {"Say only where things stand: done, failed, blocked or waiting, and on what. No reasons or background.", 25},
}

var tones = map[Tone]string{Neutral: "", Friendly: " Be warm.", Formal: " Be formal."}

// amounts are what each verbosity makes of a preset's words, in percent.
var amounts = map[Verbosity]int{Brief: 60, Normal: 100, Detailed: 200}

// filled is o with its blanks filled in, or ErrOptions.
func (o *Options) filled() (*Options, error) {
	f := Options{}
	if o != nil {
		f = *o
	}
	f.Preset = or(f.Preset, defaultPreset)
	f.Verbosity = or(f.Verbosity, Normal)
	f.Tone = or(f.Tone, Neutral)
	f.Code = or(f.Code, Cue)
	_, tone := tones[f.Tone]
	if styles[f.Preset] == nil || amounts[f.Verbosity] == 0 || !tone || (f.Code != Cue && f.Code != Described) || !Names(f.Names) {
		return nil, ErrOptions
	}
	return &f, nil
}

// Names reports whether all are names, and not too many.
func Names(all []content.Text) bool {
	return len(all) <= maxHints && !slices.ContainsFunc(all, func(n content.Text) bool { return !hint(n.Reveal()) })
}

func or[T comparable](v, otherwise T) T {
	var zero T
	if v == zero {
		return otherwise
	}
	return v
}

// hint allows a name, and not a sentence that could pass for instructions.
func hint(s string) bool {
	return s != "" && utf8.RuneCountInString(s) <= maxHintLength && strings.Count(s, " ") < 4 &&
		!strings.ContainsFunc(s, func(r rune) bool {
			return !unicode.IsLetter(r) && !unicode.IsDigit(r) && !strings.ContainsRune(" -_.'’", r)
		})
}

// words is about how many the summary should have.
func (o *Options) words() int {
	n := styles[o.Preset].words * amounts[o.Verbosity] / 100
	if o.MoreDetail {
		n = max(3*n, 150)
	}
	return n
}

// limit is the most characters that are said of a model's answer: it may
// run somewhat over what it was asked for.
func (o *Options) limit() int { return o.words() * charactersAWord * 3 / 2 }
