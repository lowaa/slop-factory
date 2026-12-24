package config

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A 0 the user writes is what they meant: a feature off, or keep forever.
// Only an absent key takes the default.
func TestAnExplicitZeroIsKept(t *testing.T) {
	t.Parallel()
	c, err := parse(t, `
concurrency: {urgent: {max_active: 0}}
agents: {nudges: 0, stall_after: 0s, ask_reminder_after: 0s}
retention: {transcripts: 0s, events: 0s, state_changes: 0s, messages: 0s, agents: 0s}
`)
	require.NoError(t, err)
	assert.Equal(t, 0, c.Concurrency.Urgent.MaxActive)
	assert.False(t, c.UrgentPool(), "urgent.max_active 0 turns the urgent pool off")
	assert.Equal(t, 0, c.Agents.Nudges, "an agent that stops without a reason is stalled at once")
	assert.Zero(t, c.Agents.StallAfter.D(), "stall detection off")
	assert.Zero(t, c.Agents.AskReminderAfter.D(), "reminders off")
	for name, d := range map[string]Duration{
		"transcripts": c.Retention.Transcripts, "events": c.Retention.Events, "state_changes": c.Retention.StateChanges,
		"messages": c.Retention.Messages, "agents": c.Retention.Agents,
	} {
		assert.Zero(t, d.D(), "retention.%s 0 keeps them for good", name)
	}
	assert.Equal(t, 4, c.Slots(), "the normal pool alone")
	assert.Equal(t, 12, c.Concurrency.MaxLive)
}

// A key written with no value (YAML's null) is unset, as a key left out
// is: it takes the default, not 0.
func TestANullValueTakesTheDefault(t *testing.T) {
	t.Parallel()
	c, err := parse(t, "agents: {nudges: ~, stall_after: null}\nretention:\n  events:\n")
	require.NoError(t, err)
	assert.Equal(t, DefaultNudges, c.Agents.Nudges)
	assert.Equal(t, DefaultStallAfter, c.Agents.StallAfter.D())
	assert.Equal(t, DefaultRetention, c.Retention.Events.D())
}

// Where 0 means nothing useful, writing it is an error, not a silent default.
func TestAnExplicitZeroThatCantWorkIsRefused(t *testing.T) {
	t.Parallel()
	for yml, want := range map[string]string{
		"concurrency: {max_active: 0}\n":            "concurrency.max_active: must be at least 1",
		"concurrency: {max_live: 0}\n":              "concurrency.max_live: 0 is below",
		"autonomy: {tickets_per_agent: 0}\n":        "autonomy.tickets_per_agent: must be at least 1",
		"agents: {attach_lease: 0s}\n":              "agents.attach_lease: 0s is below 1s",
		"agents: {nudges: -1}\n":                    "agents.nudges: must not be negative",
		"concurrency: {urgent: {max_active: -1}}\n": "concurrency.urgent.max_active: must not be negative",
	} {
		_, err := parse(t, yml)
		assert.ErrorContains(t, err, want, yml)
	}
}

// Ended agents must outlast their transcripts: a retained transcript is
// found by its ticket's id through the agent's record.
func TestAgentRetentionBelowTranscriptsIsRefused(t *testing.T) {
	t.Parallel()
	_, err := parse(t, "retention: {transcripts: 72h, agents: 24h}\n")
	assert.ErrorContains(t, err, "retention.agents: 24h is shorter than retention.transcripts (72h)")
	_, err = parse(t, "retention: {transcripts: 0s, agents: 24h}\n")
	assert.ErrorContains(t, err, "retention.agents: 24h is shorter than retention.transcripts (kept for good)")

	c, err := parse(t, "retention: {transcripts: 0s}\n")
	require.NoError(t, err)
	assert.Zero(t, c.Retention.Agents.D(), "derived: transcripts kept for good keep their agents for good")
	c, err = parse(t, "retention: {transcripts: 72h, agents: 0s}\n")
	require.NoError(t, err, "agents kept for good outlast any transcript")
	assert.Zero(t, c.Retention.Agents.D())
}

