package pronounce_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-voice/internal/kokorotest"
	"github.com/lowaa/slop-factory/slop-voice/internal/pronounce"
)

// guesser says a word between stars, but none with a q.
type guesser struct{ err error }

func (g *guesser) Guess(_ context.Context, d pronounce.Dialect, word string) (string, error) {
	if strings.Contains(word, "q") {
		return "", g.err
	}
	return "*" + word + "*", g.err
}

func voice(t *testing.T, d pronounce.Dialect, own pronounce.Entries) *pronounce.Voice {
	t.Helper()
	l, err := pronounce.NewLexicon(d, strings.NewReader(kokorotest.Dictionary()), strings.NewReader(`{"build": "wrong", "silver": "sˈIlvə"}`))
	require.NoError(t, err)
	v, err := pronounce.NewVoice(l, &guesser{}, own)
	require.NoError(t, err)
	return v
}

func say(t *testing.T, v *pronounce.Voice, text string) string {
	t.Helper()
	sounds, err := v.Say(t.Context(), text)
	require.NoError(t, err)
	parts := make([]string, len(sounds))
	for i, s := range sounds {
		parts[i] = s.Phonemes
		if s.Mark != 0 {
			parts[i] = string(s.Mark)
		}
	}
	return strings.Join(parts, " ")
}

func TestSaysWords(t *testing.T) {
	v := voice(t, pronounce.British, nil)
	for text, want := range map[string]string{
		"":                            "",
		"Build, silver Linux linux":   "bˈIld , sˈIlvə lˈInəks lˈInəks",
		"the build the apple the":     "ðə bˈIld ði ˈApl ðə",
		"to build to apple to":        "tə bˈIld tʊ ˈApl *to*",
		"a build an apple A":          "ɐ bˈIld ɐn ˈApl ˈA",
		"A build I":                   "ɐ bˈIld ˌI",
		"to use the use":              "tə jˈUz ðə jˈUs",
		"I read it have read":         "ˌI ɹˈId It *have* ɹˈEd",
		"API PR IT ID US":             "ˌApˌiːˈI ˌPˈR ˌIˈT ˌIˈD ˌUˈS",
		"ASCII NOT BUILD":             "ˈAski nˌOt bˈIld",
		"PRs PR's IDs":                "ˌPˈRz ˌPˈRz ˌIˈDz",
		"UNKNOWN QUQAQAQ":             "*unknown* ˌQˌUˌQˌAˌQˌAˈQ",
		"npm x U.S. t2":               "ˌNˌPˈM ˈX ˌUˈS . ˈT tˈU",
		"unknown unknown's":           "*unknown* *unknown*z",
		"builds caches fixes stops":   "bˈIldz kˈASz fˈIksɪz stˈOps",
		"retries retried build's":     "ɹitɹˈIz ɹitɹˈId bˈIldz",
		"needed cached fixed stopped": "nˈIdɪd kˈASd fˈIkst stˈOpt",
		"wanted using fixing":         "wˈOntɪd jˈUzɪŋ fˈIksɪŋ",
		"stopping monitoring thing":   "stˈOpɪŋ mˈOnItəɹɪŋ *thing*",
		"tests' glass":                "tˈEsts *glass*",
	} {
		assert.Equal(t, want, say(t, v, text), text)
	}
}

func TestSaysEndingsAsAmericansDo(t *testing.T) {
	v := voice(t, pronounce.American, nil)
	assert.Equal(t, "fˈIksᵻz nˈIdᵻd wˈOntᵻd wˈOntɪŋ ɹˈIɾɪŋ mˈOnItəɪŋ", say(t, v, "fixes needed wanted wanting writing monitoring"))
}

func TestOwnEntriesComeFirst(t *testing.T) {
	v := voice(t, pronounce.British, pronounce.Entries{
		"Kubectl": "cube control", "build": "/bˈA/", "GitHub": "one-two", "US": "test", "k8s": "/kˈAts/", "api": "apple", "loop": "loop",
	})
	for text, want := range map[string]string{
		"kubectl Kubectl KUBECTL": "kjˈUb kəntɹˈOl kjˈUb kəntɹˈOl kjˈUb kəntɹˈOl",
		"build builds Build's":    "bˈA bˈAz bˈAz",
		"github GitHub":           "wˈʊn tˈU wˈʊn tˈU",
		"US us":                   "tˈEst *us*",
		"k8s, my-k8s!":            "kˈAts , *my* kˈAts !",
		"the api":                 "ði ˈApl",
		"loop":                    "*loop*",
	} {
		assert.Equal(t, want, say(t, v, text), text)
	}

	once := v.With(pronounce.Entries{"build": "/kˈO/"})
	assert.Equal(t, "kˈO kjˈUb kəntɹˈOl", say(t, once, "build kubectl"))
	assert.Equal(t, "bˈA", say(t, v, "build"), "it was for one request")
	assert.Same(t, v, v.With(nil))
}

func TestCheckNamesEntriesWithoutQuotingThem(t *testing.T) {
	require.NoError(t, pronounce.Entries{"a": "b c", "k8s": "/kˈAts/", "O'Neil": "oh-neal's"}.Check())
	for word, sound := range map[string]string{
		"": "one", "two words": "one", strings.Repeat("w", 65): "one", "secret1": "", "secret2": "//", "secret3": "/ /", "secret4": "/ж/",
		"secret5": "one2", "secret6": "one  two", "secret7": "/kˈAts", "secret8": strings.Repeat("a", 201),
	} {
		err := pronounce.Entries{"aaa": "fine", word: sound}.Check()
		require.Error(t, err, "%q", word)
		assert.NotContains(t, err.Error(), "secret")
	}
	require.ErrorContains(t, pronounce.Entries{"aaa": "fine", "bbb": "2"}.Check(), "entry 2")
}

func TestCorrectionsAreValidForBothDialects(t *testing.T) {
	for _, d := range []pronounce.Dialect{pronounce.British, pronounce.American} {
		e, err := pronounce.Corrections(d)
		require.NoError(t, err)
		assert.NotEmpty(t, e["kubernetes"])
	}
}

func TestPassesOnAFailedGuess(t *testing.T) {
	l, err := pronounce.NewLexicon(pronounce.British, strings.NewReader(kokorotest.Dictionary()))
	require.NoError(t, err)
	failed := errors.New("failed")
	v, err := pronounce.NewVoice(l, &guesser{err: failed}, pronounce.Entries{"mine": "unknown"})
	require.NoError(t, err)
	for _, text := range []string{"unknown", "mine"} {
		_, err = v.Say(t.Context(), text)
		require.ErrorIs(t, err, failed)
	}
}

func TestRefusesABrokenDictionary(t *testing.T) {
	for _, d := range []string{`nonsense`, `{"a": 3}`, `{"A": "ˈA"}`} {
		_, err := pronounce.NewLexicon(pronounce.British, strings.NewReader(d))
		require.Error(t, err)
	}
}

func TestAmericansTapATBetweenVowels(t *testing.T) {
	assert.Equal(t, "ɹˈIɾɪŋ nˌOɾᵻd tˈEstᵻd", say(t, voice(t, pronounce.American, nil), "writing noted tested"))
	assert.Equal(t, "ɹˈItɪŋ nˌOtɪd tˈEstɪd", say(t, voice(t, pronounce.British, nil), "writing noted tested"))
}

func TestSpellsAndGuessesWhatHasNoStem(t *testing.T) {
	assert.Equal(t, "*foobed* *foobing*", say(t, voice(t, pronounce.British, nil), "foobed é foobing"))
}
