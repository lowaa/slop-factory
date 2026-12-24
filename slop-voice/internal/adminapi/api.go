// Package adminapi is the API that Console administers a running Slop Voice
// by. docs/administration.md is its contract.
package adminapi

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"regexp"

	"connectrpc.com/connect/v2"
	"github.com/lowaa/go-server-kit/web/rpc"
	"google.golang.org/protobuf/reflect/protoreflect"

	pb "github.com/lowaa/slop-factory/slop-voice/api/gen/slopvoice/admin/v1"
	"github.com/lowaa/slop-factory/slop-voice/internal/config"
	"github.com/lowaa/slop-factory/slop-voice/internal/content"
	"github.com/lowaa/slop-factory/slop-voice/internal/devices"
	"github.com/lowaa/slop-factory/slop-voice/internal/manage"
	"github.com/lowaa/slop-factory/slop-voice/internal/originguard"
	"github.com/lowaa/slop-factory/slop-voice/internal/service"
)

const (
	// Path is what the API's routes are under.
	Path = "/" + pb.AdminServiceName + "/"
	// SecretHeader carries the admin key.
	SecretHeader = "X-Slop-Voice-Admin-Secret" // #nosec G101 -- the header's name

	maxMessage = 64 << 10
	maxNames   = 100
)

var (
	errOff           = errors.New("administration is off: slop-voice has no admin_secret_file")
	errInsecure      = errors.New("administration needs HTTPS, or a page on slop-voice's own machine")
	errConfiguration = errors.New("the configuration file is invalid")
)

var wireErrors = rpc.NewErrors(
	rpc.ErrorCode{Err: errOff, Code: "admin_off", Connect: connect.CodeUnimplemented},
	rpc.ErrorCode{Err: errInsecure, Code: "insecure", Connect: connect.CodePermissionDenied},
	rpc.ErrorCode{Err: errConfiguration, Code: "configuration_invalid", Connect: connect.CodeFailedPrecondition},
	rpc.ErrorCode{Err: manage.ErrNoJob, Code: "no_such_job", Connect: connect.CodeNotFound},
	rpc.ErrorCode{Err: manage.ErrTooManyJobs, Code: "too_many_jobs", Connect: connect.CodeResourceExhausted},
	rpc.ErrorCode{Err: manage.ErrRequestReused, Code: "request_reused", Connect: connect.CodeInvalidArgument},
	rpc.ErrorCode{Err: manage.ErrStopping, Code: "stopping", Connect: connect.CodeUnavailable},
)

// Service is the running service, as far as an administrator may see it.
type Service interface {
	Readiness(ctx context.Context) *service.Readiness
	Config() *config.Config
	Cards() map[string][]*config.Profile
}

// Options configures New. All but Secret are required.
type Options struct {
	Service Service
	Models  *manage.Models
	Jobs    *manage.Jobs
	Cards   *devices.Finder
	// Adapters are those that this build has.
	Adapters map[string]*config.AdapterInfo
	// Reread is the configuration as the file has it now.
	Reread func() (*config.Config, error)
	// NeedsRestart is the settings of a configuration that the service would
	// need a restart to take up.
	NeedsRestart func(*config.Config) []string
	Origins      []config.Origin
	// Secret is the admin key. Without one, every call is refused.
	Secret content.Text
	Logger slog.Handler
}

// API serves the administration API.
type API struct {
	o       *Options
	handler http.Handler
}

// New is the API, ready to serve requests under Path.
func New(o *Options) (*API, error) {
	if o.Service == nil || o.Models == nil || o.Jobs == nil || o.Cards == nil || o.Adapters == nil || o.Reread == nil || o.NeedsRestart == nil || o.Logger == nil {
		return nil, errors.New("adminapi: only Secret and Origins may be left out")
	}
	server, err := rpc.NewServer(&rpc.Config{
		// Whoever has the key may use all of it.
		Access:              func(protoreflect.MethodDescriptor) (*rpc.Rule, error) { return rpc.Authenticated(), nil },
		Authenticator:       newGate(o.Secret),
		Errors:              wireErrors,
		Logger:              o.Logger,
		Limits:              rpc.Limits{MaxMessage: maxMessage},
		RefuseUnknownFields: true,
	})
	if err != nil {
		return nil, err
	}
	a := &API{o: o}
	pb.RegisterAdminServiceHandler(server.Connect(), a)
	mux := http.NewServeMux()
	if err := server.Mount(mux); err != nil {
		return nil, err
	}
	a.handler = originguard.New(o.Origins, markPrivate(mux), SecretHeader)
	return a, nil
}

// ServeHTTP implements http.Handler.
func (a *API) ServeHTTP(w http.ResponseWriter, r *http.Request) { a.handler.ServeHTTP(w, r) }

// GetHealth implements the generated handler, as do the rest.
func (a *API) GetHealth(ctx context.Context, _ *pb.GetHealthRequest) (*pb.GetHealthResponse, error) {
	return health(a.o.Service.Readiness(ctx), a.o.Service.Config()), nil
}

