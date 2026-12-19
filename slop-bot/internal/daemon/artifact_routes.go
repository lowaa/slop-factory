package daemon

import (
	"fmt"
	"net/url"
	"strconv"
	"time"

	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/artifact"
	"github.com/lowaa/slop-factory/slop-bot/internal/control"
	"github.com/lowaa/slop-factory/slop-bot/internal/sqlitex"
)

type artifactRoutes struct{ store *artifact.Store }

func (a *artifactRoutes) register(s *control.Server) {
	control.Handle(s, api.ArtifactAddRoute, a.add)
	control.Handle(s, api.ArtifactListRoute, a.list)
	control.Handle(s, api.ArtifactShowRoute, a.show)
	control.HandleDownload(s, api.ArtifactGetRoute, a.get)
}

func (a *artifactRoutes) add(r *control.Request, in *api.Upload) (*api.Artifact, error) {
	q, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil || r.Header.Get("Content-Type") != "application/octet-stream" {
		return nil, control.ErrBadRequest
	}
	for key, values := range q {
		if len(values) != 1 || (key != "repo" && key != "size" && key != "title") {
			return nil, control.ErrBadRequest
		}
	}
	size, err := strconv.ParseInt(q.Get("size"), 10, 64)
	if err != nil {
		return nil, fmt.Errorf("%w: expected size in bytes", control.ErrBadRequest)
	}
	rev, err := a.store.Add(r.Context(), r.By, &artifact.Upload{Title: q.Get("title"), Repo: q.Get("repo"), Size: size, Body: in.Body})
	if err != nil {
		return nil, err
	}
	out := apiArtifact(rev)
	return &out, nil
}

func (a *artifactRoutes) list(r *control.Request, _ *api.None) (*[]api.Artifact, error) {
	ticket := r.URL.Query().Get("ticket")
	if ticket == "" {
		return nil, fmt.Errorf("%w: ticket required", control.ErrBadRequest)
	}
	rows, err := a.store.List(r.Context(), r.By, ticket)
	if err != nil {
		return nil, err
	}
	out := sqlitex.MapRows(rows, apiArtifact)
	return &out, nil
}

func (a *artifactRoutes) show(r *control.Request, _ *api.None) (*api.Artifact, error) {
	rev, err := a.store.Show(r.Context(), r.By, r.PathValue("id"))
	if err != nil {
		return nil, err
	}
	out := apiArtifact(rev)
	return &out, nil
}

func (a *artifactRoutes) get(r *control.Request) (*api.Download, error) {
	rev, body, err := a.store.Get(r.Context(), r.By, r.PathValue("id"))
	if err != nil {
		return nil, err
	}
	return &api.Download{Body: body, Size: rev.Size, SHA256: rev.SHA256}, nil
}

func apiArtifact(r *artifact.Revision) api.Artifact {
	return api.Artifact{ID: r.ID, Series: r.Series, Revision: r.Revision, Ticket: r.Ticket, Repo: r.Repo, Agent: r.Agent, Title: r.Title,
		Size: r.Size, SHA256: r.SHA256, CreatedAt: time.UnixMilli(r.CreatedMS).UTC()}
}
