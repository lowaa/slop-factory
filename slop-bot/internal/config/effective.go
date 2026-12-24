package config

import (
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
)

// Source says where an effective value came from.
type Source string

const (
	// FromFile is a value the config file wrote.
	FromFile Source = "file"
	// FromDefault is a key the file left out, at its default.
	FromDefault Source = "default"
	// Derived is a key the file left out whose value follows from others.
	Derived Source = "derived"
	// Override is a runtime override's (`slop-bot concurrency set`,
	// `slop-bot harness default`), kept in state.db.
	Override Source = "override"
)

// Setting is one effective value, as `doctor`, `status --settings` and
// `concurrency show` print it.
type Setting struct {
	Key    string
	Value  string
	Source Source
	// Note says what the value means when that isn't plain: a feature it
	// turns off, or what a derived value follows from.
	Note string
}

// Effective lists the values slop-bot runs with, outside the harness
// tables: every default and derived value, and what each 0 turns off. It
// reads what Parse computed, so it can't disagree with what runs.
func (c *Config) Effective() []Setting {
	e := &effective{c: c}
	e.general()
	e.concurrency()
	e.autonomy()
	e.agents()
	e.retention()
	return e.out
}

func (e *effective) general() {
	c := e.c
	e.add("workspace_dir", c.WorkspaceDir, "")
	user := ""
	if c.User == "" {
		user = "the OS user"
	}
	e.add("user", c.User, user)
	briefing := ""
	if c.BriefingPath == "" {
		briefing = "none"
	}
	e.add("briefing_path", c.BriefingPath, briefing)
	def := ""
	if c.defaultOverride {
		def = "the config file's: " + c.FileDefaultHarness()
	}
	e.add(KeyDefaultHarness, c.DefaultHarness, def)
	e.add("agents_may_set_urgent", strconv.FormatBool(*c.AgentsMaySetUrgent), "")
	e.host()
	e.add(KeyDebtEnabled, strconv.FormatBool(*c.Debt.Enabled), "")
	e.ticketing()
	e.add("web.enabled", strconv.FormatBool(c.Web.Enabled), "")
	e.add("web.kanban", strconv.FormatBool(c.Web.kanbanOn()), "")
	e.webAddresses()
	e.commentAuthors()
	e.add("artifacts.max_bytes", strconv.FormatInt(c.Artifacts.MaxBytes, 10), "")
	e.add("artifacts.total_bytes", strconv.FormatInt(c.Artifacts.TotalBytes, 10), "")
	e.add("log_level", c.LogLevel, "")
}

// webAddresses notes both addresses when there are two, which is what has
// doctor list them.
func (e *effective) webAddresses() {
	w := &e.c.Web
	direct, proxied := "", ""
	if w.Enabled && w.ExternalOrigin != "" {
		direct, proxied = "plain HTTP, round the HTTPS gateway", "through the HTTPS gateway"
	}
	e.add("web.listen", w.Listen, direct)
	e.add("web.external_origin", w.ExternalOrigin, proxied)
	e.add("web.allow_direct_access", strconv.FormatBool(w.AllowDirectAccess), "")
	var voice []string
	for _, console := range slices.Sorted(maps.Keys(w.Voice)) {
		voice = append(voice, console+" -> "+w.Voice[console])
	}
	note := ""
	if len(voice) == 0 {
		note = "Console offers no voice"
	}
	e.add("web.voice", strings.Join(voice, ", "), note)
}

func (e *effective) concurrency() {
	c := e.c
	e.add("concurrency.max_active", strconv.Itoa(c.Concurrency.MaxActive), "")
	urgent := ""
	if !c.UrgentPool() {
		urgent = "urgent pool off: urgent tickets share the normal pool"
	}
	e.add("concurrency.urgent.max_active", strconv.Itoa(c.Concurrency.Urgent.MaxActive), urgent)
	roleNote := ""
	if !c.Workflow.Enabled {
		roleNote = "workflow off: role pools not used"
	}
	e.add("concurrency.leads.max_active", strconv.Itoa(c.Concurrency.Leads.MaxActive), roleNote)
	e.add("concurrency.devs.max_active", strconv.Itoa(c.Concurrency.Devs.MaxActive), roleNote)
	e.add("concurrency.reviewers.max_active", strconv.Itoa(c.Concurrency.Reviewers.MaxActive), roleNote)
	live := fmt.Sprintf("%d × max_active", DefaultLivePerActive)
	if c.derivedMaxLive() != DefaultLivePerActive*c.Concurrency.MaxActive {
		live = "max_active + urgent.max_active"
		if c.Workflow.Enabled {
			live = "the slot total"
		}
	}
	e.add("concurrency.background.max_weekly_usage", strconv.FormatFloat(c.Concurrency.Background.MaxWeeklyUsage, 'g', -1, 64), "")
	e.derived("concurrency.max_live", strconv.Itoa(c.Concurrency.MaxLive), live)
}

