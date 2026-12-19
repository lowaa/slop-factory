package api

import (
	"io"
	"net/http"
	"time"
)

type Artifact struct {
	ID        string    `json:"id"`
	Series    string    `json:"series"`
	Revision  int64     `json:"revision"`
	Ticket    string    `json:"ticket"`
	Agent     string    `json:"agent"`
	Repo      string    `json:"repo"`
	Title     string    `json:"title"`
	Size      int64     `json:"size"`
	SHA256    string    `json:"sha256"`
	CreatedAt time.Time `json:"created_at"`
}

// Upload and Download carry raw bodies on the control socket. The CLI
// keeps both filesystem paths local.
type Upload struct{ Body io.Reader }
type Download struct {
	Body   io.ReadCloser
	Size   int64
	SHA256 string
}

const TransferTimeout = 5 * time.Minute

var (
	ArtifactAddRoute  = Route[Upload, Artifact]{Method: http.MethodPost, Pattern: "/v1/artifacts", Who: AgentOnly, Timeout: TransferTimeout}
	ArtifactListRoute = Route[None, []Artifact]{Method: http.MethodGet, Pattern: "/v1/artifacts"}
	ArtifactShowRoute = Route[None, Artifact]{Method: http.MethodGet, Pattern: "/v1/artifacts/{id}"}
	ArtifactGetRoute  = Route[None, Download]{Method: http.MethodGet, Pattern: "/v1/artifacts/{id}/content", Who: UserOnly, Timeout: TransferTimeout}
)
