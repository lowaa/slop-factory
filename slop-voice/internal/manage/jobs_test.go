package manage_test

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"testing"
	"testing/synctest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-voice/internal/config"
	"github.com/lowaa/slop-factory/slop-voice/internal/manage"
	"github.com/lowaa/slop-factory/slop-voice/internal/models"
	"github.com/lowaa/slop-factory/slop-voice/internal/modeltest"
	"github.com/lowaa/slop-factory/slop-voice/internal/service"
)

// reloader is a service whose reload does what the test says.
type reloader func(context.Context) ([]*service.Applied, error)

func (r reloader) Reload(ctx context.Context) ([]*service.Applied, error) { return r(ctx) }

type desk struct {
	*manage.Jobs
	server *modeltest.Server
	store  *models.Store
	cat    *config.Catalogue
	yaml   string
	reload reloader
}

func newDesk(t *testing.T) *desk {
	t.Helper()
	d := &desk{server: modeltest.NewServer(t), store: models.New(&models.Options{Dir: filepath.Join(t.TempDir(), "models")})}
	d.cat = modeltest.Catalogue(
		d.server.Model("ears", config.Transcription, "ears"), d.server.Model("mouth", config.Synthesis, "mouth"),
	)
	d.cat.Presets["basic"] = &config.Preset{Models: []string{"ears", "mouth"}}
	engine := &modeltest.Engine{}
	d.Jobs = manage.NewJobs(&manage.JobsOptions{
		Models: manage.NewModels(&manage.Options{Store: d.store, Settings: func() (*config.Config, error) {
			return config.Parse([]byte(d.yaml), &config.Source{Adapters: engine.Registry().Infos(), Catalogue: d.cat})
		}}),
		Reloader:     reloader(func(ctx context.Context) ([]*service.Applied, error) { return d.reload(ctx) }),
		NeedsRestart: func() []string { return []string{"listen"} },
		Logger:       slog.New(slog.DiscardHandler),
	})
	t.Cleanup(d.Close)
	return d
}

// ended is the job once it has finished.
func (d *desk) ended(t *testing.T, id string) *manage.Job {
	t.Helper()
	d.Wait()
	got, err := d.Get(id)
	require.NoError(t, err)
	return got
}

func (d *desk) start(t *testing.T, kind manage.JobKind, names ...string) *manage.Job {
	t.Helper()
	started, err := d.Start(kind, names, "")
	require.NoError(t, err)
	assert.Equal(t, manage.Running, started.State)
	return d.ended(t, started.ID)
}

func results(j *manage.Job) map[string]manage.Result {
	all := map[string]manage.Result{}
	for _, o := range j.Outcomes {
		all[o.Model] = o.Result
	}
	return all
}

func TestJobsLookAfterModels(t *testing.T) {
	t.Parallel()
	d := newDesk(t)
	got := d.start(t, manage.InstallJob, "basic")
	assert.Equal(t, manage.Succeeded, got.State)
	assert.Equal(t, map[string]manage.Result{"ears": manage.Installed, "mouth": manage.Installed}, results(got))
	assert.Equal(t, &manage.Download{Model: "mouth", Received: d.cat.Models["mouth"].Size(), Total: d.cat.Models["mouth"].Size()}, got.Download)
	assert.False(t, got.Finished.Before(got.Started))

	assert.Equal(t, map[string]manage.Result{"ears": manage.Intact, "mouth": manage.Intact}, results(d.start(t, manage.VerifyJob)))
	assert.Equal(t, map[string]manage.Result{"ears": manage.UpToDate}, results(d.start(t, manage.UpdateJob, "ears")))

	d.yaml = "selected: {transcription: hear}\ntranscription: {hear: {adapter: test-engine, model: ears}}"
	got = d.start(t, manage.RemoveJob, "ears", "mouth", "nope")
	assert.Equal(t, manage.Unsuccessful, got.State)
	assert.Equal(t, map[string]manage.Result{"ears": manage.Failed, "mouth": manage.Removed, "nope": manage.Failed}, results(got))
	var selected *manage.SelectedError
	require.ErrorAs(t, got.Outcomes[0].Err, &selected)
	assert.Equal(t, "transcription.hear", manage.Join(selected.By))
	require.ErrorIs(t, got.Outcomes[2].Err, manage.ErrUnknownModel)
	left, err := d.store.Installed()
	require.NoError(t, err)
	assert.Equal(t, []string{"ears"}, left)

	d.yaml = "nope: 1"
	got = d.start(t, manage.RemoveJob, "ears")
	assert.Equal(t, manage.Unsuccessful, got.State)
	var invalid *config.InvalidError
	require.ErrorAs(t, got.Err, &invalid)
	assert.Len(t, d.List(), 5)
	assert.Equal(t, got.ID, d.List()[0].ID, "the newest first")
}

