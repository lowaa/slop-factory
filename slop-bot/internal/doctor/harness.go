package doctor

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/lowaa/slop-factory/slop-bot/internal/config"
	"github.com/lowaa/slop-factory/slop-bot/internal/execx"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/agentproc"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/registry"
)

// harnessCheck is one configured harness being checked: the registry.Prober
// its descriptor's Probe reports through.
type harnessCheck struct {
	d     *Doctor
	desc  *registry.Descriptor
	group string
	bin   string
	cfg   *config.HarnessConfig
	// onlyWarn caps the checks at Warn, for a harness this build can't run.
	onlyWarn bool
}

var _ registry.Prober = (*harnessCheck)(nil)

// Name implements registry.Prober.
func (h *harnessCheck) Name() string { return h.desc.Name }

// Model implements registry.Prober.
func (h *harnessCheck) Model() string { return h.cfg.Model }

// Env implements registry.Prober: the environment the harness's agents
// get, its own API keys only with the opt-in. A probe run with more could
// pass on a key no agent will have.
func (h *harnessCheck) Env() []string {
	return agentproc.AgentEnv(&agentproc.EnvOptions{
		Base: h.d.opts.Environ(), Keys: registry.Builtin.APIKeys(h.desc, h.cfg.APIKeyOptIn),
	})
}

// Run implements registry.Prober.
func (h *harnessCheck) Run(ctx context.Context, c *registry.ProbeCommand) (*registry.ProbeResult, error) {
	res, err := h.d.opts.Commands.Run(ctx, &execx.Command{Path: h.bin, Args: c.Args, Env: h.Env(), Input: c.Input, Done: c.Done, Then: c.Then})
	if err != nil {
		return nil, err
	}
	return &registry.ProbeResult{Stdout: res.Stdout, Stderr: res.Stderr, ExitCode: res.ExitCode}, nil
}

// KeyOptIn implements registry.Prober: opted in, and set in this
// environment.
func (h *harnessCheck) KeyOptIn(envVar string) bool { return h.cfg.APIKeyOptIn && h.d.env(envVar) }

// ServiceKeyFix implements registry.Prober: the unit and plist carry only
// paths and PATH, and a service manager never reads a shell profile.
func (h *harnessCheck) ServiceKeyFix(name string) string {
	return h.d.forOS(hint{
		linux: "give the service the key too: `systemctl --user import-environment " + name + "` now, and a " +
			"~/.config/environment.d/*.conf line for later logins, then re-run slop-bot install",
		darwin: "give the service the key too: `launchctl setenv " + name + " ...`, then re-run slop-bot install",
	})
}

// Pass implements registry.Prober.
func (h *harnessCheck) Pass(row, detail string) { h.add(row, Pass, detail, "") }

// Warn implements registry.Prober.
func (h *harnessCheck) Warn(row, detail, fix string) { h.add(row, Warn, detail, fix) }

// Fail implements registry.Prober.
func (h *harnessCheck) Fail(row, detail, fix string) { h.add(row, Fail, detail, fix) }

// Skip implements registry.Prober.
func (h *harnessCheck) Skip(row, detail string) { h.add(row, Skip, detail, "") }

func (h *harnessCheck) add(name string, level Level, detail, fix string) {
	if h.onlyWarn && level == Fail {
		level = Warn
	}
	h.d.add(h.group, name, level, detail, fix)
}

func (d *Doctor) checkHarness(ctx context.Context, name string, cfg *config.HarnessConfig) {
	desc, ok := registry.Builtin.Lookup(name)
	if !ok {
		return // config validation has already refused an unknown harness
	}
	h := &harnessCheck{d: d, desc: desc, group: "harness " + name, cfg: cfg}
	if !d.implemented(name, cfg.Driver) {
		// The default harness is what blank tickets run on, so none of them
		// could start; another one only parks the tickets that name it.
		level, fix := Warn, "its tickets are marked misconfigured until a build has it; drop it from harnesses"
		if name == d.opts.Config.DefaultHarness {
			level, fix = Fail, "set default_harness to a harness this build runs ("+strings.Join(d.runnable(), ", ")+")"
		}
		h.add("implemented", level, fmt.Sprintf("this build of slop-bot can't run %s under the %s driver yet", name, cfg.Driver), fix)
		// Its probes still say what a build that has it would need, but
		// nothing runs it here: they mustn't fail doctor, and so install.
		h.onlyWarn = true
	}
	bin, err := d.opts.Commands.LookPath(desc.Binary)
	if err != nil {
		h.add("binary", Fail, desc.Binary+" isn't on PATH", d.forOS(hint{linux: desc.Install.Linux, darwin: desc.Install.Darwin}))
		return
	}
	h.bin = bin
	h.add("binary", Pass, bin, "")
	d.checkVersion(ctx, &versionCheck{group: h.group, row: "version", tested: desc.Tested, name: desc.Binary, path: bin, args: []string{"--version"}})
	if desc.Probe != nil {
		desc.Probe(ctx, h)
	}
}

// runnable are the harnesses this build runs under their default drivers.
func (d *Doctor) runnable() []string {
	var out []string
	for _, desc := range registry.Builtin.All() {
		if d.implemented(desc.Name, desc.DefaultDriver()) {
			out = append(out, desc.Name)
		}
	}
	return out
}

// Listed implements registry.Prober: the configured model against a
// harness's list.
func (h *harnessCheck) Listed(list *registry.ModelList) {
	name := h.desc.Name
	m, ids, def := h.cfg.Model, list.IDs, list.Default
	switch {
	case m == "" && def != "":
		h.add("model", Pass, fmt.Sprintf("%s's default, %s (harnesses.%s.model is blank)", name, def, name), "")
	case m == "":
		h.add("model", Pass, fmt.Sprintf("%s's own default (harnesses.%s.model is blank)", name, name), "")
	case slices.Contains(ids, m):
		h.add("model", Pass, m+" (in "+name+"'s model list)", "")
	case list.Partial:
		h.add("model", Warn, fmt.Sprintf("%s isn't on the first page of %s's model list (%s)", m, name, abbreviate(ids)),
			"check the model name; doctor reads only the first page")
	default:
		h.add("model", Fail, fmt.Sprintf("%s isn't in %s's model list (%s)", m, name, abbreviate(ids)),
			fmt.Sprintf("set harnesses.%s.model to a listed model, or leave it blank", name))
	}
}

// abbreviate keeps a model list to a report line.
func abbreviate(ids []string) string {
	const keep = 5
	if len(ids) <= keep {
		return strings.Join(ids, ", ")
	}
	return fmt.Sprintf("%s, and %d more", strings.Join(ids[:keep], ", "), len(ids)-keep)
}
