package voiceapi

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pb "github.com/lowaa/slop-factory/slop-voice/api/gen/slopvoice/v1"
	"github.com/lowaa/slop-factory/slop-voice/internal/config"
	"github.com/lowaa/slop-factory/slop-voice/internal/content"
	"github.com/lowaa/slop-factory/slop-voice/internal/provider"
	"github.com/lowaa/slop-factory/slop-voice/internal/summary"
)

type namerFunc func(*summary.Opening) ([]content.Text, error)

func (f namerFunc) Names(_ context.Context, _ *provider.Set, o *summary.Opening) ([]content.Text, error) {
	return f(o)
}

func naming(t *testing.T, names namerFunc) (*API, *talk) {
	k := newTalk(t)
	return &API{voice: k.voice, names: names, limits: DefaultLimits(), metrics: k.metrics}, k
}

func TestSuggestNames(t *testing.T) {
	t.Parallel()
	a, k := naming(t, func(o *summary.Opening) ([]content.Text, error) {
		assert.Equal(t, "Tell me about Mars", o.Asked.Reveal())
		assert.Equal(t, []content.Text{content.NewText("Venus")}, o.Taken)
		assert.Equal(t, []string{"summary>words.example"}, o.Consents)
		return []content.Text{content.NewText("Mars"), content.NewText("Mars facts")}, nil
	})
	res, err := a.SuggestNames(t.Context(), &pb.SuggestNamesRequest{Asked: "Tell me about Mars", Taken: []string{"Venus"}, Consents: []string{"summary>words.example"}})
	require.NoError(t, err)
	assert.Equal(t, []string{"Mars", "Mars facts"}, res.GetNames())
	assert.Empty(t, res.GetFallback())
	assert.Zero(t, a.open, "it no longer counts as in use")
	assert.Empty(t, k.logs.String())
}

func TestWhyThereAreNoNames(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		err      error
		reason   string
		failures map[string]float64
	}{
		"no summariser": {&provider.Error{Kind: config.Summary, Reason: provider.ReasonUnconfigured}, "unconfigured", map[string]float64{}},
		"not agreed to": {provider.ErrConsent, "consent_needed", map[string]float64{}},
		"it failed":     {&provider.Error{Kind: config.Summary, Reason: provider.ReasonTimeout}, "timeout", map[string]float64{`failures{reason="timeout",stage="summary"}`: 1}},
	} {
		a, k := naming(t, func(*summary.Opening) ([]content.Text, error) { return nil, tc.err })
		res, err := a.SuggestNames(t.Context(), &pb.SuggestNamesRequest{Asked: "x"})
		require.NoError(t, err, name)
		assert.Equal(t, tc.reason, res.GetFallback(), name)
		assert.Empty(t, res.GetNames(), name)
		assert.Equal(t, tc.failures, k.counted(), name)
	}
}

func TestNamesThatAreRefused(t *testing.T) {
	t.Parallel()
	a, k := naming(t, func(*summary.Opening) ([]content.Text, error) { return nil, summary.ErrOptions })
	_, err := a.SuggestNames(t.Context(), &pb.SuggestNamesRequest{})
	require.ErrorIs(t, err, errBadMessage)
	gone, cancel := context.WithCancel(t.Context())
	cancel()
	_, err = a.SuggestNames(gone, &pb.SuggestNamesRequest{})
	require.ErrorIs(t, err, context.Canceled)
	k.voice.err = &provider.Error{Kind: config.Summary, Reason: provider.ReasonEngineFailed}
	res, err := a.SuggestNames(t.Context(), &pb.SuggestNamesRequest{})
	require.NoError(t, err)
	assert.NotEmpty(t, res.GetFallback())
	a.limits.Streams = 0
	_, err = a.SuggestNames(t.Context(), &pb.SuggestNamesRequest{})
	require.ErrorIs(t, err, errBusy)
	a.closed = true
	_, err = a.SuggestNames(t.Context(), &pb.SuggestNamesRequest{})
	require.Error(t, err)
	assert.Equal(t, 0, a.open)
}
