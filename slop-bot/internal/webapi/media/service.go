package media

import (
	"context"
	"errors"
	"strings"
	"unicode"

	"connectrpc.com/connect"
	"github.com/google/uuid"

	"github.com/lowaa/slop-factory/slop-bot/internal/artifact"
	"github.com/lowaa/slop-factory/slop-bot/internal/sqlitex"
	webv1 "github.com/lowaa/slop-factory/slop-bot/internal/webapi/gen/slopbot/web/v1"
	"github.com/lowaa/slop-factory/ticketing/ident"
)

type Service struct {
	Store *artifact.Store
}

func validTicket(ticket string) bool {
	return ticket == "" || ident.CheckTicketID(ident.TicketID(ticket)) == nil
}

func (s *Service) ListMedia(ctx context.Context, req *connect.Request[webv1.ListMediaRequest]) (*connect.Response[webv1.ListMediaResponse], error) {
	m := req.Msg
	if !validTicket(m.Ticket) || (m.AfterId != "" && uuid.Validate(m.AfterId) != nil) {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("invalid scope or cursor"))
	}
	rows, next, err := s.Store.Page(ctx, ident.UserPrincipal(), m.Ticket, m.AfterId)
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, errors.New("media unavailable"))
	}
	return connect.NewResponse(&webv1.ListMediaResponse{Items: sqlitex.MapRows(rows, metadata), NextAfterId: next}), nil
}

func (s *Service) GetMedia(ctx context.Context, req *connect.Request[webv1.GetMediaRequest]) (*connect.Response[webv1.GetMediaResponse], error) {
	m := req.Msg
	if !validTicket(m.Ticket) || uuid.Validate(m.Id) != nil {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("invalid scope or id"))
	}
	r, err := s.Store.Resolve(ctx, ident.UserPrincipal(), artifact.Reference{ID: m.Id, Ticket: m.Ticket})
	if errors.Is(err, artifact.ErrMissing) {
		return nil, connect.NewError(connect.CodeNotFound, errors.New("media not found"))
	}
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, errors.New("media unavailable"))
	}
	return connect.NewResponse(&webv1.GetMediaResponse{Item: metadata(r)}), nil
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