func (a *API) GetConfiguration(context.Context, *pb.GetConfigurationRequest) (*pb.GetConfigurationResponse, error) {
	return &pb.GetConfigurationResponse{Configuration: configuration(a.o.Service.Config())}, nil
}

func (a *API) CheckConfiguration(context.Context, *pb.CheckConfigurationRequest) (*pb.CheckConfigurationResponse, error) {
	cfg, err := a.o.Reread()
	if err != nil {
		found := problems(err)
		if len(found) == 0 {
			return nil, err
		}
		return &pb.CheckConfigurationResponse{Problems: found}, nil
	}
	return &pb.CheckConfigurationResponse{Configuration: configuration(cfg), NeedsRestart: a.o.NeedsRestart(cfg)}, nil
}

func (a *API) GetHardware(context.Context, *pb.GetHardwareRequest) (*pb.GetHardwareResponse, error) {
	cards, err := a.o.Cards.Cards()
	if err != nil {
		return nil, err
	}
	plain, _ := a.o.Cards.Find("gpu") // none if it isn't clear
	return hardware(cards, plain, a.o.Service.Cards()), nil
}

func (a *API) ListModels(context.Context, *pb.ListModelsRequest) (*pb.ListModelsResponse, error) {
	l, err := a.o.Models.List()
	if manage.FailureOf(err) == manage.FailureConfiguration {
		return nil, errConfiguration // whose words can quote the file, so not even the log has them
	}
	if err != nil {
		return nil, err
	}
	return listing(l, a.o.Adapters), nil
}

func (a *API) ReloadConfiguration(_ context.Context, r *pb.ReloadConfigurationRequest) (*pb.ReloadConfigurationResponse, error) {
	j, err := a.start(manage.ReloadJob, r.GetRequestId(), nil)
	return &pb.ReloadConfigurationResponse{Job: j}, err
}

func (a *API) InstallModels(_ context.Context, r *pb.InstallModelsRequest) (*pb.InstallModelsResponse, error) {
	j, err := a.startNamed(manage.InstallJob, r.GetRequestId(), r.GetNames())
	return &pb.InstallModelsResponse{Job: j}, err
}

func (a *API) VerifyModels(_ context.Context, r *pb.VerifyModelsRequest) (*pb.VerifyModelsResponse, error) {
	j, err := a.start(manage.VerifyJob, r.GetRequestId(), r.GetNames())
	return &pb.VerifyModelsResponse{Job: j}, err
}

func (a *API) UpdateModels(_ context.Context, r *pb.UpdateModelsRequest) (*pb.UpdateModelsResponse, error) {
	j, err := a.start(manage.UpdateJob, r.GetRequestId(), r.GetNames())
	return &pb.UpdateModelsResponse{Job: j}, err
}

func (a *API) RemoveModels(_ context.Context, r *pb.RemoveModelsRequest) (*pb.RemoveModelsResponse, error) {
	j, err := a.startNamed(manage.RemoveJob, r.GetRequestId(), r.GetNames())
	return &pb.RemoveModelsResponse{Job: j}, err
}

var requestID = regexp.MustCompile(`^[A-Za-z0-9-]{1,64}$`)

func invalid(field, rule, message string) error {
	return rpc.Invalid(&rpc.FieldError{Field: field, Rule: rule, Message: message})
}

// startNamed is start for what mustn't be taken to mean every model.
func (a *API) startNamed(kind manage.JobKind, request string, names []string) (*pb.Job, error) {
	if len(names) == 0 {
		return nil, invalid("names", "min_items", "name at least one")
	}
	return a.start(kind, request, names)
}

func (a *API) start(kind manage.JobKind, request string, names []string) (*pb.Job, error) {
	if !requestID.MatchString(request) {
		return nil, invalid("request_id", "pattern", "expected 1 to 64 letters, digits and dashes")
	}
	if len(names) > maxNames {
		return nil, invalid("names", "max_items", fmt.Sprintf("at most %d", maxNames))
	}
	for i, name := range names {
		if !config.ValidName(name) {
			return nil, invalid(fmt.Sprintf("names[%d]", i), "pattern", "no model can have this name")
		}
	}
	return answer(a.o.Jobs.Start(kind, names, request))
}

func answer(j *manage.Job, err error) (*pb.Job, error) {
	if err != nil {
		return nil, err
	}
	return job(j), nil
}

func (a *API) GetJob(_ context.Context, r *pb.GetJobRequest) (*pb.GetJobResponse, error) {
	j, err := answer(a.o.Jobs.Get(r.GetId()))
	return &pb.GetJobResponse{Job: j}, err
}

func (a *API) ListJobs(context.Context, *pb.ListJobsRequest) (*pb.ListJobsResponse, error) {
	res := &pb.ListJobsResponse{}
	for _, j := range a.o.Jobs.List() {
		res.Jobs = append(res.Jobs, job(j))
	}
	return res, nil
}

func (a *API) CancelJob(_ context.Context, r *pb.CancelJobRequest) (*pb.CancelJobResponse, error) {
	j, err := answer(a.o.Jobs.Cancel(r.GetId()))
	return &pb.CancelJobResponse{Job: j}, err
}
