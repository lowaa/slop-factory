package platform

import "runtime"

// OS is an operating system slop-bot knows how to run its service on.
type OS string

const (
	Linux  OS = "linux"
	Darwin OS = "darwin"
)

// Current is the OS this binary runs on.
func Current() OS { return OS(runtime.GOOS) }

// HasSystemd is whether the service manager is systemd.
func (o OS) HasSystemd() bool { return o == Linux }

// HasLaunchd is whether the service manager is launchd.
func (o OS) HasLaunchd() bool { return o == Darwin }
