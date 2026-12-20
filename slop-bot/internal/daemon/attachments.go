package daemon

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/control"
)

const maxAttachmentBytes = 8 << 20

var allowedImageTypes = map[string]string{
	"image/png":  ".png",
	"image/jpeg": ".jpg",
	"image/gif":  ".gif",
	"image/webp": ".webp",
}

var attachmentID = regexp.MustCompile(`^[a-f0-9]{16,64}\.(png|jpg|gif|webp)$`)

type attachmentRoutes struct {
	dir    string
	logger *slog.Logger
}

func (a *attachmentRoutes) register(s *control.Server) {
	control.Handle(s, api.UploadAttachmentRoute, a.upload)
}

func (a *attachmentRoutes) upload(_ *control.Request, in *api.NewImage) (*api.Image, error) {
	ctype := strings.ToLower(strings.TrimSpace(strings.Split(in.ContentType, ";")[0]))
	ext, ok := allowedImageTypes[ctype]
	if !ok {
		return nil, fmt.Errorf("attachments: only png, jpeg, gif and webp images are accepted (got %q)", in.ContentType)
	}
	raw, err := base64.StdEncoding.DecodeString(in.Data)
	if err != nil {
		return nil, errors.New("attachments: data is not valid base64")
	}
	if len(raw) == 0 {
		return nil, errors.New("attachments: empty image")
	}
	if len(raw) > maxAttachmentBytes {
		return nil, fmt.Errorf("attachments: image is larger than %d MiB", maxAttachmentBytes>>20)
	}
	sum := sha256.Sum256(raw)
	id := hex.EncodeToString(sum[:16]) + ext
	if err := os.MkdirAll(a.dir, 0o700); err != nil {
		return nil, fmt.Errorf("attachments: creating store: %w", err)
	}
	path := filepath.Join(a.dir, id)
	if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
		if err := os.WriteFile(path, raw, 0o600); err != nil {
			return nil, fmt.Errorf("attachments: storing image: %w", err)
		}
	}
	return &api.Image{ID: id, URL: "/v1/attachments/" + id, Name: in.Filename, ContentType: ctype, Size: len(raw)}, nil
}

// serveAttachment serves stored images on GET /v1/attachments/<id>.
func serveAttachment(dir string) http.Handler {
	return http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			http.NotFound(rw, r)
			return
		}
		id := strings.TrimPrefix(r.URL.Path, "/v1/attachments/")
		if !attachmentID.MatchString(id) {
			http.NotFound(rw, r)
			return
		}
		http.ServeFile(rw, r, filepath.Join(dir, id)) // #nosec G703 -- id is validated by attachmentID above
	})
}
