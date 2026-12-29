package cli

import (
	"encoding/json"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/api"
)

// watchGolden is one event of each type, as `watch` renders it. The golden
// (testdata/watch.golden) is rewritten with `go test ./internal/cli -run
// WatchGolden -update`; the unknown type stands for a newer daemon's.
var watchGolden = []struct {
	typ     api.EventType
	payload string
}{
	{api.EventWatchStarted, `{"state":"working"}`},
	{api.EventSpawned, `{"driver":"stream-json","harness":"claude-code"}`},
	{api.EventResumed, `{"adopted":true}`},
	{api.EventState, `{"from":"idle","to":"working","reason":"a message"}`},
	{api.EventDelivered, `{"count":2,"path":"/run/slop-bot/inbox/t1-aaaaaa.md"}`},
	{api.EventQueued, `{"to":"t1-aaaaaa","from":"user"}`},
	{api.EventNudged, `{"nudge":2}`},
	{api.EventUserTold, `{"body":"the tests pass\nand the lint is clean\n"}`},
	{api.EventAsked, `{"question":"Which branch?"}`},
	{api.EventFinished, `{"reason":"done"}`},
	{api.EventReleased, `{"reason":"its harness died 4 times in a row"}`},
	{api.EventSpawnFailed, `{"error":"claude: not found"}`},
	{api.EventMisconfigure, `{"error":"no repo for label x"}`},
	{api.EventHeld, `{"harness":"claude-code","until":"2026-11-28T14:30:00Z"}`},
	{api.EventUnassigned, `{}`},
	{api.EventUnassigned, `{"assignee":"grace"}`},
	{api.EventReassigned, `{"assignee":"ada"}`},
	{api.EventMoved, `{"from":"claude-code","to":"codex","why":"claude-code was held by its plan limit for 30m"}`},
	{api.EventMovedOffHost, `{"pushed":[{"repo":"app","branch":"slop-bot/t1/work"}]}`},
	{api.EventStaysOnHost, `{"why":"only this host has some of ticket 1's work"}`},
	{api.EventSyncFailed, `{"error":"ticket backend: 503","retry_in":"30s"}`},
	{api.EventRetained, ``},
	{api.EventParked, `{"state":"idle"}`},
	{api.EventParkRefused, ``},
	{api.EventAskReminded, `{"ask":7}`},
	{api.EventMergeAuthorised, ``},
	{api.EventConcurrencyChanged, `{"by":"user","key":"concurrency.max_active","old":4,"new":2,"source":"override"}`},
	{api.EventDefaultHarnessChanged, `{"by":"user","old":"claude-code","new":"codex","source":"override"}`},
	{api.EventSettingChanged, `{"by":"user","key":"ticketing.safe_linked_ticket_deletion","old":true,"new":false,"source":"override"}`},
	{api.EventHostCordoned, `{}`},
	{api.EventHostDraining, `{}`},
	{api.EventHostDraining, `{"deadline":"2026-11-28T14:30:00Z"}`},
	{api.EventHostDrained, `{}`},
	{api.EventHostUncordoned, `{}`},
	{api.EventConfigReloaded, `{"by":"user","applied":["harnesses.codex added","default_harness claude-code → codex"],"pending":["log_level"]}`},
	{api.EventConfigReloaded, `{"by":"user","applied":[]}`},
	{api.EventMergeRefused, `{"kind":"unreviewed","detail":"no approving review on the head"}`},
	{api.EventAttaching, `{"holder":"ada","now":true}`},
	{api.EventAttached, `{"holder":"ada","now":false}`},
	{"agent.attached", `{"holder":"ada","released":true}`},
	{api.EventReattached, `{"holder":"ada"}`},
	{api.EventHandedBack, `{"outcome":"resumed","why":"the session ended"}`},
	{"agent.handed_back", `{"conversation_was":"c1","outcome":"finished","why":"done"}`},
	{api.EventTUILaunched, `{"pid":4242}`},
	{api.EventJoinedExit, `{"exit":3}`},
	{api.EventTurnStarted, ``},
	{api.EventTurnEnded, `{"outcome":"completed"}`},
	{api.EventToolStarted, `{"tool":"Bash"}`},
	{api.EventToolEnded, `{"tool":"Bash"}`},
	{api.EventText, `{"text":"one\ntwo\n","truncated":7}`},
	{api.EventUsage, `{"input_tokens":3,"output_tokens":4}`},
	{api.EventLimit, `{"used_percent":42,"window":"5h","resets_at":"2026-11-28T14:30:00Z"}`},
	{api.EventReconnecting, `{"text":"Reconnecting... 2/5"}`},
	{api.EventWarning, `{"text":"the driver looks wrong"}`},
	{api.EventPermissionAsked, `{"tool":"Bash"}`},
	{api.EventPermissionClosed, `{"text":"denied by the user: not that one"}`},
	{api.EventTicketCreated, `{"kind":"created","by":{"kind":"user"}}`},
	{api.EventTicketUpdated, `{"kind":"updated","by":{"kind":"agent","agent":"t1-aaaaaa","ticket":"T-1"}}`},
	{api.EventTicketAssigned, `{"kind":"assigned","by":{"kind":"user"}}`},
	{api.EventTicketCommented, `{"kind":"commented","by":{"kind":"user"}}`},
	{api.EventTicketBlockersChanged, `{"kind":"blockers_changed","by":{"kind":"agent","agent":"t1-aaaaaa","ticket":"T-1"}}`},
	{api.EventTicketUnblocked, `{"kind":"unblocked","by":{"kind":"agent","agent":"t1-aaaaaa","ticket":"T-1"}}`},
	{"agent.from_the_future", `{"a":1,  "b":["x"]}`},
}

var eventTypeConst = regexp.MustCompile(`EventType\s*=\s*(harnessPrefix\s*\+\s*)?"([^"]+)"`)

// Every event type the api declares is in the table, so a new one can't be
// added without seeing how `watch` renders it.
func TestWatchGoldenCoversEveryEventType(t *testing.T) {
	t.Parallel()
	src, err := os.ReadFile("../api/events.go") // #nosec G304 -- the repo's own source
	require.NoError(t, err)
	have := map[api.EventType]bool{}
	for _, c := range watchGolden {
		have[c.typ] = true
	}
	found := 0
	for _, m := range eventTypeConst.FindAllStringSubmatch(string(src), -1) {
		typ := api.EventType(m[2])
		if m[1] != "" {
			typ = api.EventType("harness." + m[2])
		}
		found++
		assert.True(t, have[typ], "%s has no case in watchGolden", typ)
	}
	assert.Greater(t, found, 30, "the declarations were found")
}

func TestWatchGolden(t *testing.T) {
	t.Parallel()
	zone := time.UTC
	at := time.Date(2026, 11, 28, 9, 30, 5, 0, time.UTC)
	var out strings.Builder
	for i, c := range watchGolden {
		ev := &api.Event{Seq: int64(i + 1), At: at, Type: c.typ, Agent: "t1-aaaaaa", Ticket: "T-1"}
		if c.payload != "" {
			ev.Payload = json.RawMessage(c.payload)
		}
		out.WriteString(describe(ev, zone))
	}
	golden(t, "watch", out.String())
}
