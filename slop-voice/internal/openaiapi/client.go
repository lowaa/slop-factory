// Package openaiapi calls servers with an OpenAI-style API, whether on this
// machine or elsewhere. What it answers with never quotes one.
package openaiapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"

	"github.com/lowaa/slop-factory/slop-voice/internal/config"
	"github.com/lowaa/slop-factory/slop-voice/internal/content"
	"github.com/lowaa/slop-factory/slop-voice/internal/netguard"
	"github.com/lowaa/slop-factory/slop-voice/internal/provider"
	"github.com/lowaa/slop-factory/slop-voice/internal/secretfile"
)

const maxJSON = 4 << 20

// Client calls one profile's endpoint.
type Client struct {
	Profile    *config.Profile
	credential content.Text
	http       *http.Client
}

// New is a client for p, with its credential read.
func New(p *config.Profile) (*Client, error) {
	c := &Client{Profile: p, http: netguard.Client(p.Destination().OffHost)}
	if p.CredentialFile != "" {
		key, err := secretfile.Read(p.CredentialFile)
		if err != nil {
			return nil, provider.NewError(p, provider.ReasonCredentialUnavailable)
		}
		c.credential = key
	}
	return c, nil
}

// Close implements provider.Provider.
func (c *Client) Close() error {
	c.http.CloseIdleConnections()
	return nil
}

// Ready asks which models the server has, which also tests the credential.
func (c *Client) Ready(ctx context.Context) error {
	res, err := c.Do(ctx, &Call{Method: http.MethodGet, Path: []string{"models"}})
	if err != nil {
		return err
	}
	defer func() { _ = res.Body.Close() }()
	var models struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := c.Decode(ctx, res, &models); err != nil {
		return err
	}
	for _, m := range models.Data {
		if m.ID == c.Profile.Model {
			return nil
		}
	}
	return provider.NewError(c.Profile, provider.ReasonModelNotFound)
}

// Call is one request.
type Call struct {
	Method string
	// Path is under the endpoint.
	Path        []string
	ContentType string
	Body        io.Reader
	Length      int64
}

// Do sends r and answers with a 200's response, whose body is the
// caller's to close. Any other answer's body is dropped unread: it may
// quote what was sent.
func (c *Client) Do(ctx context.Context, r *Call) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, r.Method, c.Profile.Endpoint.URL(r.Path...), r.Body)
	if err != nil {
		return nil, provider.NewError(c.Profile, provider.ReasonInternal)
	}
	if r.ContentType != "" {
		req.Header.Set("Content-Type", r.ContentType)
		req.ContentLength = r.Length
	}
	if !c.credential.Empty() {
		req.Header.Set("Authorization", "Bearer "+c.credential.Reveal())
	}
	res, err := c.http.Do(req)
	if err != nil {
		return nil, c.Failure(ctx, err)
	}
	if res.StatusCode == http.StatusOK {
		return res, nil
	}
	_ = res.Body.Close()
	refused := provider.NewError(c.Profile, provider.ReasonRejected)
	refused.Status = res.StatusCode
	if res.StatusCode == http.StatusUnauthorized || res.StatusCode == http.StatusForbidden {
		refused.Reason = provider.ReasonUnauthorised
	}
	return nil, refused
}

// Decode reads an answer of a bounded size.
func (c *Client) Decode(ctx context.Context, res *http.Response, into any) error {
	raw, err := io.ReadAll(io.LimitReader(res.Body, maxJSON+1))
	if err != nil {
		return c.Failure(ctx, err)
	}
	if len(raw) > maxJSON || json.Unmarshal(raw, into) != nil {
		return provider.NewError(c.Profile, provider.ReasonBadResponse)
	}
	return nil
}

// Failure is a transport error as a reason. Its text is dropped.
func (c *Client) Failure(ctx context.Context, err error) error {
	var timeout net.Error
	switch {
	case errors.Is(context.Cause(ctx), context.Canceled):
		return context.Canceled
	case errors.Is(err, content.ErrDiscarded):
		return content.ErrDiscarded
	case errors.Is(err, netguard.ErrDestination):
		return provider.NewError(c.Profile, provider.ReasonDestinationRefused)
	case ctx.Err() != nil, errors.As(err, &timeout) && timeout.Timeout():
		return provider.NewError(c.Profile, provider.ReasonTimeout)
	}
	return provider.NewError(c.Profile, provider.ReasonUnreachable)
}
