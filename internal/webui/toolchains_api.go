package webui

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/ThinTake/sandboxd/internal/tools/shell"
)

// Toolchain install endpoints backing the Settings tab's install buttons.
// All three answer 503 when no shell tool group is wired in (the installer
// is code execution by another name, so it shares the shell group's gate).

type toolchainListResponse struct {
	Toolchains []shell.ToolchainStatus `json:"toolchains"`
	Installing bool                    `json:"installing"`
}

func (a *API) handleToolchainList(w http.ResponseWriter, _ *http.Request) {
	if a.toolchains == nil {
		writeError(w, http.StatusServiceUnavailable, "toolchain installs unavailable (shell tool group disabled)")
		return
	}
	writeJSON(w, http.StatusOK, toolchainListResponse{
		Toolchains: a.toolchains.ToolchainStatuses(),
		Installing: a.toolchains.IsInstallingToolchain(),
	})
}

const maxToolchainInstallBodyBytes = 1 << 20 // 1 MiB

func (a *API) handleToolchainInstall(w http.ResponseWriter, r *http.Request) {
	if a.toolchains == nil {
		writeError(w, http.StatusServiceUnavailable, "toolchain installs unavailable (shell tool group disabled)")
		return
	}
	// Optional JSON body {"version": "1.24.5"}; empty body = script default.
	var reqBody struct {
		Version string `json:"version"`
	}
	if r.Body != nil {
		if err := json.NewDecoder(io.LimitReader(r.Body, maxToolchainInstallBodyBytes)).Decode(&reqBody); err != nil && !errors.Is(err, io.EOF) {
			writeError(w, http.StatusBadRequest, "invalid request body: "+err.Error())
			return
		}
	}
	inst, err := a.toolchains.StartToolchainInstall(r.PathValue("name"), reqBody.Version)
	if err != nil {
		switch {
		case errors.Is(err, shell.ErrToolchainUnknown):
			writeError(w, http.StatusNotFound, err.Error())
		case errors.Is(err, shell.ErrToolchainVersionInvalid):
			writeError(w, http.StatusBadRequest, err.Error())
		case errors.Is(err, shell.ErrInstallInProgress):
			writeError(w, http.StatusConflict, err.Error())
		default:
			writeError(w, http.StatusInternalServerError, err.Error())
		}
		return
	}
	status := http.StatusAccepted
	if inst.Status == "already_installed" {
		status = http.StatusOK
	}
	writeJSON(w, status, inst)
}

func (a *API) handleToolchainUninstall(w http.ResponseWriter, r *http.Request) {
	if a.toolchains == nil {
		writeError(w, http.StatusServiceUnavailable, "toolchain installs unavailable (shell tool group disabled)")
		return
	}
	res, err := a.toolchains.UninstallToolchain(r.PathValue("name"))
	if err != nil {
		switch {
		case errors.Is(err, shell.ErrToolchainUnknown):
			writeError(w, http.StatusNotFound, err.Error())
		case errors.Is(err, shell.ErrToolchainNotManaged):
			writeError(w, http.StatusConflict, err.Error())
		case errors.Is(err, shell.ErrInstallInProgress):
			writeError(w, http.StatusConflict, err.Error())
		default:
			writeError(w, http.StatusInternalServerError, err.Error())
		}
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (a *API) handleToolchainJob(w http.ResponseWriter, r *http.Request) {
	if a.toolchains == nil {
		writeError(w, http.StatusServiceUnavailable, "toolchain installs unavailable (shell tool group disabled)")
		return
	}
	status, ok := a.toolchains.InstallJobStatus(r.PathValue("job_id"))
	if !ok {
		writeError(w, http.StatusNotFound, "unknown install job")
		return
	}
	writeJSON(w, http.StatusOK, status)
}
