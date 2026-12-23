package media

import (
	"context"
	"errors"
	"strings"
	"unicode"

	"connectrpc.com/connect/v2"
	"github.com/google/uuid"

	"github.com/lowaa/slop-factory/slop-bot/internal/artifact"
	webv1 "github.com/lowaa/slop-factory/slop-bot/internal/webapi/gen/slopbot/web/v1"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/sqlitex"
)

type Service struct {
	Store *artifact.Store
}

func validTicket(ticket string) bool {
	return ticket == "" || ident.CheckTicketID(ident.TicketID(ticket)) == nil
}

func (s *Service) ListMedia(ctx context.Context, m *webv1.ListMediaRequest) (*webv1.ListMediaResponse, error) {
	if !validTicket(m.Ticket) || (m.AfterId != "" && uuid.Validate(m.AfterId) != nil) {
		return nil, connect.NewError(connect.CodeInvalidArgument, "invalid scope or cursor")
	}
	rows, next, err := s.Store.Page(ctx, ident.UserPrincipal(), m.Ticket, m.AfterId)
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, "media unavailable")
	}
	return &webv1.ListMediaResponse{Items: sqlitex.MapRows(rows, metadata), NextAfterId: next}, nil
}

func (s *Service) GetMedia(ctx context.Context, m *webv1.GetMediaRequest) (*webv1.GetMediaResponse, error) {
	if !validTicket(m.Ticket) || uuid.Validate(m.Id) != nil {
		return nil, connect.NewError(connect.CodeInvalidArgument, "invalid scope or id")
	}
	r, err := s.Store.Resolve(ctx, ident.UserPrincipal(), artifact.Reference{ID: m.Id, Ticket: m.Ticket})
	if errors.Is(err, artifact.ErrMissing) {
		return nil, connect.NewError(connect.CodeNotFound, "media not found")
	}
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, "media unavailable")
	}
	return &webv1.GetMediaResponse{Item: metadata(r)}, nil
}

func metadata(r *artifact.Revision) *webv1.Media {
	return &webv1.Media{Id: r.ID, Series: r.Series, Revision: r.Revision, Ticket: r.Ticket,
		Agent: r.Agent, Repo: r.Repo, DisplayName: displayName(r.Title), Size: r.Size, Sha256: r.SHA256, CreatedMs: r.CreatedMS}
}

// Worker titles are free text. Use the same restricted spelling for the
// browser label and suggested download name, never for storage or lookup.
func displayName(title string) string {
	name := strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsNumber(r) || unicode.IsMark(r) || strings.ContainsRune(" ._()-", r) {
			return r
		}
		return '_'
	}, title)
	name = strings.Trim(name, " .-")
	if name == "" {
		return "file"
	}
	return name
}
