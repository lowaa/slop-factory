package api

import (
	"io"
	"net/http"
	"time"

	pb "github.com/lowaa/slop-factory/slop-bot/internal/api/gen/slopbot/v1"
	pbconnect "github.com/lowaa/slop-factory/slop-bot/internal/api/gen/slopbot/v1/slopbotv1connect"
	"github.com/lowaa/slop-factory/slop-bot/internal/api/rpc"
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
	ArtifactAddRoute = Route[Upload, Artifact]{Method: http.MethodPost, Pattern: "/v1/artifacts", Timeout: TransferTimeout, Query: []string{"title", "repo", "size"},
		RPC: rpc.Of[pb.UploadArtifactRequest, pb.UploadArtifactResponse](pbconnect.ArtifactServiceUploadArtifactProcedure)}
	ArtifactListRoute = Route[None, []Artifact]{Method: http.MethodGet, Pattern: "/v1/artifacts", Query: []string{"ticket"},
		RPC: rpc.Of[pb.ListArtifactsRequest, pb.ListArtifactsResponse](pbconnect.ArtifactServiceListArtifactsProcedure)}
	ArtifactShowRoute = Route[None, Artifact]{Method: http.MethodGet, Pattern: "/v1/artifacts/{id}",
		RPC: rpc.Of[pb.GetArtifactRequest, pb.GetArtifactResponse](pbconnect.ArtifactServiceGetArtifactProcedure)}
	ArtifactGetRoute = Route[None, Download]{Method: http.MethodGet, Pattern: "/v1/artifacts/{id}/content", Timeout: TransferTimeout,
		RPC: rpc.Of[pb.DownloadArtifactRequest, pb.DownloadArtifactResponse](pbconnect.ArtifactServiceDownloadArtifactProcedure)}
)
