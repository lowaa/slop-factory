// Package openaispeech is the adapter for servers with OpenAI's speech
// API, whether on this machine or elsewhere: /audio/transcriptions,
// /audio/speech and /models under the profile's endpoint.
package openaispeech

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"strings"

	"github.com/lowaa/slop-factory/slop-voice/internal/config"
	"github.com/lowaa/slop-factory/slop-voice/internal/content"
	"github.com/lowaa/slop-factory/slop-voice/internal/netguard"
	"github.com/lowaa/slop-factory/slop-voice/internal/provider"
)

// Name is what a profile's adapter setting calls it.
const Name = "openai-compatible"

const (
	maxJSON       = 4 << 20
	maxCredential = 16 << 10
)

// Adapter registers it.
func Adapter() *provider.Adapter {
	return &provider.Adapter{
		Info: config.AdapterInfo{Kinds: []config.Kind{config.Transcription, config.Synthesis}},
		New: func(_ context.Context, p *config.Profile) (provider.Provider, error) {
			c, err := newClient(p)
			if err != nil {
				return nil, err
			}
			if p.Kind == config.Synthesis {
				return &synthesiser{client: c}, nil
			}
			return &transcriber{client: c}, nil
		},
	}
}

// client is what both directions share.
type client struct {
	profile    *config.Profile
	credential content.Text
	http       *http.Client
}

func newClient(p *config.Profile) (*client, error) {
	c := &client{profile: p, http: netguard.Client(p.Destination().OffHost)}
	if p.CredentialFile != "" {
		key, err := readCredential(p.CredentialFile)
		if err != nil {
			return nil, provider.NewError(p, provider.ReasonCredentialUnavailable)
		}
		c.credential = key
	}
	return c, nil
}

// readCredential refuses a file that other accounts can read: whoever can
// may already have the key.
func readCredential(path string) (content.Text, error) {
	f, err := os.Open(path) // #nosec G304 -- the user names their own key file
	if err != nil {
		return content.Text{}, err
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		return content.Text{}, err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0o077 != 0 {
		return content.Text{}, errors.New("openaispeech: the credential file isn't private to its owner")
	}
	raw, err := io.ReadAll(io.LimitReader(f, maxCredential))
	if err != nil {
		return content.Text{}, err
	}
	key := strings.TrimSpace(string(raw))
	if key == "" || strings.ContainsFunc(key, func(r rune) bool { return r <= ' ' || r > '~' }) {
		return content.Text{}, errors.New("openaispeech: the credential file doesn't hold one key")
	}
	return content.NewText(key), nil
}

// Close implements provider.Provider.
func (c *client) Close() error {
	c.http.CloseIdleConnections()
	return nil
}

// Ready asks which models the server has, which also tests the credential.
func (c *client) Ready(ctx context.Context) error {
	res, err := c.do(ctx, &call{method: http.MethodGet, path: []string{"models"}})
	if err != nil {
		return err
	}
	defer func() { _ = res.Body.Close() }()
	var models struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := c.decode(ctx, res, &models); err != nil {
		return err
	}
	for _, m := range models.Data {
		if m.ID == c.profile.Model {
			return nil
		}
	}
	return provider.NewError(c.profile, provider.ReasonModelNotFound)
}

type call struct {
	method      string
	path        []string
	contentType string
	body        io.Reader
	length      int64
}

// do sends r and answers with a 200's response, whose body is the
// caller's to close. Any other answer's body is dropped unread: it may
// quote what was sent.
func (c *client) do(ctx context.Context, r *call) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, r.method, c.profile.Endpoint.URL(r.path...), r.body)
	if err != nil {
		return nil, provider.NewError(c.profile, provider.ReasonInternal)
	}
	if r.contentType != "" {
		req.Header.Set("Content-Type", r.contentType)
		req.ContentLength = r.length
	}
	if !c.credential.Empty() {
		req.Header.Set("Authorization", "Bearer "+c.credential.Reveal())
	}
	res, err := c.http.Do(req)
	if err != nil {
		return nil, c.failure(ctx, err)
	}
	if res.StatusCode == http.StatusOK {
		return res, nil
	}
	_ = res.Body.Close()
	refused := provider.NewError(c.profile, provider.ReasonRejected)
	refused.Status = res.StatusCode
	if res.StatusCode == http.StatusUnauthorized || res.StatusCode == http.StatusForbidden {
		refused.Reason = provider.ReasonUnauthorised
	}
	return nil, refused
}

func (c *client) decode(ctx context.Context, res *http.Response, into any) error {
	raw, err := io.ReadAll(io.LimitReader(res.Body, maxJSON+1))
	if err != nil {
		return c.failure(ctx, err)
	}
	if len(raw) > maxJSON || json.Unmarshal(raw, into) != nil {
		return provider.NewError(c.profile, provider.ReasonBadResponse)
	}
	return nil
}

// failure is a transport error as a reason. Its text is dropped.
func (c *client) failure(ctx context.Context, err error) error {
	var timeout net.Error
	switch {
	case errors.Is(context.Cause(ctx), context.Canceled):
		return context.Canceled
	case errors.Is(err, content.ErrDiscarded):
		return content.ErrDiscarded
	case errors.Is(err, netguard.ErrDestination):
		return provider.NewError(c.profile, provider.ReasonDestinationRefused)
	case ctx.Err() != nil, errors.As(err, &timeout) && timeout.Timeout():
		return provider.NewError(c.profile, provider.ReasonTimeout)
	}
	return provider.NewError(c.profile, provider.ReasonUnreachable)
}