func (e *effective) autonomy() {
	c := e.c
	e.add("autonomy.enabled", strconv.FormatBool(c.Autonomy.Enabled), "")
	e.add("autonomy.tickets_per_agent", strconv.Itoa(c.Autonomy.TicketsPerAgent), "")
	// The budget scales with the file's slots, which an override doesn't
	// change: agents' filings are counted against what the file allows.
	file := c.fileConfig()
	budget := fmt.Sprintf("tickets_per_agent × %d slots", file.Slots())
	if file.Slots() != c.Slots() {
		budget += " (the file's: an override doesn't change it)"
	}
	e.out = append(e.out, Setting{Key: "autonomy.budget", Value: strconv.Itoa(file.AutonomyBudget()), Source: Derived, Note: budget})
}

func (e *effective) agents() {
	c := e.c
	nudges := ""
	if c.Agents.Nudges == 0 {
		nudges = "stalled at the first stop without a reason"
	}
	e.add("agents.nudges", strconv.Itoa(c.Agents.Nudges), nudges)
	e.duration("agents.stall_after", c.Agents.StallAfter, "stall detection off")
	e.duration("agents.ask_reminder_after", c.Agents.AskReminderAfter, "reminders off")
	e.duration("agents.attach_lease", c.Agents.AttachLease, "")
}

func (e *effective) retention() {
	c := e.c
	for _, r := range c.retentions() {
		key := "retention." + r.name
		if r.name == "agents" {
			note := "at least retention.transcripts"
			if *r.d == 0 {
				note = "kept for good"
				if c.Retention.Transcripts == 0 {
					note += ", as transcripts are"
				}
			}
			e.derived(key, ShortDuration(r.d.D()), note)
			continue
		}
		e.duration(key, *r.d, "kept for good")
	}
}

func (e *effective) host() {
	h, note := &e.c.Host, ""
	if h.Name == "" {
		note = "the machine's hostname"
	}
	e.add("host.name", h.Name, note)
	e.add("host.provides", strings.Join(h.Provides, ", "), "")
}

type effective struct {
	c   *Config
	out []Setting
}

func (e *effective) ticketing() {
	t := &e.c.Ticketing
	e.add("ticketing.system", t.System, "")
	if t.Shared() {
		e.add("ticketing.url", t.URL, "")
		e.add("ticketing.token_file", t.TokenFile, "")
	}
	for _, key := range DeletionKeys {
		on := *e.c.deletionField(key)
		e.add(key, strconv.FormatBool(on), deletionNote(key, on))
	}
}

func (e *effective) source(key string) Source {
	if e.c.overridden(key) {
		return Override
	}
	if e.c.set[key] {
		return FromFile
	}
	return FromDefault
}

func (e *effective) add(key, value, note string) {
	e.out = append(e.out, Setting{Key: key, Value: value, Source: e.source(key), Note: note})
}

// derived is a key whose default follows from others: the note says how,
// unless the file wrote it.
func (e *effective) derived(key, value, note string) {
	if e.c.set[key] || e.c.overridden(key) {
		e.out = append(e.out, Setting{Key: key, Value: value, Source: e.source(key)})
		return
	}
	e.out = append(e.out, Setting{Key: key, Value: value, Source: Derived, Note: note})
}

// duration is a key whose 0 turns something off: off says what.
func (e *effective) duration(key string, d Duration, off string) {
	note := ""
	if d == 0 {
		note = off
	}
	e.add(key, ShortDuration(d.D()), note)
}

func (e *effective) commentAuthors() {
	for _, a := range e.c.CommentAuthorLists() {
		e.out = append(e.out, Setting{Key: a.Key(), Value: commentAuthorsValue(a.Logins), Source: a.Source, Note: commentAuthorsNote(a.Logins)})
	}
}
