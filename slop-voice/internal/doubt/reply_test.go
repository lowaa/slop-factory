package doubt_test

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/lowaa/slop-factory/slop-voice/internal/content"
	"github.com/lowaa/slop-factory/slop-voice/internal/doubt"
	"github.com/lowaa/slop-factory/slop-voice/internal/provider"
)

var began = time.Unix(1, 0)

func sounded(text string, sure float64) *provider.Transcription {
	return &provider.Transcription{Text: content.NewText(text), Words: []provider.Word{{Text: content.NewText(text), Confidence: sure}}}
}

// reading is texts that have been read for a minute by later.
func reading(texts ...string) (all []doubt.Reply) {
	for _, t := range texts {
		all = append(all, doubt.Reply{Text: content.NewText(t), Began: began})
	}
	return all
}

var later = began.Add(time.Minute)

func TestAnOrderToBeSilent(t *testing.T) {
	t.Parallel()
	judge := func(what *provider.Transcription, over doubt.Over, aloud ...string) *doubt.Judgement {
		return new(doubt.Orders).Judge(what, reading(aloud...), &over, later)
	}
	quiet := doubt.Over{Level: -30}
	clean := doubt.Over{Level: -30, Clean: true}
	is := func(text string, sure float64, aloud ...string) bool {
		return judge(sounded(text, sure), quiet, aloud...).Not == ""
	}
	for _, text := range []string{"Stop.", "stop!", "Please stop.", "Cancel.", "Be quiet.", "Stop talking.", "Shush"} {
		assert.True(t, is(text, 0.9), text)
		assert.False(t, is(text, 0.5), text)
	}
	for _, text := range []string{"", "Please.", "Start.", "Stop the build.", "Cancel the turn.", "Stop, stop.", "Quiet be."} {
		assert.False(t, is(text, 0.9), text)
	}
	assert.Empty(t, judge(&provider.Transcription{Text: content.NewText("Stop.")}, quiet).Not, "from an engine that never says how sure it is")
	unsure := sounded("Stop.", 0.4)
	for aloud, want := range map[string]string{"The build is green.": "not sure", "I'll stop the server.": "in the reply"} {
		j := judge(unsure, quiet, aloud)
		assert.Equal(t, want, j.Not)
		assert.InDelta(t, 0.4, j.Sure, 0)
	}
	assert.Empty(t, judge(unsure, clean, "The build is green.").Not, "it needn't be as sure over a reply that comes back clean")
	assert.Equal(t, "in the reply", judge(unsure, clean, "I'll stop the server.").Not)
	assert.Equal(t, "not sure", judge(sounded("Stop.", 0.2), clean).Not)
	assert.Equal(t, "other words", judge(sounded("Top.", 1), clean).Not)
	alone := sounded("Stop.", 0.3)
	alone.Alone = 0.6
	j := judge(alone, quiet, "The build is green.")
	assert.Empty(t, j.Not, "its engine is surer of a word said alone than it says")
	assert.InDelta(t, 0.6, j.Sure, 0)
	for aloud, want := range map[string]struct{ stop, stopIt, quiet bool }{
		"I'll stop the server.":              {false, false, true},
		"I'll stop the server and check it.": {false, false, true},
		"It stopped by itself.":              {false, false, true},
		"I started the tests.":               {false, false, true},
		"On top of that, it's quiet.":        {false, false, false},
		"The build is green.":                {true, true, true},
		"":                                   {true, true, true},
	} {
		assert.Equal(t, want.stop, is("Stop.", 0.9, "Hello.", aloud), aloud)
		assert.Equal(t, want.stopIt, is("Stop it.", 0.9, "Hello.", aloud), aloud)
		assert.Equal(t, want.quiet, is("Quiet!", 0.9, "Hello.", aloud), aloud)
	}
}

func TestAnOrderThatTheReplyHasToo(t *testing.T) {
	t.Parallel()
	all := doubt.Over{Level: -20, Clean: true, Still: true, Lone: true, Quiet: true}
	with := func(f func(*doubt.Over)) doubt.Over { o := all; f(&o); return o }
	for name, c := range map[string]struct {
		said  string
		sure  float64
		over  doubt.Over
		not   string
		lacks string
	}{
		"loud, sure, clean and still": {"Stop.", 0.6, all, "", ""},
		"as loud as an echo":          {"Stop.", 0.99, with(func(o *doubt.Over) { o.Level = -20.6 }), "in the reply", "loud and sure"},
		"not sure":                    {"Stop.", 0.59, all, "in the reply", "loud and sure"},
		"after another sound":         {"Stop.", 0.99, with(func(o *doubt.Over) { o.Clean, o.Lone = false, false }), "in the reply", "no other sound"},
		"before it can be told":       {"Stop.", 0.99, with(func(o *doubt.Over) { o.Still, o.Quiet = false, false }), "in the reply", "quiet"},
		"after another order":         {"Stop.", 0.99, with(func(o *doubt.Over) { o.Clean, o.Still = false, false }), "in the reply", "more than its echoes"},
		"something else, aloud":       {"Server.", 0.99, all, "other words", ""},
	} {
		j := new(doubt.Orders).Judge(sounded(c.said, c.sure), reading("I'll stop the server."), &c.over, later)
		assert.Equal(t, c.not, j.Not, name)
		assert.Equal(t, c.lacks, j.Lacks, name)
	}
}