func TestEffectiveSaysWhereEachValueCameFrom(t *testing.T) {
	t.Parallel()
	c, err := parse(t, "concurrency: {max_active: 2}\nagents: {stall_after: 0s}\nretention: {transcripts: 2400h}\n")
	require.NoError(t, err)
	got := map[string]Setting{}
	for _, s := range c.Effective() {
		got[s.Key] = s
	}
	assert.Equal(t, Setting{Key: "concurrency.max_active", Value: "2", Source: FromFile}, got["concurrency.max_active"])
	assert.Equal(t, Setting{Key: "concurrency.max_live", Value: "6", Source: Derived, Note: "3 × max_active"}, got["concurrency.max_live"])
	assert.Equal(t, Setting{Key: "agents.stall_after", Value: "0s", Source: FromFile, Note: "stall detection off"}, got["agents.stall_after"])
	assert.Equal(t, Setting{Key: "agents.nudges", Value: "3", Source: FromDefault}, got["agents.nudges"])
	assert.Equal(t, Setting{Key: "retention.agents", Value: "2400h", Source: Derived, Note: "at least retention.transcripts"},
		got["retention.agents"])
	assert.Equal(t, Setting{Key: "autonomy.budget", Value: "30", Source: Derived, Note: "tickets_per_agent × 3 slots"}, got["autonomy.budget"])
	assert.Equal(t, Setting{Key: "web.kanban", Value: "true", Source: FromDefault}, got["web.kanban"])
	assert.Equal(t, Setting{Key: "user", Value: "", Source: FromDefault, Note: "the OS user"}, got["user"])
}

// A derived value says what it followed from in the case that applied.
func TestEffectiveSaysWhichRuleDerivedAValue(t *testing.T) {
	t.Parallel()
	c, err := parse(t, "concurrency: {max_active: 1, urgent: {max_active: 5}}\nretention: {transcripts: 0s}\n")
	require.NoError(t, err)
	got := map[string]Setting{}
	for _, s := range c.Effective() {
		got[s.Key] = s
	}
	assert.Equal(t, Setting{Key: "concurrency.max_live", Value: "6", Source: Derived, Note: "max_active + urgent.max_active"},
		got["concurrency.max_live"])
	assert.Equal(t, Setting{Key: "retention.agents", Value: "0s", Source: Derived, Note: "kept for good, as transcripts are"},
		got["retention.agents"])

	c, err = parse(t, "concurrency: {max_live: 20}\nretention: {agents: 9000h}\nuser: ada\nbriefing_path: /b.md\n")
	require.NoError(t, err)
	got = map[string]Setting{}
	for _, s := range c.Effective() {
		got[s.Key] = s
	}
	assert.Equal(t, Setting{Key: "concurrency.max_live", Value: "20", Source: FromFile}, got["concurrency.max_live"],
		"a value the file wrote isn't derived")
	assert.Equal(t, Setting{Key: "retention.agents", Value: "9000h", Source: FromFile}, got["retention.agents"])
	assert.Equal(t, Setting{Key: "user", Value: "ada", Source: FromFile}, got["user"])
	assert.Equal(t, Setting{Key: "briefing_path", Value: "/b.md", Source: FromFile}, got["briefing_path"])
}

func TestEffectiveNamesWhatIsOff(t *testing.T) {
	t.Parallel()
	c, err := parse(t, "concurrency: {urgent: {max_active: 0}}\nagents: {ask_reminder_after: 0s}\nretention: {events: 0s}\n")
	require.NoError(t, err)
	got := map[string]Setting{}
	for _, s := range c.Effective() {
		got[s.Key] = s
	}
	assert.Equal(t, "urgent pool off: urgent tickets share the normal pool", got["concurrency.urgent.max_active"].Note)
	assert.Equal(t, "reminders off", got["agents.ask_reminder_after"].Note)
	assert.Equal(t, "kept for good", got["retention.events"].Note)
	assert.Equal(t, "2160h", got["retention.messages"].Value, "as the config would write it")
	assert.Equal(t, 15*time.Minute, c.Agents.StallAfter.D())
}

func TestRetentionDefaultAndLegacyOverrides(t *testing.T) {
	t.Parallel()
	c, err := parse(t, "retention: {default: 12h, events: 1h, messages: 48h}\n")
	require.NoError(t, err)
	assert.Equal(t, 12*time.Hour, c.Retention.Transcripts.D())
	assert.Equal(t, 12*time.Hour, c.Retention.Agents.D())
	assert.Equal(t, time.Hour, c.Retention.Events.D())
	assert.Equal(t, 48*time.Hour, c.Retention.Linked())
	for _, key := range []string{"default", "transcripts", "events", "state_changes", "messages", "agents"} {
		c, err = parse(t, "retention: {"+key+": 0}\n")
		require.NoError(t, err)
		assert.Zero(t, c.Retention.Linked(), key)
	}
	c, err = parse(t, "retention: {agents: 720h}\n")
	require.NoError(t, err, "valid before the transcript default increased")
	assert.Equal(t, 720*time.Hour, c.Retention.Agents.D())
	assert.Equal(t, 90*24*time.Hour, c.Retention.Linked())
	_, err = parse(t, "retention: {default: -1h}\n")
	assert.ErrorContains(t, err, "retention.default")
}
