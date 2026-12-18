package webui

import (
	"net/http"
	"strconv"

	"github.com/ThinTake/sandboxd/internal/activity"
)

// Activity endpoints (see internal/activity for the event contract):
//
//	GET    /api/v1/activity?since=<seq>&limit=<n>
//	       -> 200 {"events":[…], "latest_seq":N}
//	DELETE /api/v1/activity
//	       -> 200 {"cleared":true}
//
// Both sit behind the same `protect` (RequireAuth) wrapper as every other
// web UI route. When the API was built without an activity store they
// answer 503 instead of failing other routes; production wiring always
// supplies a store (shared with the MCP middleware in cmd/sandboxd).

const (
	defaultActivityLimit = 200
	maxActivityLimit     = 500
)

func (a *API) handleActivityList(w http.ResponseWriter, r *http.Request) {
	if a.activity == nil {
		writeError(w, http.StatusServiceUnavailable, "activity monitoring is unavailable")
		return
	}
	query := r.URL.Query()
	var since uint64
	if raw := query.Get("since"); raw != "" {
		value, err := strconv.ParseUint(raw, 10, 64)
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid since parameter")
			return
		}
		since = value
	}
	limit := defaultActivityLimit
	if raw := query.Get("limit"); raw != "" {
		value, err := strconv.Atoi(raw)
		if err != nil || value < 1 {
			writeError(w, http.StatusBadRequest, "invalid limit parameter")
			return
		}
		limit = value
		if limit > maxActivityLimit {
			limit = maxActivityLimit
		}
	}
	events := a.activity.List(since, limit)
	if events == nil {
		events = []activity.Event{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"events":     events,
		"latest_seq": a.activity.LatestSeq(),
	})
}

func (a *API) handleActivityClear(w http.ResponseWriter, _ *http.Request) {
	if a.activity == nil {
		writeError(w, http.StatusServiceUnavailable, "activity monitoring is unavailable")
		return
	}
	a.activity.Clear()
	writeJSON(w, http.StatusOK, map[string]any{"cleared": true})
}
