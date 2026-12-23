package scripted

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/harness"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/conformance"
	"github.com/lowaa/slop-factory/slop-bot/internal/scriptedmodel"
)

// fixture is what every harness's subject shares: a scripted model, a
// puppet on it, and one workspace, reused for the resume (a harness finds a
// conversation to resume by its directory).
type fixture struct {
	server *scriptedmodel.Server
	puppet *Puppet
	// bin and env launch the harness through the puppet's launcher.
	bin string
	env map[string]string
	ws  *harness.Workspace
}

// newFixture fills in opts' Server and Briefing; the rest is the harness's.
func newFixture(t *testing.T, name, target string, opts *Options) *fixture {
	t.Helper()
	// The first TempDir registers their removal, and cleanups run last
	// first: so it runs after the puppet's, which ends the harnesses still
	// writing to them.
	briefingFile := filepath.Join(t.TempDir(), "briefing.md")
	server, err := scriptedmodel.New(nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = server.Close() })
	briefing := "TIER2-BRIEFING-" + name + "-5c1e"
	o := *opts
	o.Server, o.Briefing = server, briefing
	puppet, err := New(t, &o)
	require.NoError(t, err)
	bin, env, err := puppet.Launcher(target)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(briefingFile, []byte(briefing), 0o600))
	return &fixture{
		server: server, puppet: puppet, bin: bin, env: env,
		ws: &harness.Workspace{
			Agent: "a1", Ticket: "7", Dir: t.TempDir(), Permissive: true,
			Briefing: briefing, BriefingFile: briefingFile,
		},
	}
}

func (f *fixture) subject(h harness.AIHarness, extraEnv map[string]string) *conformance.Subject {
	for k, v := range f.env {
		extraEnv[k] = v
	}
	f.ws.Env = extraEnv
	return &conformance.Subject{
		Harness:   f.puppet.Harness(h),
		Workspace: func(*testing.T) *harness.Workspace { return f.ws },
		Puppet:    f.puppet,
	}
}

// NewTarget is one of the Target constructors.
type NewTarget func(*testing.T, *TargetOptions) *Target

// NewSubject is the conformance subject for a harness with a Target,
// launched through the puppet's launcher, which po configures; o says how
// the Target is built, less its binary and server, which are the fixture's.
func NewSubject(t *testing.T, name, bin string, po *Options, target NewTarget, o *TargetOptions) *conformance.Subject {
	t.Helper()
	f := newFixture(t, name, bin, po)
	to := *o
	to.Binary, to.ServerURL = f.bin, f.server.URL()
	tg := target(t, &to)
	tg.Workspace(f.ws)
	return f.subject(tg.Harness, f.ws.Env)
}
