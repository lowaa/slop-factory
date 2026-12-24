package config

import (
	"fmt"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/harness/registry"
)

// docKeys reads docs/configuration.md's key table: each key's Default cell.
func docKeys(t *testing.T) map[string]string {
	t.Helper()
	raw, err := os.ReadFile("../../docs/configuration.md")
	require.NoError(t, err)
	out := map[string]string{}
	_, keys, ok := strings.Cut(string(raw), "\n## Keys\n")
	require.True(t, ok, "the docs have a Keys section")
	keys, _, _ = strings.Cut(keys, "\n#")
	for _, line := range strings.Split(keys, "\n") {
		cells := strings.Split(line, "|")
		if len(cells) < 5 || !strings.HasPrefix(strings.TrimSpace(cells[1]), "`") {
			continue
		}
		key := strings.Trim(strings.TrimSpace(cells[1]), "`")
		out[key] = strings.TrimSpace(cells[3])
	}
	return out
}

// The docs state the defaults the code applies: a default changed in one
// place and not the other fails here.
func TestTheDocsStateTheDefaults(t *testing.T) {
	t.Parallel()
	docs := docKeys(t)
	q := func(v any) string { return fmt.Sprintf("`%v`", v) }
	for key, want := range map[string]string{
		"workspace_dir":                           q(DefaultWorkspaceDir),
		"repos[].audit.max_paydown_tickets":       q((&Audit{}).Limit()),
		"default_harness":                         q(registry.Builtin.Default().Name),
		"ticketing.system":                        q(DefaultTicketing),
		"web.enabled":                             q(false),
		"web.kanban":                              q(true),
		"web.listen":                              q(DefaultWebListen),
		"log_level":                               q(DefaultLogLevel),
		"concurrency.max_active":                  q(DefaultMaxActive),
		"concurrency.urgent.max_active":           q(DefaultUrgentMaxActive),
		"concurrency.leads.max_active":            q(DefaultRoleMaxActive),
		"concurrency.devs.max_active":             q(DefaultRoleMaxActive),
		"concurrency.reviewers.max_active":        q(DefaultRoleMaxActive),
		"concurrency.background.max_weekly_usage": q(DefaultMaxWeeklyUsage),
		"concurrency.max_live":                    fmt.Sprintf("`%d * max_active`", DefaultLivePerActive),
		"autonomy.tickets_per_agent":              q(DefaultTicketsPerAgent),
		"agents.nudges":                           q(DefaultNudges),
		"agents.stall_after":                      q(ShortDuration(DefaultStallAfter)),
		"agents.ask_reminder_after":               q(ShortDuration(DefaultAskReminderAfter)),
		"agents.attach_lease":                     q(ShortDuration(DefaultAttachLease)),
		"agents.move_grace":                       q(ShortDuration(DefaultMoveGrace)),
		"retention.default":                       q(ShortDuration(DefaultRetention)),
		"retention.transcripts":                   q(ShortDuration(DefaultRetention)),
		"retention.events":                        q(ShortDuration(DefaultRetention)),
		"retention.state_changes":                 q(ShortDuration(DefaultRetention)),
		"retention.messages":                      q(ShortDuration(DefaultRetention)),
		"retention.agents":                        q(ShortDuration(DefaultRetention)),
		"harnesses.<name>.limit_threshold":        q(DefaultLimitThreshold),
	} {
		require.Contains(t, docs, key, "the key table lists %s", key)
		assert.Contains(t, docs[key], want, "%s's documented default", key)
	}
}

// Every key the loader accepts is in the docs' table, and the table lists
// nothing the loader would refuse.
func TestTheDocsListEveryKey(t *testing.T) {
	t.Parallel()
	docs := docKeys(t)
	keys := yamlKeys(reflect.TypeFor[Config](), "")
	for _, k := range keys {
		assert.Contains(t, docs, k, "docs/configuration.md lists %s", k)
	}
	for k := range docs {
		assert.Contains(t, keys, k, "docs/configuration.md lists %s, which the config has no key for", k)
	}
}

// yamlKeys walks a struct's yaml tags into dotted keys, as the docs write
// them: a map is <name>, a list's entries are [].
func yamlKeys(t reflect.Type, prefix string) []string {
	var out []string
	for f := range t.Fields() {
		name, _, _ := strings.Cut(f.Tag.Get("yaml"), ",")
		if name == "" || name == "-" {
			continue
		}
		key := prefix + name
		ft := f.Type
		for ft.Kind() == reflect.Pointer {
			ft = ft.Elem()
		}
		switch {
		case ft.Kind() == reflect.Map:
			elem := ft.Elem()
			for elem.Kind() == reflect.Pointer {
				elem = elem.Elem()
			}
			if elem.Kind() == reflect.Struct {
				out = append(out, yamlKeys(elem, key+".<name>.")...)
			} else {
				out = append(out, key)
			}
		case ft.Kind() == reflect.Slice && ft.Elem().Kind() == reflect.Struct:
			out = append(out, yamlKeys(ft.Elem(), key+"[].")...)
		case ft.Kind() == reflect.Struct && ft != reflect.TypeFor[Duration]():
			out = append(out, yamlKeys(ft, key+".")...)
		default:
			out = append(out, key)
		}
	}
	return out
}

// The reload section lists exactly the keys a reload applies.
func TestTheDocsListTheKeysAReloadApplies(t *testing.T) {
	t.Parallel()
	raw, err := os.ReadFile("../../docs/configuration.md")
	require.NoError(t, err)
	_, section, ok := strings.Cut(string(raw), "\n## Reloading without a restart\n")
	require.True(t, ok, "the docs have a Reloading section")
	section, _, _ = strings.Cut(section, "\n#")
	var listed []string
	for _, line := range strings.Split(section, "\n") {
		if cells := strings.Split(line, "|"); len(cells) > 2 && strings.HasPrefix(strings.TrimSpace(cells[1]), "`") {
			listed = append(listed, strings.Trim(strings.TrimSpace(cells[1]), "`"))
		}
	}
	assert.Equal(t, LiveKeys, listed)
}
