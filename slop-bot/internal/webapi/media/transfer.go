package media

import (
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"google.golang.org/protobuf/encoding/protojson"

	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/artifact"
	"github.com/lowaa/slop-factory/ticketing/ident"
)

func (s *Service) Register(mux *http.ServeMux) {
	mux.HandleFunc("POST /media/attachments", s.upload)
	mux.HandleFunc("GET /media/attachments/{id}/{mode}", s.serve)
	mux.HandleFunc("GET /media/tickets/{ticket}/{id}/{mode}", s.serve)
}

func allowed(r *http.Request) bool {
	origin, site := r.Header.Values("Origin"), r.Header.Values("Sec-Fetch-Site")
	// Same-origin media elements and links can omit Origin on GET.
	same := slices.Equal(site, []string{"same-origin"})
	if len(origin) == 0 {
		return r.Method != http.MethodPost && (same || len(site) == 0 && ownPage(r))
	}
	return len(site) == 0 || same
}

// ownPage stands in for the metadata browsers leave out over plain HTTP to a
// network address. No page can send another's Referer, the app's policy sends
// its own, and Host is checked before this.
func ownPage(r *http.Request) bool {
	referer := r.Header.Values("Referer")
	return len(referer) == 1 && strings.HasPrefix(referer[0], "http://"+r.Host+"/")
}

func begin(w http.ResponseWriter, r *http.Request) bool {
	if !allowed(r) || r.URL.RawQuery != "" {
		http.Error(w, "same-origin media request required", http.StatusForbidden)
		return false
	}
	c := http.NewResponseController(w)
	deadline := time.Now().Add(api.TransferTimeout)
	if c.SetWriteDeadline(deadline) != nil || (r.Method == http.MethodPost && c.SetReadDeadline(deadline) != nil) {
		http.Error(w, "transfer unavailable", http.StatusInternalServerError)
		return false
	}
	return true
}

func (s *Service) upload(w http.ResponseWriter, r *http.Request) {
	if !begin(w, r) {
		return
	}
	name, err := url.PathUnescape(r.Header.Get("X-File-Name"))
	if err != nil || len(r.Header.Values("X-File-Name")) != 1 || !utf8.ValidString(name) ||
		len(name) > 256 || strings.TrimSpace(name) == "" || r.ContentLength < 0 ||
		!slices.Equal(r.Header.Values("Content-Type"), []string{"application/octet-stream"}) || r.Header.Get("Content-Encoding") != "" {
		http.Error(w, "invalid upload", http.StatusBadRequest)
		return
	}
	item, err := s.Store.Attach(r.Context(), ident.UserPrincipal(), &artifact.Upload{
		Title: displayName(name), Size: r.ContentLength, Body: r.Body,
	})
	if err != nil {
		if errors.Is(err, artifact.ErrQuota) || errors.Is(err, artifact.ErrInvalid) {
			http.Error(w, "upload exceeds limits or size mismatch", http.StatusRequestEntityTooLarge)
			return
		}
		http.Error(w, "upload failed", http.StatusInternalServerError)
		return
	}
	data, err := protojson.Marshal(metadata(item))
	if err != nil {
		http.Error(w, "metadata unavailable", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	_, _ = w.Write(data)
}

func (s *Service) serve(w http.ResponseWriter, r *http.Request) {
	if !begin(w, r) {
		return
	}
	ticket, id, mode := r.PathValue("ticket"), r.PathValue("id"), r.PathValue("mode")
	if !validTicket(ticket) || uuid.Validate(id) != nil || (mode != "content" && mode != "download") {
		http.NotFound(w, r)
		return
	}
	item, body, err := s.Store.OpenReference(r.Context(), ident.UserPrincipal(), artifact.Reference{ID: id, Ticket: ticket})
	if err != nil {
		if errors.Is(err, artifact.ErrMissing) {
			http.NotFound(w, r)
			return
		}
		http.Error(w, "content unavailable", http.StatusInternalServerError)
		return
	}
	defer func() { _ = body.Close() }()
	if len(r.Header.Values("Range")) > 1 || strings.Contains(r.Header.Get("Range"), ",") {
		http.Error(w, "one range required", http.StatusRequestedRangeNotSatisfiable)
		return
	}
	serveBody(w, r, item, body)
}

func serveBody(w http.ResponseWriter, r *http.Request, item *artifact.Revision, body io.ReadSeeker) {
	prefix, err := sniff(body, item.Size)
	if err != nil {
		http.Error(w, "content unavailable", http.StatusInternalServerError)
		return
	}
	kind, disposition := "application/octet-stream", "attachment"
	if detected := http.DetectContentType(prefix); r.PathValue("mode") == "content" && passive(detected) {
		kind, disposition = detected, "inline"
	}
	w.Header().Set("Content-Type", kind)
	w.Header().Set("Content-Security-Policy", "sandbox; default-src 'none'; frame-ancestors 'none'")
	w.Header().Set("Content-Disposition", mime.FormatMediaType(disposition, map[string]string{"filename": displayName(item.Title)}))
	http.ServeContent(privateWriter{w}, r, "", time.Time{}, body)
}

// sniff returns the bytes that decide the content type. ServeContent takes
// the length from the body, so a damaged object would pass for a complete
// one if its size weren't checked against the published size here.
func sniff(body io.ReadSeeker, size int64) ([]byte, error) {
	stored, err := body.Seek(0, io.SeekEnd)
	if err != nil {
		return nil, err
	}
	if stored != size {
		return nil, fmt.Errorf("media: object has %d bytes, published with %d", stored, size)
	}
	if _, err := body.Seek(0, io.SeekStart); err != nil {
		return nil, err
	}
	return io.ReadAll(io.LimitReader(body, 512))
}

func passive(kind string) bool {
	switch kind {
	case "image/png", "image/jpeg", "image/gif", "image/webp",
		"audio/mpeg", "audio/ogg", "audio/wave", "video/mp4", "video/webm":
		return true
	}
	return false
}

// ServeContent drops Cache-Control on range errors.
type privateWriter struct{ http.ResponseWriter }

func (w privateWriter) WriteHeader(status int) {
	w.Header().Set("Cache-Control", "no-store")
	w.ResponseWriter.WriteHeader(status)
}
