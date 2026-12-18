package webui

import (
	"encoding/json"
	"io"
	"net/http"
	"os"

	"github.com/ThinTake/sandboxd/internal/agentenv"
)

// Shell PATH settings endpoints (see internal/agentenv for the store
// contract):
//
//	GET /api/v1/settings/shell-path
//	    -> 200 {"extra_path_dirs":[…], "effective_path":"…", "persistent":bool}
//	PUT /api/v1/settings/shell-path  {"extra_path_dirs":[…]}
//	    -> 200 (same shape, after validation + persistence)
//
// The extra directories are prepended to PATH for every process sandboxd
// spawns for the agent (shell tool, code_run, new terminals). Changes
// apply to the next spawned command/session immediately; already-running
// shells keep the environment they started with. Both routes sit behind
// the same `protect` (RequireAuth) wrapper as every other web UI route.
// When the API was built without a path store they answer 503.

const maxShellPathSettingsBody = 64 << 10 // 64 KiB

type shellPathSettingsResponse struct {
	ExtraPathDirs []string `json:"extra_path_dirs"`
	EffectivePath string   `json:"effective_path"`
	Persistent    bool     `json:"persistent"`
}

type shellPathSettingsRequest struct {
	ExtraPathDirs []string `json:"extra_path_dirs"`
}

func (a *API) shellPathSettings() shellPathSettingsResponse {
	dirs := a.pathStore.Dirs()
	if dirs == nil {
		dirs = []string{}
	}
	return shellPathSettingsResponse{
		ExtraPathDirs: dirs,
		EffectivePath: agentenv.EffectivePath(dirs, os.Getenv("PATH")),
		Persistent:    a.pathStore.PersistPath() != "",
	}
}

func (a *API) handleShellPathGet(w http.ResponseWriter, _ *http.Request) {
	if a.pathStore == nil {
		writeError(w, http.StatusServiceUnavailable, "shell PATH settings are unavailable")
		return
	}
	writeJSON(w, http.StatusOK, a.shellPathSettings())
}

func (a *API) handleShellPathPut(w http.ResponseWriter, r *http.Request) {
	if a.pathStore == nil {
		writeError(w, http.StatusServiceUnavailable, "shell PATH settings are unavailable")
		return
	}
	defer r.Body.Close()
	body, err := io.ReadAll(io.LimitReader(r.Body, maxShellPathSettingsBody+1))
	if err != nil {
		writeError(w, http.StatusBadRequest, "read request body: "+err.Error())
		return
	}
	if len(body) > maxShellPathSettingsBody {
		writeError(w, http.StatusBadRequest, "request body too large")
		return
	}
	var req shellPathSettingsRequest
	if err := json.Unmarshal(body, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body: "+err.Error())
		return
	}
	if _, err := a.pathStore.Set(req.ExtraPathDirs); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, a.shellPathSettings())
}
