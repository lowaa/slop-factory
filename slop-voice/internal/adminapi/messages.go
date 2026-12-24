package adminapi

import (
	"errors"
	"maps"
	"math"
	"slices"
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"

	pb "github.com/lowaa/slop-factory/slop-voice/api/gen/slopvoice/admin/v1"
	"github.com/lowaa/slop-factory/slop-voice/internal/config"
	"github.com/lowaa/slop-factory/slop-voice/internal/devices"
	"github.com/lowaa/slop-factory/slop-voice/internal/manage"
	"github.com/lowaa/slop-factory/slop-voice/internal/service"
	"github.com/lowaa/slop-factory/slop-voice/internal/voiceapi"
)

// What follows chooses what leaves the server, field by field. Never copy a
// whole struct, or an error's own words.

func health(now *service.Choices) *pb.GetHealthResponse {
	res := &pb.GetHealthResponse{Ready: now.Readiness().Ready}
	for _, kind := range config.Kinds() {
		off := true
		for _, c := range now.Profiles {
			if c.Profile.Kind == kind {
				off = false
				res.Providers = append(res.Providers, &pb.ProviderHealth{
					Component: voiceapi.ComponentOf(kind, &c.Component), Profile: c.Profile.Name, Selected: c.Selected,
				})
			}
		}
		if off {
			none := &service.Component{State: service.Unconfigured}
			res.Providers = append(res.Providers, &pb.ProviderHealth{Component: voiceapi.ComponentOf(kind, none)})
		}
	}
	return res
}

func configuration(cfg *config.Config) *pb.Configuration {
	c := &pb.Configuration{LocalOnly: *cfg.LocalOnly, VocabularyCount: count(len(cfg.Vocabulary)), Defaults: voiceapi.DefaultsOf(&cfg.Defaults)}
	for _, kind := range config.Kinds() {
		k := &pb.KindSettings{Kind: string(kind), Selected: cfg.SelectedName(kind)}
		for _, name := range slices.Sorted(maps.Keys(cfg.Profiles(kind))) {
			k.Profiles = append(k.Profiles, profile(cfg.Profiles(kind)[name]))
		}
		for _, p := range cfg.InUse(kind) {
			if p.Name != k.Selected {
				k.Offered = append(k.Offered, p.Name)
			}
		}
		c.Kinds = append(c.Kinds, k)
	}
	return c
}

func profile(p *config.Profile) *pb.Profile {
	to := p.Destination()
	res := &pb.Profile{
		Name: p.Name, Adapter: p.Adapter, Model: p.Model,
		Destination:          &pb.Destination{OffHost: to.OffHost, Host: to.Host},
		CredentialConfigured: p.CredentialFile != "",
		Device:               string(p.Device), Voices: p.Voices,
		PronunciationCount: count(len(p.Pronunciations)), TimeoutMs: millis(p.Timeout),
	}
	hears, judges := p.Kind == config.SpeechDetection, p.Kind == config.TurnDetection
	if hears || judges {
		res.Threshold = new(p.Threshold)
	}
	if hears {
		res.MinSpeechMs, res.PauseMs = new(millis(p.MinSpeech)), new(millis(p.Pause))
	}
	if judges {
		res.MaxPauseMs = new(millis(p.MaxPause))
	}
	return res
}

func count(n int) int32 { return int32(min(n, math.MaxInt32)) } // #nosec G115 -- bounded here

func millis(d time.Duration) int32 {
	return int32(min(d.Milliseconds(), math.MaxInt32)) // #nosec G115 -- bounded here, and config has no negative ones
}

// problems is where err says that the configuration is wrong, if it does.
func problems(err error) []*pb.ConfigurationProblem {
	var invalid *config.InvalidError
	if !errors.As(err, &invalid) {
		return nil
	}
	var all []*pb.ConfigurationProblem
	for _, p := range invalid.Problems {
		at := &pb.ConfigurationProblem{Setting: p.Setting}
		if p.Line > 0 {
			at.Line = new(count(p.Line))
		}
		all = append(all, at)
	}
	return all
}

func hardware(cards []*devices.Card, plain *devices.Card, users map[string][]*config.Profile) *pb.GetHardwareResponse {
	res := &pb.GetHardwareResponse{}
	for _, c := range cards {
		g := &pb.GraphicsCard{
			Number: count(c.Number), Vendor: c.Vendor, PciId: c.ID, MemoryUsedBytes: c.InUse,
			Default: plain != nil && plain.Address == c.Address,
		}
		if c.Memory > 0 {
			g.MemoryBytes = new(c.Memory)
		}
		for _, p := range users[c.Address] {
			g.UsedBy = append(g.UsedBy, &pb.ProfileRef{Kind: string(p.Kind), Name: p.Name})
		}
		res.GraphicsCards = append(res.GraphicsCards, g)
	}
	return res
}

var modelStates = map[manage.State]pb.ModelState{
	manage.StateNotInstalled: pb.ModelState_MODEL_STATE_NOT_INSTALLED,
	manage.StateInstalled:    pb.ModelState_MODEL_STATE_INSTALLED,
	manage.StateOutdated:     pb.ModelState_MODEL_STATE_OUTDATED,
	manage.StateUncatalogued: pb.ModelState_MODEL_STATE_UNCATALOGUED,
}

