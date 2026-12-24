package manage

import (
	"context"
	"errors"

	"github.com/lowaa/slop-factory/slop-voice/internal/config"
	"github.com/lowaa/slop-factory/slop-voice/internal/models"
	"github.com/lowaa/slop-factory/slop-voice/internal/service"
)

// Failure is why something didn't work, from a fixed set that is safe to show
// to anyone: an error's own words can have a path or a key in them.
// docs/administration.md lists them.
type Failure string

const (
	FailureUnknownModel  Failure = "unknown_model"
	FailureExternalModel Failure = "external_model"
	FailureSelected      Failure = "selected"
	FailureInUse         Failure = "in_use"
	FailureBusy          Failure = "busy"
	FailureNotInstalled  Failure = "not_installed"
	FailureDamaged       Failure = "damaged"
	FailureDownload      Failure = "download_failed"
	FailureCancelled     Failure = "cancelled"
	FailureConfiguration Failure = "configuration_invalid"
	FailureProviders     Failure = "providers_failed"
	FailureLoading       Failure = "loading"
	FailureInternal      Failure = "internal"
)

// FailureOf says which err is.
func FailureOf(err error) Failure {
	for _, known := range []struct {
		err error
		is  Failure
	}{
		// A download that was cancelled is that before it is a failed one.
		{context.Canceled, FailureCancelled},
		{ErrUnknownModel, FailureUnknownModel},
		{models.ErrInUse, FailureInUse},
		{models.ErrBusy, FailureBusy},
		{service.ErrBusy, FailureBusy},
		{service.ErrLoading, FailureLoading},
		{models.ErrNotInstalled, FailureNotInstalled},
		{models.ErrDamaged, FailureDamaged},
	} {
		if errors.Is(err, known.err) {
			return known.is
		}
	}
	var external *ExternalError
	var selected *SelectedError
	var download *models.DownloadError
	var invalid *config.InvalidError
	var providers *service.ReloadError
	switch {
	case errors.As(err, &external):
		return FailureExternalModel
	case errors.As(err, &selected):
		return FailureSelected
	case errors.As(err, &download):
		return FailureDownload
	case errors.As(err, &invalid):
		return FailureConfiguration
	case errors.As(err, &providers):
		return FailureProviders
	}
	return FailureInternal
}
