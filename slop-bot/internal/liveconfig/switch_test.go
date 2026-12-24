package liveconfig_test

import (
	"context"
	"errors"
	"log/slog"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/config"
	"github.com/lowaa/slop-factory/slop-bot/internal/liveconfig"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

func bptr(b bool) *bool { return &b }

// linked is the safe linked deletion setting as l has it.
func linked(l *liveconfig.Live) *config.Setting {
	for _, s := range l.DeletionSettings() {
		if s.Key == config.KeySafeLinkedDeletion {
			return &s
		}
	}
	return nil
}

func TestASwitchOverrideIsInForceAtOnceAfterARestartAndThroughAReload(t *testing.T) {
	t.Parallel()
	f := newFixture(t, file)
	l := f.load()
	ctx := context.Background()
	assert.Equal(t, map[string]string{
		config.KeySafeLinkedDeletion: "true default", config.KeySafeGitHubDeletion: "true default",
	}, sources(l.DeletionSettings()))

	require.NoError(t, l.OverrideSwitch(ctx, user, linked(l), bptr(false)))
	assert.False(t, l.Current().SafeLinkedDeletion())
	assert.True(t, l.Current().SafeGitHubDeletion())
	assert.Equal(t, "false override", sources(l.DeletionSettings())[config.KeySafeLinkedDeletion])
	assert.False(t, f.load().Current().SafeLinkedDeletion(), "kept in state.db")

	_, err := l.Reload(ctx, user, f.parse(file+"ticketing: {safe_linked_ticket_deletion: true, safe_github_backed_ticket_deletion: false}\n"), accept)
	require.NoError(t, err)
	assert.False(t, l.Current().SafeLinkedDeletion(), "the override stands over the reload")
	assert.False(t, l.Current().SafeGitHubDeletion(), "the reload applied")

	require.NoError(t, l.OverrideSwitch(ctx, user, linked(l), nil))
	assert.True(t, l.Current().SafeLinkedDeletion(), "put back to the reloaded file's")
	assert.Equal(t, "true file", sources(l.DeletionSettings())[config.KeySafeLinkedDeletion])
	assert.Equal(t, []api.SettingChangedPayload{
		{By: "user", Key: config.KeySafeLinkedDeletion, Old: true, New: false, Source: "override"},
		{By: "user", Key: config.KeySafeLinkedDeletion, Old: false, New: true, Source: "file"},
	}, events[api.SettingChangedPayload](f, api.EventSettingChanged))
}

func TestTheWorkflowDefaultIsASwitchKeptInState(t *testing.T) {
	t.Parallel()
	f := newFixture(t, file)
	l := f.load()
	ctx := context.Background()
	seen := l.WorkflowDefault()
	assert.Equal(t, "false", seen.Value)
	require.NoError(t, l.OverrideSwitch(ctx, user, &seen, bptr(true)))
	assert.True(t, l.Current().Workflow.Enabled)
	assert.Equal(t, config.Override, l.WorkflowDefault().Source)
	assert.True(t, f.load().Current().Workflow.Enabled, "kept in state.db")

	_, err := l.Reload(ctx, user, f.parse(file+"workflow: {enabled: false}\n"), accept)
	require.NoError(t, err)
	assert.True(t, l.Current().Workflow.Enabled, "the override stands over the reload")

	expected := l.WorkflowDefault()
	require.NoError(t, l.OverrideSwitch(ctx, user, &expected, nil))
	assert.False(t, l.Current().Workflow.Enabled)
	assert.Equal(t, config.FromFile, l.WorkflowDefault().Source)
}

func TestOnlyTheUserMayOverrideASwitch(t *testing.T) {
	t.Parallel()
	f := newFixture(t, file)
	l := f.load()
	agent := ident.AgentPrincipal("a-1", "7")
	err := l.OverrideSwitch(context.Background(), agent, linked(l), bptr(false))
	require.ErrorIs(t, err, tickets.ErrUserOnly)
	assert.True(t, l.Current().SafeLinkedDeletion())
	assert.Empty(t, events[api.SettingChangedPayload](f, api.EventSettingChanged))
}

func TestASwitchOverrideIsRefusedWhenStaleOrNotASwitch(t *testing.T) {
	t.Parallel()
	f := newFixture(t, file)
	l := f.load()
	ctx := context.Background()
	seen := linked(l)
	require.NoError(t, l.OverrideSwitch(ctx, user, seen, bptr(false)))
	require.ErrorIs(t, l.OverrideSwitch(ctx, user, seen, bptr(false)), state.ErrConflict, "it changed since")
	require.ErrorIs(t, l.OverrideSwitch(ctx, user, &config.Setting{Key: config.KeyMaxActive, Value: "2", Source: config.FromFile}, bptr(false)),
		config.ErrInvalidSwitchOverride)
	// Putting back what isn't overridden changes nothing, so records nothing.
	require.NoError(t, l.OverrideSwitch(ctx, user, linked(l), nil))
	require.NoError(t, l.OverrideSwitch(ctx, user, linked(l), nil))
	assert.Len(t, events[api.SettingChangedPayload](f, api.EventSettingChanged), 2)
}

func TestSwitchesNeedSomewhereToBeKept(t *testing.T) {
	t.Parallel()
	f := newFixture(t, file)
	l, err := liveconfig.Load(context.Background(), &liveconfig.Options{
		Config: f.cfg, Concurrency: f.state.Concurrency, Defaults: f.state.Settings, Events: f.state.Events, Logger: slog.New(slog.DiscardHandler),
	})
	require.NoError(t, err)
	require.ErrorIs(t, l.OverrideSwitch(context.Background(), user, linked(l), bptr(false)), config.ErrInvalidSwitchOverride)
}

// A later slop-bot's override left in state.db is ignored, and doesn't stop
// the user changing the settings this one has.
func TestAnUnknownStoredSwitchIsIgnored(t *testing.T) {
	t.Parallel()
	f := newFixture(t, file)
	ctx := context.Background()
	keep := func(_, _ map[string]bool) ([]*state.NewEvent, error) { return nil, nil }
	for key, v := range map[string]bool{"ticketing.from_a_later_slop_bot": false, config.KeySafeGitHubDeletion: false} {
		_, err := f.state.Settings.ChangeSwitch(ctx, &state.SwitchChange{Key: key, Value: bptr(v), Check: keep})
		require.NoError(t, err)
	}
	l := f.load()
	assert.False(t, l.Current().SafeGitHubDeletion(), "the known override applies")
	assert.Equal(t, "true default", sources(l.DeletionSettings())[config.KeySafeLinkedDeletion])

	require.NoError(t, l.OverrideSwitch(ctx, user, linked(l), bptr(false)))
	assert.False(t, l.Current().SafeLinkedDeletion())
	require.NoError(t, l.OverrideSwitch(ctx, user, linked(l), nil))
	assert.True(t, l.Current().SafeLinkedDeletion())
}

// switchStore fails as a test sets it to; it decides nothing else.
type switchStore struct{ read, change error }

func (s *switchStore) SwitchOverrides(context.Context) (map[string]bool, error) { return nil, s.read }

func (s *switchStore) ChangeSwitch(context.Context, *state.SwitchChange) (map[string]bool, error) {
	return nil, s.change
}

func TestAFailedSwitchStoreIsReportedAndChangesNothing(t *testing.T) {
	t.Parallel()
	f := newFixture(t, file)
	opts := func(s *switchStore) *liveconfig.Options {
		return &liveconfig.Options{Config: f.cfg, Concurrency: f.state.Concurrency, Defaults: f.state.Settings, Switches: s,
			Events: f.state.Events, Logger: slog.New(slog.DiscardHandler)}
	}
	unreadable := errors.New("unreadable")
	_, err := liveconfig.Load(context.Background(), opts(&switchStore{read: unreadable}))
	require.ErrorIs(t, err, unreadable)

	unwritable := errors.New("unwritable")
	l, err := liveconfig.Load(context.Background(), opts(&switchStore{change: unwritable}))
	require.NoError(t, err)
	require.ErrorIs(t, l.OverrideSwitch(context.Background(), user, linked(l), bptr(false)), unwritable)
	assert.True(t, l.Current().SafeLinkedDeletion())
}
