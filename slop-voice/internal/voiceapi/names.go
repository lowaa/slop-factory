package voiceapi

import (
	"context"
	"errors"

	pb "github.com/lowaa/slop-factory/slop-voice/api/gen/slopvoice/v1"
	"github.com/lowaa/slop-factory/slop-voice/internal/config"
	"github.com/lowaa/slop-factory/slop-voice/internal/content"
	"github.com/lowaa/slop-factory/slop-voice/internal/provider"
	"github.com/lowaa/slop-factory/slop-voice/internal/summary"
)

// Namer thinks of names for a conversation. The real one is a
// *summary.Speaker. It uses set, which the caller holds.
type Namer interface {
	Names(ctx context.Context, set *provider.Set, o *summary.Opening) ([]content.Text, error)
}

// SuggestNames implements the generated handler.
func (a *API) SuggestNames(ctx context.Context, m *pb.SuggestNamesRequest) (*pb.SuggestNamesResponse, error) {
	if err := a.enter(); err != nil {
		return nil, err
	}
	defer a.leave()
	set, err := a.voice.Acquire()
	if err != nil {
		return a.unnamed(ctx, err)
	}
	defer set.Release()
	names, err := a.names.Names(ctx, set, &summary.Opening{
		Asked: content.NewText(m.GetAsked()), Taken: texts(m.GetTaken()), Consents: m.GetConsents(),
	})
	if err != nil {
		return a.unnamed(ctx, err)
	}
	res := &pb.SuggestNamesResponse{}
	for _, name := range names {
		res.Names = append(res.Names, name.Reveal())
	}
	return res, nil
}

// unnamed tells the page why there are no names, as it needs none to go on.
func (a *API) unnamed(ctx context.Context, err error) (*pb.SuggestNamesResponse, error) {
	switch {
	case ctx.Err() != nil:
		return nil, ctx.Err()
	case errors.Is(err, summary.ErrOptions):
		return nil, errBadMessage
	}
	reason := reasonOf(err)
	// Going without a summariser is a choice, and so is not agreeing to one.
	if reason != string(provider.ReasonUnconfigured) && !errors.Is(err, provider.ErrConsent) {
		a.metrics.Failed(string(config.Summary), provider.Reason(reason))
	}
	return &pb.SuggestNamesResponse{Fallback: reason}, nil
}
