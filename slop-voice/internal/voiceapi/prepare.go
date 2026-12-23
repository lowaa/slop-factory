package voiceapi

import (
	"context"
	"errors"

	"github.com/lowaa/slop-factory/slop-voice/internal/content"
)

// Source is what a page wants spoken about. It isn't the speech itself.
type Source struct {
	// Reply is an agent's reply, whole and as written.
	Reply content.Text
}

// Preparer turns a source into the words to synthesise, or refuses. It is
// where a reply is shortened and anything that mustn't be said is left out.
type Preparer interface {
	Prepare(ctx context.Context, s *Source) (content.Text, error)
}

var errSpeechUnavailable = errors.New("voiceapi: speaking replies isn't available yet")

// NotAvailable refuses everything: there is no filter for replies yet, and
// none is spoken without one.
type NotAvailable struct{}

// Prepare implements Preparer.
func (NotAvailable) Prepare(context.Context, *Source) (content.Text, error) {
	return content.Text{}, errSpeechUnavailable
}
