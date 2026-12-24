package cli

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/api"
)

const fullRevision = "2ac26c1a684af0123456789abcdef0123456789"

func TestHealthShowsRevisionWhenSet(t *testing.T) {
	t.Parallel()
	var out strings.Builder
	require.NoError(t, writeHealth(&out, &api.Health{Version: "dev", Revision: fullRevision, PID: 42}, time.Time{}))
	assert.Contains(t, out.String(), "daemon dev running (pid 42)")
	assert.Contains(t, out.String(), "revision 2ac26c1a684a\n")
}

func TestHealthOmitsRevisionWhenUnknown(t *testing.T) {
	t.Parallel()
	var out strings.Builder
	require.NoError(t, writeHealth(&out, &api.Health{Version: "dev", PID: 42}, time.Time{}))
	assert.NotContains(t, out.String(), "revision")
	assert.NotContains(t, out.String(), "unknown")
}

func TestStatusShowsRevisionWhenSet(t *testing.T) {
	t.Parallel()
	var out strings.Builder
	require.NoError(t, writeStatus(&out, &api.Status{Revision: fullRevision}, time.Time{}, false))
	assert.Contains(t, out.String(), "revision 2ac26c1a684a\n")
}

func TestStatusOmitsRevisionWhenUnknown(t *testing.T) {
	t.Parallel()
	var out strings.Builder
	require.NoError(t, writeStatus(&out, &api.Status{}, time.Time{}, false))
	assert.NotContains(t, out.String(), "revision")
	assert.NotContains(t, out.String(), "unknown")
}

func TestShortRevision(t *testing.T) {
	t.Parallel()
	assert.Equal(t, "2ac26c1a684a", shortRevision(fullRevision))
	assert.Equal(t, "abc123", shortRevision("abc123"))
	assert.Equal(t, "", shortRevision(""))
}

func TestRevisionInJSONOnlyWhenPresent(t *testing.T) {
	t.Parallel()
	raw, err := json.Marshal(&api.Health{Version: "dev", Revision: fullRevision})
	require.NoError(t, err)
	assert.Contains(t, string(raw), `"revision":"`+fullRevision+`"`)

	raw, err = json.Marshal(&api.Health{Version: "dev"})
	require.NoError(t, err)
	assert.NotContains(t, string(raw), `"revision"`)

	raw, err = json.Marshal(&api.Status{Revision: fullRevision})
	require.NoError(t, err)
	assert.Contains(t, string(raw), `"revision":"`+fullRevision+`"`)

	raw, err = json.Marshal(&api.Status{})
	require.NoError(t, err)
	assert.NotContains(t, string(raw), `"revision"`)
}
