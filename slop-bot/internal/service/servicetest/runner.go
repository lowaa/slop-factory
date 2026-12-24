// Package servicetest is go-service-kit's fake runner, set up for slop-bot's
// service, so tests drive a Manager without touching the real systemd or
// launchd.
package servicetest

import (
	servicekit "github.com/lowaa/go-service-kit"
	"github.com/lowaa/go-service-kit/servicekittest"

	"github.com/lowaa/slop-factory/slop-bot/internal/platform"
	"github.com/lowaa/slop-factory/slop-bot/internal/service"
)

// NewHealthyRunner is a fake whose service manager is up and does what it
// is asked: every command a Manager runs for goos and uid succeeds with no
// output, until the test answers it otherwise. Any other command is an
// error.
func NewHealthyRunner(goos platform.OS, uid int) *servicekittest.Runner {
	return servicekittest.NewHealthyRunner(
		&servicekit.Service{Name: service.Name, Launchd: servicekit.Launchd{Label: service.Label}},
		&servicekit.Host{OS: string(goos), UID: uid})
}
