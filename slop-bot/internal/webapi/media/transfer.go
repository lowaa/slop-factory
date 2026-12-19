package media

import (
	"bufio"
	"errors"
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
		return r.Method != http.MethodPost && same
	}
	return slices.Equal(origin, []string{"http://" + r.Host}) && (len(site) == 0 || same)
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

func serveBody(w http.ResponseWriter, r *http.Request, item *artifact.Revision, body io.Reader) {
	reader := bufio.NewReader(body)
	prefix, err := reader.Peek(512)
	if err != nil && !errors.Is(err, io.EOF) {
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
	content := io.NewSectionReader(&forwardReader{reader: reader}, 0, item.Size)
	http.ServeContent(privateWriter{w}, r, "", time.Time{}, content)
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

// The kit exposes sequential, context-aware reads. A single HTTP range
// needs only a forward skip after ServeContent's size probes.
type forwardReader struct {
	reader io.Reader
	pos    int64
}

func (f *forwardReader) ReadAt(p []byte, offset int64) (int, error) {
	if offset < f.pos {
		return 0, errors.New("backward read")
	}
	if _, err := io.CopyN(io.Discard, f.reader, offset-f.pos); err != nil {
		return 0, err
	}
	n, err := io.ReadFull(f.reader, p)
	f.pos = offset + int64(n)
	return n, err
}
