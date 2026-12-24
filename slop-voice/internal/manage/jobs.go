package manage

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"log/slog"
	"runtime/debug"
	"slices"
	"sync"
	"time"

	"github.com/lowaa/go-server-kit/clock"

	"github.com/lowaa/slop-factory/slop-voice/internal/config"
	"github.com/lowaa/slop-factory/slop-voice/internal/models"
	"github.com/lowaa/slop-factory/slop-voice/internal/service"
)

var (
	// ErrNoJob means there never was such a job, or it is forgotten.
	ErrNoJob = errors.New("no such job")
	// ErrRequestReused means a request's ID came with another request.
	ErrRequestReused = errors.New("that request ID was used for something else")
	// ErrTooManyJobs means that one has to finish first.
	ErrTooManyJobs = errors.New("too many jobs are running")
	// ErrStopping means the service is.
	ErrStopping = errors.New("the service is stopping")

	errPanicked = errors.New("the job panicked")
)

const (
	maxRunning  = 8
	maxFinished = 50
)

// JobKind is what a job does.
type JobKind string

const (
	InstallJob JobKind = "install"
	VerifyJob  JobKind = "verify"
	UpdateJob  JobKind = "update"
	RemoveJob  JobKind = "remove"
	ReloadJob  JobKind = "reload"
)

// JobState is how far a job is.
type JobState string

const (
	Running JobState = "running"
	// Succeeded means that all of it was.
	Succeeded JobState = "succeeded"
	// Unsuccessful means that some or all of it failed: see its Outcomes or Err.
	Unsuccessful JobState = "failed"
	Cancelled    JobState = "cancelled"
)

// Download is how far a model's is, over all its files.
type Download struct {
	Model           string
	Received, Total int64
}

// Job is something that goes on after the call that started it. Each one
// handed out is a copy.
type Job struct {
	ID    string
	Kind  JobKind
	Names []string
	State JobState

	Started, Finished time.Time

	// Download is the latest one, if there has been any.
	Download *Download
	Outcomes []*Outcome
	// Reloaded is what a reload applied.
	Reloaded *Reloaded
	// Err is why the whole job failed.
	Err error
}

// Reloaded is what came of a reload that worked.
type Reloaded struct {
	Applied []*service.Applied
	// NeedsRestart is the settings that have changed and weren't applied.
	NeedsRestart []string
}

// Reloader has the running service take up its configuration.
type Reloader interface {
	Reload(ctx context.Context) ([]*service.Applied, error)
}

// JobsOptions configures NewJobs. All but Clock are required.
type JobsOptions struct {
	Models       *Models
	Reloader     Reloader
	NeedsRestart func() []string
	Logger       *slog.Logger
	Clock        clock.Clock
}

type job struct {
	Job
	request string
	cancel  context.CancelFunc
}

// Jobs runs what may take long, so that it doesn't depend on whoever asked
// staying connected. It remembers what has finished, for a while.
type Jobs struct {
	o     *JobsOptions
	clock clock.Clock
	ctx   context.Context
	stop  context.CancelFunc
	done  sync.WaitGroup

	mu       sync.Mutex
	closed   bool
	jobs     []*job // as they started
	finished []*job // as they finished
}

// NewJobs has none yet. Close it before the service it reloads.
func NewJobs(o *JobsOptions) *Jobs {
	ctx, stop := context.WithCancel(context.Background())
	return &Jobs{o: o, clock: clock.Or(o.Clock), ctx: ctx, stop: stop}
}

// Close cancels what is running and waits for it.
func (j *Jobs) Close() {
	j.mu.Lock()
	j.closed = true
	j.mu.Unlock()
	j.stop()
	j.done.Wait()
}

// Wait waits for what is running now, without stopping it.
func (j *Jobs) Wait() { j.done.Wait() }