func TestOnlyWhatHasBeenReadCanBeAnEcho(t *testing.T) {
	t.Parallel()
	// "stop" is after 50 letters and spaces, which take 2 s at the least.
	text := strings.Repeat("abcd ", 10) + "stop and go on"
	judge := func(r doubt.Reply, after time.Duration) bool {
		r.Began = began
		return new(doubt.Orders).Judge(sounded("Stop.", 0.9), []doubt.Reply{r}, &doubt.Over{Level: -20, From: began, Lone: true}, began.Add(after)).Not == ""
	}
	plain := doubt.Reply{Text: content.NewText(text)}
	assert.True(t, judge(plain, 1990*time.Millisecond))
	assert.False(t, judge(plain, 2010*time.Millisecond))
	fast := plain
	fast.Rate = 2
	assert.True(t, judge(fast, 990*time.Millisecond))
	assert.False(t, judge(fast, 1010*time.Millisecond))
	ended := plain
	ended.Ended = began.Add(1990 * time.Millisecond)
	assert.True(t, judge(ended, 4*time.Second), "no more of it was read")
	skipped := doubt.Reply{Text: content.NewText(strings.Repeat("ж", 100) + " stop")}
	assert.False(t, judge(skipped, 100*time.Millisecond), "a voice may skip what it can't say")
	assert.False(t, judge(doubt.Reply{Text: content.NewText("Stop there.")}, 0), "the first word")
}

func TestAWordThatIsStillToComeTakesMoreThanNone(t *testing.T) {
	t.Parallel()
	replies := []doubt.Reply{{Text: content.NewText(strings.Repeat("abcd ", 20) + "stop"), Began: began}}
	for name, c := range map[string]struct {
		sure  float64
		over  doubt.Over
		lacks string
	}{
		"loud, sure and alone": {0.6, doubt.Over{Level: -20, Lone: true}, ""},
		"not so sure":          {0.5, doubt.Over{Level: -20, Lone: true, Clean: true}, "loud and sure"},
		"quieter":              {0.9, doubt.Over{Level: -21, Lone: true, Clean: true}, "loud and sure"},
		"after another sound":  {0.9, doubt.Over{Level: -14}, "no other sound"},
	} {
		c.over.From = began
		j := new(doubt.Orders).Judge(sounded("Stop.", c.sure), replies, &c.over, began.Add(time.Second))
		assert.Equal(t, c.lacks, j.Lacks, name)
		assert.Equal(t, c.lacks == "", j.Not == "", name)
		assert.Zero(t, j.Echoes)
	}
}

