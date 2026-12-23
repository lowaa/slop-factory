// Package harnesstest tests the harness module's drivers together with
// slop-bot's own parts: the merge guard, the CLI's hooks, the config and the
// tier 2 pins. What needs only the drivers is tested beside them.
package harnesstest

import (
	"context"
	"log/slog"
	"os"
	"testing"

	"github.com/lowaa/slop-factory/slop-bot/internal/cli"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/conformance"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/conformance/scripted"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/fake/faketest"
)

// hookReexec makes this test binary the slop-bot CLI when a harness runs it
// as its pre-tool hook, so the real `slop-bot hook pre-tool` answers.
const hookReexec = "SLOP_BOT_TIER2_HOOK_REEXEC"

func TestMain(m *testing.M) {
	scripted.ExecIfLauncher()
	// As the fake harness, this binary is agy's hook relay (scripted.Agy).
	// Before the CLI hook: agy's merge guard test runs in a guard workspace,
	// whose environment asks for that too.
	faketest.ExecIfFake()
	execIfHook()
	os.Exit(m.Run())
}

// execIfHook runs the CLI and exits, when this process is a hook.
func execIfHook() {
	if os.Getenv(hookReexec) != "1" {
		return
	}
	deps, err := cli.FromOS()
	if err != nil {
		os.Exit(1)
	}
	os.Exit(cli.Execute(context.Background(), deps, os.Args[1:]))
}

func discard() *slog.Logger { return slog.New(slog.DiscardHandler) }

// TestCodexConformanceUnderTheMergeGuard: guarded as the daemon runs it,
// every command goes through the real classifier, which must not slow or
// break anything else.
func TestCodexConformanceUnderTheMergeGuard(t *testing.T) {
	t.Parallel()
	scripted.OptIn(t)
	bin := scripted.Binary(t, "codex")
	conformance.Run(t, func(t *testing.T) *conformance.Subject {
		return scripted.NewSubject(t, "codex", bin, &scripted.Options{Shell: scripted.CodexShell}, scripted.Codex, &scripted.TargetOptions{Guard: realGuard(t)})
	})
}
