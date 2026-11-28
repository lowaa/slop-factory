package api_test

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/api"
)

// The payloads replaced maps, and events already logged were written from
// them: what the structs write is what the maps wrote, byte for byte.
func TestEventPayloadsKeepTheirWireFormat(t *testing.T) {
	t.Parallel()
	until := time.Date(2026, 11, 28, 14, 30, 0, 0, time.UTC)
	for name, tc := range map[string]struct{ got, was any }{
		"spawned":   {&api.SpawnedPayload{Harness: "h", Driver: "d"}, map[string]string{"harness": "h", "driver": "d"}},
		"resumed":   {&api.ResumedPayload{Adopted: true}, map[string]bool{"adopted": true}},
		"delivered": {&api.DeliveredPayload{Count: 2, Path: "/p"}, map[string]any{"count": 2, "path": "/p"}},
		"nudged":    {&api.NudgedPayload{Nudge: 2}, map[string]int{"nudge": 2}},
		"ended":     {&api.EndedPayload{Reason: "r"}, map[string]string{"reason": "r"}},
		"error":     {&api.ErrorPayload{Error: "e"}, map[string]string{"error": "e"}},
		"held":      {&api.HeldPayload{Harness: "h", Until: until}, map[string]any{"harness": "h", "until": until}},
		"parked":    {&api.ParkedPayload{State: "idle"}, map[string]string{"state": "idle"}},
		"reminded":  {&api.AskRemindedPayload{Ask: 7}, map[string]int64{"ask": 7}},
		"attaching": {&api.AttachPayload{Holder: "ada", Now: false}, map[string]any{"holder": "ada", "now": false}},
		"released":  {&api.AttachReleasedPayload{Holder: "ada", Released: true}, map[string]any{"holder": "ada", "released": true}},
		"reattach":  {&api.ReattachedPayload{Holder: "ada"}, map[string]string{"holder": "ada"}},
		"handed":    {&api.HandedBackPayload{Why: "w", Outcome: "o"}, map[string]string{"why": "w", "outcome": "o"}},
		"handed id": {&api.HandedBackPayload{Why: "w", Outcome: "o", ConversationWas: "c"}, map[string]string{"why": "w", "outcome": "o", "conversation_was": "c"}},
		"exit":      {&api.JoinedExitPayload{Exit: 3}, map[string]int{"exit": 3}},
		"sync":      {&api.SyncFailedPayload{Error: "e", RetryIn: "30s"}, map[string]string{"error": "e", "retry_in": "30s"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			got, err := json.Marshal(tc.got)
			require.NoError(t, err)
			was, err := json.Marshal(tc.was)
			require.NoError(t, err)
			assert.Equal(t, string(was), string(got))
		})
	}
}
