package daemon

import (
	"encoding/json"
	"net/http"
	"slices"
	"strconv"

	"github.com/lowaa/slop-factory/slop-bot/internal/api"
)

// serveActivity serves the kanban Activity panel after serveWebAPI has
// checked the web token and set the principal. It is mounted under
// /kanban/v1/activity by the legacy web handler.
func (d *Daemon) serveActivity(rw http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeWebError(rw, http.StatusMethodNotAllowed, "method_not_allowed", "use GET")
		return
	}
	limit := 150
	if v := r.URL.Query().Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 {
			writeWebError(rw, http.StatusBadRequest, "bad_request", "limit must be a positive count")
			return
		}
		limit = min(n, 500)
	}
	evs, err := d.state.Events.Recent(r.Context(), limit, activityTypes...)
	if err != nil {
		writeWebError(rw, http.StatusInternalServerError, "internal", "could not read recent events")
		return
	}
	out := make([]api.Event, 0, len(evs))
	for i := range slices.Backward(evs) {
		out = append(out, *apiEvent(&evs[i]))
	}
	rw.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(rw).Encode(out)
}
