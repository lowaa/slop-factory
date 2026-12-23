package models

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"time"

	"github.com/lowaa/slop-factory/slop-voice/internal/config"
)

// Progress hears how much of a file has arrived.
type Progress func(f *config.File, received int64)

var (
	errStalled  = errors.New("the download stalled")
	errRedirect = errors.New("redirected to an address a model may not come from")
)

const maxRedirects = 5

// downloader is unlike netguard's client: it follows redirects, as model
// hosts send every download to a storage server, and uses the environment's
// proxy. It never carries voice data, and the checksum decides what is kept.
func downloader() *http.Client {
	return &http.Client{
		Transport: &http.Transport{
			Proxy:                 http.ProxyFromEnvironment,
			DialContext:           (&net.Dialer{Timeout: 30 * time.Second}).DialContext,
			TLSHandshakeTimeout:   30 * time.Second,
			ResponseHeaderTimeout: time.Minute,
			ForceAttemptHTTP2:     true,
			// The size is the file's own only if it isn't compressed on the way.
			DisableCompression: true,
		},
		CheckRedirect: func(r *http.Request, via []*http.Request) error {
			// Plain http is for this machine alone, and nowhere else may send us to it.
			downgraded := via[0].URL.Scheme == "https" && r.URL.Scheme != "https"
			if len(via) > maxRedirects || downgraded || config.CheckDownload(r.URL.String()) != nil {
				return errRedirect
			}
			return nil
		},
	}
}

// download gets f into a new file at path, and fails unless it is exactly
// the file expected. The errors name no address: a redirect's may be signed.
func (s *Store) download(ctx context.Context, f *config.File, path string, progress Progress) error {
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	// Whole models take many minutes, so only silence is limited.
	stalled := time.AfterFunc(s.stall, func() { cancel(errStalled) })
	defer stalled.Stop()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, f.URL, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "slop-voice")
	res, err := s.http.Do(req)
	if err != nil {
		return failure(ctx, err)
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("the server answered %d", res.StatusCode)
	}
	if res.ContentLength >= 0 && res.ContentLength != f.Size {
		return fmt.Errorf("the server's file is %d bytes, not %d", res.ContentLength, f.Size)
	}
	return save(path, func(out *os.File) error {
		h := sha256.New()
		in := &counted{r: io.LimitReader(res.Body, f.Size+1), got: func(n int64) {
			stalled.Reset(s.stall)
			if progress != nil {
				progress(f, n)
			}
		}}
		if _, err := io.Copy(io.MultiWriter(out, h), in); err != nil {
			return failure(ctx, err)
		}
		if in.n != f.Size {
			return fmt.Errorf("the server's file isn't %d bytes", f.Size)
		}
		if hex.EncodeToString(h.Sum(nil)) != f.SHA256 {
			return errors.New("doesn't match its checksum, so it wasn't installed")
		}
		return nil
	})
}

func failure(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return context.Cause(ctx)
	}
	var at *url.Error
	if errors.As(err, &at) {
		return at.Err
	}
	return err
}

type counted struct {
	r   io.Reader
	n   int64
	got func(int64)
}

func (c *counted) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	if n > 0 {
		c.n += int64(n)
		c.got(c.n)
	}
	return n, err
}