func listing(l *manage.Listing, adapters map[string]*config.AdapterInfo) *pb.ListModelsResponse {
	res := &pb.ListModelsResponse{}
	for _, x := range l.Models {
		m := &pb.Model{Name: x.Name, State: modelStates[x.State], SelectedBy: refs(x.SelectedBy)}
		if of := x.Model; of != nil {
			m.Kind, m.SizeBytes = string(of.Kind), of.Size()
			if adapters[of.Adapter] != nil {
				m.Adapter = of.Adapter // of a model in the config, it could be anything
			}
			m.Licence, m.Description, m.Devices, m.Voices = of.Licence, of.Description, of.Devices, of.Voices
		}
		res.Models = append(res.Models, m)
	}
	for _, name := range slices.Sorted(maps.Keys(l.Presets)) {
		p := l.Presets[name]
		res.Presets = append(res.Presets, &pb.Preset{Name: name, Description: p.Description, Models: p.Models})
	}
	return res
}

func refs(all []*manage.ProfileRef) []*pb.ProfileRef {
	var res []*pb.ProfileRef
	for _, r := range all {
		res = append(res, &pb.ProfileRef{Kind: string(r.Kind), Name: r.Name})
	}
	return res
}

var (
	jobKinds = map[manage.JobKind]pb.JobKind{
		manage.ReloadJob:  pb.JobKind_JOB_KIND_RELOAD,
		manage.InstallJob: pb.JobKind_JOB_KIND_INSTALL,
		manage.VerifyJob:  pb.JobKind_JOB_KIND_VERIFY,
		manage.UpdateJob:  pb.JobKind_JOB_KIND_UPDATE,
		manage.RemoveJob:  pb.JobKind_JOB_KIND_REMOVE,
	}
	jobStates = map[manage.JobState]pb.JobState{
		manage.Running:      pb.JobState_JOB_STATE_RUNNING,
		manage.Succeeded:    pb.JobState_JOB_STATE_SUCCEEDED,
		manage.Unsuccessful: pb.JobState_JOB_STATE_FAILED,
		manage.Cancelled:    pb.JobState_JOB_STATE_CANCELLED,
	}
	modelResults = map[manage.Result]pb.ModelResult{
		manage.Failed:       pb.ModelResult_MODEL_RESULT_FAILED,
		manage.Installed:    pb.ModelResult_MODEL_RESULT_INSTALLED,
		manage.Already:      pb.ModelResult_MODEL_RESULT_ALREADY_INSTALLED,
		manage.Updated:      pb.ModelResult_MODEL_RESULT_UPDATED,
		manage.UpToDate:     pb.ModelResult_MODEL_RESULT_UP_TO_DATE,
		manage.Uncatalogued: pb.ModelResult_MODEL_RESULT_UNCATALOGUED,
		manage.Intact:       pb.ModelResult_MODEL_RESULT_INTACT,
		manage.Removed:      pb.ModelResult_MODEL_RESULT_REMOVED,
	}
	profileChanges = map[service.Change]pb.ProfileChange{
		service.Loaded: pb.ProfileChange_PROFILE_CHANGE_LOADED,
		service.Kept:   pb.ProfileChange_PROFILE_CHANGE_KEPT,
		service.Off:    pb.ProfileChange_PROFILE_CHANGE_OFF,
	}
)

func job(j *manage.Job) *pb.Job {
	res := &pb.Job{Id: j.ID, Kind: jobKinds[j.Kind], State: jobStates[j.State], StartedAt: timestamppb.New(j.Started), Names: j.Names}
	if !j.Finished.IsZero() {
		res.FinishedAt = timestamppb.New(j.Finished)
	}
	if d := j.Download; d != nil {
		res.Download = &pb.Download{Model: d.Model, ReceivedBytes: d.Received, TotalBytes: d.Total}
	}
	for _, o := range j.Outcomes {
		res.Outcomes = append(res.Outcomes, outcome(o))
	}
	if r := j.Reloaded; r != nil {
		res.Reload = &pb.ReloadResult{NeedsRestart: r.NeedsRestart}
		for _, k := range r.Applied {
			res.Reload.Profiles = append(res.Reload.Profiles, &pb.AppliedProfile{
				Kind: string(k.Kind), Change: profileChanges[k.Change], Profile: k.Profile, Reason: string(k.Reason),
			})
		}
	}
	if j.Err != nil {
		res.Failure = failure(j.Err)
	}
	return res
}

func outcome(o *manage.Outcome) *pb.ModelOutcome {
	res := &pb.ModelOutcome{Model: o.Model, Result: modelResults[o.Result]}
	if o.Err == nil {
		return res
	}
	if o.Result != manage.Failed {
		res.OldVersionLeft = true
		return res
	}
	res.Failure = string(manage.FailureOf(o.Err))
	var selected *manage.SelectedError
	if errors.As(o.Err, &selected) {
		res.SelectedBy = refs(selected.By)
	}
	return res
}

func failure(err error) *pb.JobFailure {
	res := &pb.JobFailure{Code: string(manage.FailureOf(err)), Problems: problems(err)}
	var providers *service.ReloadError
	if errors.As(err, &providers) {
		for _, p := range providers.Problems {
			res.Providers = append(res.Providers, &pb.ProviderProblem{
				Profile: &pb.ProfileRef{Kind: string(p.Kind), Name: p.Profile}, Model: p.Model,
				Reason: string(p.Reason), HttpStatus: count(p.Status),
			})
		}
	}
	return res
}
