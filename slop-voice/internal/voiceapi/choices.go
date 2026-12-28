package voiceapi

import (
	"context"

	pb "github.com/lowaa/slop-factory/slop-voice/api/gen/slopvoice/v1"
	"github.com/lowaa/slop-factory/slop-voice/internal/config"
	"github.com/lowaa/slop-factory/slop-voice/internal/service"
	"github.com/lowaa/slop-factory/slop-voice/internal/summary"
)

var (
	frequencies = map[string]pb.ProgressFrequency{
		"important": pb.ProgressFrequency_PROGRESS_FREQUENCY_IMPORTANT, "some": pb.ProgressFrequency_PROGRESS_FREQUENCY_SOME,
		"all": pb.ProgressFrequency_PROGRESS_FREQUENCY_ALL,
	}
	sensitivities = map[string]pb.Sensitivity{
		"off": pb.Sensitivity_SENSITIVITY_OFF, "low": pb.Sensitivity_SENSITIVITY_LOW,
		"normal": pb.Sensitivity_SENSITIVITY_NORMAL, "high": pb.Sensitivity_SENSITIVITY_HIGH,
	}
)

// GetChoices implements the generated handler.
func (a *API) GetChoices(ctx context.Context, _ *pb.GetChoicesRequest) (*pb.GetChoicesResponse, error) {
	now := a.voice.Choices(ctx)
	res := &pb.GetChoicesResponse{Defaults: DefaultsOf(now.Defaults)}
	for _, c := range now.Profiles {
		res.Choices = append(res.Choices, choiceOf(c))
	}
	return res, nil
}

// choiceOf names each thing that a page may know, so that a setting added to
// a profile stays here until someone decides otherwise.
func choiceOf(c *service.Choice) *pb.Choice {
	p := c.Profile
	res := &pb.Choice{
		Kind: string(p.Kind), Name: p.Name, Model: p.Model, Selected: c.Selected,
		State: states[c.State], Reason: string(c.Reason), Voices: p.Voices, Pronounces: p.Pronounces,
		InShort: c.InShort,
	}
	if to := p.Destination(); to.OffHost {
		res.Destination = &pb.Destination{Host: to.Host, Relayed: !p.Endpoint.OffHost(), Consent: p.Consent()}
	}
	return res
}

// DefaultsOf is d as a page is told it.
func DefaultsOf(d *config.Defaults) *pb.SpokenDefaults {
	return &pb.SpokenDefaults{
		Options: &pb.SpeechOptions{
			Preset: wireOf(presets, summary.Preset(d.Preset)), Verbosity: wireOf(verbosities, summary.Verbosity(d.Verbosity)),
			Tone: wireOf(tones, summary.Tone(d.Tone)), Code: wireOf(codes, summary.Code(d.Code)),
		},
		Progress: frequencies[d.Progress], Sensitivity: sensitivities[d.Sensitivity], Rate: d.Rate, QuietHours: d.QuietHours,
	}
}

// wireOf is option's opposite.
func wireOf[K, V comparable](all map[K]V, v V) (k K) {
	for k, is := range all {
		if is == v {
			return k
		}
	}
	return k
}
