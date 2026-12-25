package daemon

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/artifact"
	"github.com/lowaa/slop-factory/slop-bot/internal/control"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

const imagePath = "/v1/attachments/"

var imageExtensions = map[string]string{
	"image/png":  ".png",
	"image/jpeg": ".jpg",
	"image/gif":  ".gif",
	"image/webp": ".webp",
}

var (
	// legacyImageID is a file from before images went into the artifact
	// store. Tickets still link to them.
	//
	// compat-shim: remove after 2027-02-01, and only once those files are
	// moved into the artifact store, since the links outlive any date
	// (debt 146).
	legacyImageID = regexp.MustCompile(`^[a-f0-9]{16,64}\.(png|jpg|gif|webp)$`)
	storedImageID = regexp.MustCompile(`^([a-f0-9]{8}(?:-[a-f0-9]{4}){3}-[a-f0-9]{12})\.(?:png|jpg|gif|webp)$`)
)

// imageStore keeps uploaded images (artifact.Store).
type imageStore interface {
	ticketImages
	Attach(ctx context.Context, by ident.Principal, u *artifact.Upload) (*artifact.Revision, error)
	AttachToTicket(ctx context.Context, by ident.Principal, ticket ident.TicketID, u *artifact.Upload) (*artifact.Revision, error)
}

type attachmentRoutes struct {
	store   imageStore
	tickets interface {
		Get(ctx context.Context, id ident.TicketID) (*tickets.Ticket, *tickets.BlockerSet, error)
	}
}

func (a *attachmentRoutes) register(s *control.Server) {
	control.Handle(s, api.UploadAttachmentRoute, a.upload)
}

func (a *attachmentRoutes) upload(r *control.Request, in *api.NewImage) (*api.Image, error) {
	raw, err := base64.StdEncoding.DecodeString(in.Data)
	if err != nil {
		return nil, fmt.Errorf("%w: the image isn't valid base64", artifact.ErrInvalid)
	}
	if len(raw) > api.MaxAttachmentBytes {
		return nil, fmt.Errorf("%w: the image is larger than %d MiB", artifact.ErrInvalid, api.MaxAttachmentBytes>>20)
	}
	// What the bytes are, whatever the caller says: it's how they're served.
	ctype := http.DetectContentType(raw)
	ext, ok := imageExtensions[ctype]
	if !ok {
		return nil, fmt.Errorf("%w: only png, jpeg, gif and webp images are accepted (this is %s)", artifact.ErrInvalid, ctype)
	}
	up := &artifact.Upload{Title: in.Filename, Size: int64(len(raw)), Body: bytes.NewReader(raw)}
	rev, err := a.keep(r, ident.TicketID(in.Ticket), up)
	if err != nil {
		return nil, err
	}
	id := rev.ID + ext
	return &api.Image{ID: id, URL: imagePath + id, Name: in.Filename, ContentType: ctype, Size: len(raw)}, nil
}

func (a *attachmentRoutes) keep(r *control.Request, ticket ident.TicketID, up *artifact.Upload) (*artifact.Revision, error) {
	if ticket == "" {
		ticket = r.By.Ticket
	}
	if ticket == "" {
		return a.store.Attach(r.Context(), r.By, up)
	}
	// One for a ticket that doesn't exist would never be cleaned up.
	if _, _, err := a.tickets.Get(r.Context(), ticket); err != nil {
		return nil, err
	}
	rev, err := a.store.AttachToTicket(r.Context(), r.By, ticket, up)
	if err != nil {
		return nil, err
	}
	// Deleted while the image was stored: the delete may have looked for its
	// images before this one was there.
	if _, _, err := a.tickets.Get(r.Context(), ticket); errors.Is(err, tickets.ErrNotFound) {
		return nil, errors.Join(err, a.store.DropTicket(context.WithoutCancel(r.Context()), ticket))
	}
	return rev, nil
}

// imageFiles serves uploaded images on GET /v1/attachments/<id>: the page
// names them in <img src>, which can't send a bearer token.
type imageFiles struct {
	dir   string
	store interface {
		Get(ctx context.Context, by ident.Principal, id string) (*artifact.Revision, io.ReadSeekCloser, error)
	}
}

func (f *imageFiles) ServeHTTP(rw http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.NotFound(rw, r)
		return
	}
	// The listener's own limit is for small answers.
	_ = http.NewResponseController(rw).SetWriteDeadline(time.Now().Add(api.TransferTimeout))
	id := strings.TrimPrefix(r.URL.Path, imagePath)
	if legacyImageID.MatchString(id) {
		http.ServeFile(rw, r, filepath.Join(f.dir, id)) // #nosec G703 -- id is validated by legacyImageID above
		return
	}
	m := storedImageID.FindStringSubmatch(id)
	if m == nil {
		http.NotFound(rw, r)
		return
	}
	f.serveStored(rw, r, m[1])
}

func (f *imageFiles) serveStored(rw http.ResponseWriter, r *http.Request, id string) {
	rev, body, err := f.store.Get(r.Context(), ident.UserPrincipal(), id)
	if errors.Is(err, artifact.ErrMissing) {
		http.NotFound(rw, r)
		return
	}
	if err != nil {
		http.Error(rw, "image unavailable", http.StatusInternalServerError)
		return
	}
	defer func() { _ = body.Close() }()
	// Without web.token nothing is asked for here, so what agents published
	// isn't served.
	if rev.Agent != "" {
		http.NotFound(rw, r)
		return
	}
	head, err := io.ReadAll(io.LimitReader(body, 512))
	if err != nil {
		http.Error(rw, "image unavailable", http.StatusInternalServerError)
		return
	}
	// The store holds every kind of file: only images are for this path.
	ctype := http.DetectContentType(head)
	if _, ok := imageExtensions[ctype]; !ok {
		http.NotFound(rw, r)
		return
	}
	rw.Header().Set("Content-Type", ctype)
	rw.Header().Set("Content-Security-Policy", "sandbox; default-src 'none'; frame-ancestors 'none'")
	// An id's bytes never change.
	rw.Header().Set("Cache-Control", "private, max-age=86400, immutable")
	http.ServeContent(rw, r, "", time.Time{}, body)
}