// Start starts a job. names is for the kinds that are about models. The same
// request again, by its ID, is answered with the job it started: whoever lost
// the first answer can ask safely. A blank ID is always a new request.
func (j *Jobs) Start(kind JobKind, names []string, request string) (*Job, error) {
	do := j.work(kind)
	if do == nil {
		return nil, errors.New("manage: no such kind of job")
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.closed {
		return nil, ErrStopping
	}
	running := 0
	for _, old := range j.jobs {
		if request != "" && old.request == request {
			if old.Kind != kind || !slices.Equal(old.Names, names) {
				return nil, ErrRequestReused
			}
			return old.copy(), nil
		}
		if old.State == Running {
			running++
		}
	}
	if running >= maxRunning {
		return nil, ErrTooManyJobs
	}
	ctx, cancel := context.WithCancel(j.ctx)
	started := &job{request: request, cancel: cancel, Job: Job{
		ID: rand.Text(), Kind: kind, Names: slices.Clone(names), State: Running, Started: j.clock.Now(),
	}}
	j.jobs = append(j.jobs, started)
	j.done.Go(func() {
		defer cancel()
		err := j.contained(ctx, started, do)
		j.finish(started, err, ctx.Err() != nil)
	})
	return started.copy(), nil
}

// contained is do, with a panic as a failure like any other: a job that goes
// wrong mustn't end the conversations.
func (j *Jobs) contained(ctx context.Context, on *job, do func(context.Context, *job) error) (err error) {
	defer func() {
		if v := recover(); v != nil {
			// The value itself could quote a file.
			j.o.Logger.Error("a job panicked", "job", on.ID, "panic_type", fmt.Sprintf("%T", v), "stack", string(debug.Stack()))
			err = errPanicked
		}
	}()
	return do(ctx, on)
}

func (j *Jobs) finish(ended *job, err error, stopped bool) {
	j.mu.Lock()
	defer j.mu.Unlock()
	ended.Finished = j.clock.Now()
	j.log(ended, err)
	failed := err != nil
	for _, o := range ended.Outcomes {
		failed = failed || o.Result == Failed
	}
	switch {
	case !failed:
		ended.State = Succeeded // though it may have been cancelled, too late
	case stopped:
		ended.State = Cancelled
	default:
		ended.State, ended.Err = Unsuccessful, err
	}
	// Whoever waits for a long job should still find it, however many others
	// have come and gone since it began.
	if j.finished = append(j.finished, ended); len(j.finished) > maxFinished {
		forgotten := j.finished[0]
		j.finished = slices.Delete(j.finished, 0, 1)
		j.jobs = slices.DeleteFunc(j.jobs, func(one *job) bool { return one == forgotten })
	}
}

// log has the words that callers of the API aren't told.
func (j *Jobs) log(ended *job, err error) {
	at := j.o.Logger.With("job", ended.ID, "kind", ended.Kind)
	for _, o := range ended.Outcomes {
		if o.Err != nil {
			at.Warn("a model's job had trouble", "model", o.Model, "result", o.Result, "failure", FailureOf(o.Err), "err", o.Err)
		}
	}
	if err != nil {
		attrs := []any{"failure", FailureOf(err)}
		if FailureOf(err) != FailureConfiguration { // its words quote the file, and so perhaps a key
			attrs = append(attrs, "err", err)
		}
		at.Warn("a job failed", attrs...)
	}
}

// work is how to do kind.
func (j *Jobs) work(kind JobKind) func(context.Context, *job) error {
	models := map[JobKind]func(context.Context, *Request) (*Report, error){
		InstallJob: j.o.Models.Install, VerifyJob: j.o.Models.Verify, UpdateJob: j.o.Models.Update, RemoveJob: j.o.Models.Remove,
	}
	if do := models[kind]; do != nil {
		return func(ctx context.Context, on *job) error { return j.models(ctx, on, do) }
	}
	if kind == ReloadJob {
		return j.reload
	}
	return nil
}

func (j *Jobs) models(ctx context.Context, on *job, do func(context.Context, *Request) (*Report, error)) error {
	update := func(change func()) {
		j.mu.Lock()
		defer j.mu.Unlock()
		change()
	}
	report, err := do(ctx, &Request{
		Names: on.Names,
		Progress: func(m *config.Model) models.Progress {
			at := &Download{Model: m.Name, Total: m.Size()}
			var file *config.File
			var before, last int64
			return func(f *config.File, received int64) {
				if f != file {
					before, last, file = before+last, 0, f
				}
				last = received
				update(func() { at.Received = before + last; on.Download = at })
			}
		},
		Done: func(o *Outcome) { update(func() { on.Outcomes = append(on.Outcomes, o) }) },
	})
	if err != nil {
		return err
	}
	if len(report.Outcomes) < len(report.Names) {
		return ctx.Err()
	}
	return nil
}

func (j *Jobs) reload(ctx context.Context, on *job) error {
	applied, err := j.o.Reloader.Reload(ctx)
	if err != nil {
		return err
	}
	done := &Reloaded{Applied: applied, NeedsRestart: j.o.NeedsRestart()}
	j.mu.Lock()
	defer j.mu.Unlock()
	on.Reloaded = done
	return nil
}

func (j *job) copy() *Job {
	c := j.Job
	c.Names, c.Outcomes = slices.Clone(j.Names), slices.Clone(j.Outcomes)
	if j.Download != nil {
		at := *j.Download
		c.Download = &at
	}
	return &c
}

func (j *Jobs) find(id string) (*job, error) {
	for _, one := range j.jobs {
		if one.ID == id {
			return one, nil
		}
	}
	return nil, ErrNoJob
}

// Get is the job as it is now.
func (j *Jobs) Get(id string) (*Job, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	found, err := j.find(id)
	if err != nil {
		return nil, err
	}
	return found.copy(), nil
}

// List is every job it remembers, the newest first.
func (j *Jobs) List() []*Job {
	j.mu.Lock()
	defer j.mu.Unlock()
	all := make([]*Job, 0, len(j.jobs))
	for _, one := range slices.Backward(j.jobs) {
		all = append(all, one.copy())
	}
	return all
}

// Cancel asks a job to stop, which it may do a little later. What it has done
// already stays done. One that has finished isn't changed.
func (j *Jobs) Cancel(id string) (*Job, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	found, err := j.find(id)
	if err != nil {
		return nil, err
	}
	found.cancel()
	return found.copy(), nil
}
