// Package version reports the build's version, stamped at link time.
package version

import "runtime/debug"

// value is overwritten with -ldflags "-X .../internal/version.value=<v>".
var value = "dev"

// String returns the version this binary was built as.
func String() string { return value }

// Revision returns the VCS revision this binary was built from, as the
// Go toolchain stamped it into the build info. It is "" when the build
// carries none: a dev build, or one stripped of its build info.
// ReadBuildInfo returns nil when the build carries no build info, which
// revisionFrom already treats as no revision.
func Revision() string {
	info, _ := debug.ReadBuildInfo()
	return revisionFrom(info)
}

func revisionFrom(info *debug.BuildInfo) string {
	if info == nil {
		return ""
	}
	for _, s := range info.Settings {
		if s.Key == "vcs.revision" {
			return s.Value
		}
	}
	return ""
}
