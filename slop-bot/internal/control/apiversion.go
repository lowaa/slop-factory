package control

import (
	"fmt"
	"net/http"
	"strconv"
)

// APISides is what each side of a call runs: its api.Version (0 for none)
// and its build ("" when unknown).
type APISides struct {
	CLI, Daemon           int
	CLIBuild, DaemonBuild string
}

// headerAPIVersion is the API version h carries: 0 for none, as from a
// side that predates them, or for one that isn't a number.
func headerAPIVersion(h http.Header) int {
	n, err := strconv.Atoi(h.Get(APIVersionHeader))
	if err != nil {
		return 0
	}
	return n
}

// APISkewError is the two sides speaking different API versions. Every
// side says it the same way: the daemon to a CLI it refuses, which may be
// too old to say it itself, the CLI to a daemon it won't believe, and
// `health` and `doctor` as their warning.
func APISkewError(s *APISides) error {
	return fmt.Errorf("%w: the daemon runs %s and this CLI %s%s; %s",
		ErrVersionSkew, describeAPI(s.Daemon), describeAPI(s.CLI), describeBuilds(s.DaemonBuild, s.CLIBuild), RestartHint)
}

// describeBuilds is "" unless both builds are known.
func describeBuilds(daemon, cli string) string {
	if daemon == "" || cli == "" {
		return ""
	}
	return fmt.Sprintf(" (daemon build %s, CLI build %s)", daemon, cli)
}

func describeAPI(n int) string {
	if n == 0 {
		return "no API version (it predates them)"
	}
	return fmt.Sprintf("API v%d", n)
}