func TestCancellingADownload(t *testing.T) {
	t.Parallel()
	d := newDesk(t)
	begun := make(chan struct{})
	stuck := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		close(begun)
		<-r.Context().Done()
	}))
	defer stuck.Close()
	d.cat.Models["ears"].Files[0].URL = stuck.URL
	started, err := d.Start(manage.InstallJob, []string{"basic"}, "")
	require.NoError(t, err)
	<-begun
	_, err = d.Cancel(started.ID)
	require.NoError(t, err)
	got := d.ended(t, started.ID)
	assert.Equal(t, manage.Cancelled, got.State)
	assert.NotContains(t, results(got), "mouth", "it doesn't go on to the next")
	left, err := d.store.Installed()
	require.NoError(t, err)
	assert.Empty(t, left)

	got, err = d.Cancel(started.ID)
	require.NoError(t, err, "again does nothing")
	assert.Equal(t, manage.Cancelled, got.State)
	_, err = d.Cancel("nope")
	require.ErrorIs(t, err, manage.ErrNoJob)
	_, err = d.Get("nope")
	require.ErrorIs(t, err, manage.ErrNoJob)
}

func TestAReloadJob(t *testing.T) {
	t.Parallel()
	d := newDesk(t)
	applied := []*service.Applied{{Kind: config.Synthesis, Change: service.Loaded}}
	d.reload = func(context.Context) ([]*service.Applied, error) { return applied, nil }
	got := d.start(t, manage.ReloadJob)
	assert.Equal(t, manage.Succeeded, got.State)
	assert.Equal(t, &manage.Reloaded{Applied: applied, NeedsRestart: []string{"listen"}}, got.Reloaded)

	d.reload = func(context.Context) ([]*service.Applied, error) { return nil, service.ErrBusy }
	got = d.start(t, manage.ReloadJob)
	assert.Equal(t, manage.Unsuccessful, got.State)
	require.ErrorIs(t, got.Err, service.ErrBusy)
	assert.Nil(t, got.Reloaded)

	d.reload = func(context.Context) ([]*service.Applied, error) { panic("oops") }
	got = d.start(t, manage.ReloadJob)
	assert.Equal(t, manage.Unsuccessful, got.State)
	assert.Equal(t, manage.FailureInternal, manage.FailureOf(got.Err))
}

func TestARequestAskedAgainStartsNothing(t *testing.T) {
	t.Parallel()
	d := newDesk(t)
	reloads := 0
	d.reload = func(context.Context) ([]*service.Applied, error) { reloads++; return nil, nil }
	first, err := d.Start(manage.ReloadJob, nil, "r1")
	require.NoError(t, err)
	d.Wait()
	again, err := d.Start(manage.ReloadJob, nil, "r1")
	require.NoError(t, err)
	assert.Equal(t, first.ID, again.ID)
	assert.Equal(t, manage.Succeeded, again.State)
	d.Wait()
	assert.Equal(t, 1, reloads)
	_, err = d.Start(manage.VerifyJob, nil, "r1")
	require.ErrorIs(t, err, manage.ErrRequestReused)
	_, err = d.Start("nope", nil, "")
	require.Error(t, err)
}

func TestJobsAreBounded(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		d := &desk{}
		d.Jobs = manage.NewJobs(&manage.JobsOptions{
			Models: manage.NewModels(&manage.Options{}), NeedsRestart: func() []string { return nil }, Logger: slog.New(slog.DiscardHandler),
			Reloader: reloader(func(ctx context.Context) ([]*service.Applied, error) { return d.reload(ctx) }),
		})
		d.reload = func(ctx context.Context) ([]*service.Applied, error) { <-ctx.Done(); return nil, context.Cause(ctx) }
		long, err := d.Start(manage.ReloadJob, nil, "long")
		require.NoError(t, err)
		synctest.Wait()
		d.reload = func(context.Context) ([]*service.Applied, error) { return nil, errors.New("no") }
		for i := range 60 {
			_, err := d.Start(manage.ReloadJob, nil, "short"+strconv.Itoa(i))
			require.NoError(t, err)
			synctest.Wait()
		}
		all := d.List()
		assert.Len(t, all, 51, "the last 50, and the one that is still running")
		assert.Equal(t, long.ID, all[50].ID)

		d.reload = func(ctx context.Context) ([]*service.Applied, error) { <-ctx.Done(); return nil, context.Cause(ctx) }
		for range 7 {
			_, err := d.Start(manage.ReloadJob, nil, "")
			require.NoError(t, err)
		}
		_, err = d.Start(manage.ReloadJob, nil, "")
		require.ErrorIs(t, err, manage.ErrTooManyJobs)

		d.Close()
		got, err := d.Get(long.ID)
		require.NoError(t, err)
		assert.Equal(t, manage.Cancelled, got.State)
		_, err = d.Start(manage.ReloadJob, nil, "")
		require.ErrorIs(t, err, manage.ErrStopping)
	})
}