func TestAnOrderSaidMoreOftenThanItWasRead(t *testing.T) {
	t.Parallel()
	loud := doubt.Over{Level: -14, Lone: true, Quiet: true}
	unsure := doubt.Over{Level: -15, Lone: true, Quiet: true}
	type try struct {
		said   string
		over   doubt.Over
		wanted bool
	}
	for name, c := range map[string]struct {
		text  string
		tries []try
	}{
		"once":                     {"I'll stop it.", []try{{"Stop.", loud, false}, {"Stop!", loud, true}}},
		"twice":                    {"I'll stop it, and stop that.", []try{{"Stop.", loud, false}, {"Stop.", loud, false}, {"Stop.", loud, true}}},
		"in other words":           {"I'll stop that.", []try{{"Stop it.", loud, false}, {"Please stop.", loud, true}}},
		"another order is no sign": {"I'll quietly stop it.", []try{{"Quiet.", loud, false}, {"Stop.", loud, false}, {"Stop.", loud, true}}},
		"nor is a quieter one":     {"I'll stop it.", []try{{"Stop.", doubt.Over{Level: -25, Lone: true, Quiet: true}, false}, {"Stop.", loud, false}, {"Stop.", loud, true}}},
		"nor with other sounds":    {"I'll stop it.", []try{{"Stop.", loud, false}, {"Stop.", doubt.Over{Level: -14, Quiet: true}, false}}},
		"nor is an unsure one":     {"I'll stop it.", []try{{"Stop.", unsure, false}, {"Stop.", loud, false}, {"Stop.", unsure, false}, {"Stop.", loud, true}}},
		"nor with noises":          {"I'll stop it.", []try{{"Stop.", loud, false}, {"Stop.", doubt.Over{Level: -14, Lone: true}, false}}},
	} {
		o := &doubt.Orders{}
		for i, try := range c.tries {
			sure := 0.9
			if try.over == unsure {
				sure = 0.89
			}
			j := o.Judge(sounded(try.said, sure), reading(c.text), &try.over, later.Add(time.Duration(i)*time.Second))
			assert.Equal(t, try.wanted, j.Not == "", "%s: %d", name, i)
		}
	}
	o := &doubt.Orders{}
	assert.Equal(t, 1, o.Judge(sounded("Stop.", 0.9), reading("I'll stop it."), &loud, later).Echoes)
	assert.Equal(t, 2, o.Judge(sounded("Stop.", 0.9), reading("I'll stop it.", "It stopped."), &loud, later).Echoes, "of either reply")
	both := []doubt.Reply{{Text: content.NewText("I'll stop it."), Began: later}, {Text: content.NewText("It is done."), Began: later}}
	assert.Equal(t, "loud and sure", o.Judge(sounded("Stop.", 0.9), both, &doubt.Over{Level: -30}, later).Lacks, "it is still to come in the first")
	next := []doubt.Reply{{Text: content.NewText("I'll stop that."), Began: later.Add(time.Second)}}
	j := o.Judge(sounded("Stop.", 0.9), next, &loud, later.Add(time.Minute))
	assert.Equal(t, "in the reply", j.Not, "those of the last reply don't count")
	assert.Zero(t, j.Before)
	assert.True(t, j.Loud)
}

func TestOnlyAWordThatWasJustPlayedCanBeAnEcho(t *testing.T) {
	t.Parallel()
	after := func(ms int) time.Time { return began.Add(time.Duration(ms) * time.Millisecond) }
	at := func(text string, from, to int) doubt.Said {
		return doubt.Said{Text: content.NewText(text), From: after(from), To: after(to)}
	}
	replies := []doubt.Reply{{
		Text: content.NewText("Stop it, then go on and stop again."), Began: began, Timed: true,
		Words: []doubt.Said{at("Stop", 0, 300), at("it", 300, 500), at("then", 900, 1200), at("stop", 5000, 5300)},
	}}
	judge := func(from int, over doubt.Over) *doubt.Judgement {
		over.Level, over.From = -20, after(from)
		return new(doubt.Orders).Judge(sounded("Stop.", 0.6), replies, &over, after(from+300))
	}
	alone := doubt.Over{Lone: true}
	for from, near := range map[int]int{0: 1, 1299: 1, 1300: 0, 4400: 0, 4401: 1, 6299: 1, 6300: 0} {
		j := judge(from, alone)
		assert.Equal(t, near, j.Near, from)
		assert.Equal(t, near == 0, j.Not == "", from)
		assert.True(t, j.Timed)
	}
	for from, own := range map[int]int{-100: -100, 400: 400, 2400: 2400, 2600: -2400, 5400: 400} {
		assert.Equal(t, time.Duration(own)*time.Millisecond, *judge(from, alone).Own, "to the nearest")
	}
	assert.True(t, judge(2000, alone).ByTiming)
	assert.False(t, judge(400, alone).ByTiming, "it doesn't count")
	assert.False(t, judge(2000, doubt.Over{Lone: true, Clean: true, Still: true}).ByTiming, "it counts in any case")
	assert.Equal(t, 1, judge(4400, alone).Echoes)
	assert.Equal(t, 2, judge(4401, alone).Echoes, "both have been played")
	assert.Equal(t, "no other sound", judge(2000, doubt.Over{}).Lacks)
	o := &doubt.Orders{}
	for _, c := range []struct {
		from int
		is   bool
	}{{400, false}, {1499, false}, {2598, false}, {3698, true}} {
		j := o.Judge(sounded("Stop.", 0.6), replies, &doubt.Over{Level: -20, From: after(c.from), Lone: true}, after(c.from+300))
		assert.Equal(t, c.is, j.Not == "", "%d: right after one that was refused", c.from)
	}
	untimed := append(replies, doubt.Reply{Text: content.NewText("All is well."), Began: began})
	assert.False(t, new(doubt.Orders).Judge(sounded("Stop.", 0.6), untimed, &doubt.Over{Level: -20, From: after(2000), Lone: true}, after(2300)).Timed)
}
