package webui

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/ThinTake/sandboxd/internal/terminal"
)

type createTerminalRequest struct {
	Title string `json:"title"`
	Cwd   string `json:"cwd"`
}

type renameTerminalRequest struct {
	Title string `json:"title"`
}

func (a *API) handleTerminalList(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"terminals": a.terminals.List()})
}

func (a *API) handleTerminalCreate(w http.ResponseWriter, r *http.Request) {
	var req createTerminalRequest
	if err := decodeOptionalJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body: "+err.Error())
		return
	}

	if strings.TrimSpace(req.Cwd) == "" {
		req.Cwd = a.activeGuard().Workspace()
	}
	session, err := a.terminals.Start(req.Title, req.Cwd)
	if err != nil {
		switch {
		case errors.Is(err, terminal.ErrTabLimit):
			writeError(w, http.StatusTooManyRequests, err.Error())
		case errors.Is(err, terminal.ErrInvalidCwd):
			writeError(w, http.StatusBadRequest, err.Error())
		default:
			writeError(w, http.StatusInternalServerError, err.Error())
		}
		return
	}
	writeJSON(w, http.StatusCreated, session.Info())
}

func (a *API) handleTerminalRename(w http.ResponseWriter, r *http.Request) {
	var req renameTerminalRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body: "+err.Error())
		return
	}
	info, err := a.terminals.Rename(r.PathValue("id"), req.Title)
	if err != nil {
		if errors.Is(err, terminal.ErrNotFound) {
			writeError(w, http.StatusNotFound, err.Error())
			return
		}
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, info)
}

func (a *API) handleTerminalDelete(w http.ResponseWriter, r *http.Request) {
	if err := a.terminals.Delete(r.PathValue("id")); err != nil {
		if errors.Is(err, terminal.ErrNotFound) {
			writeError(w, http.StatusNotFound, err.Error())
			return
		}
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func decodeJSON(r *http.Request, dst any) error {
	return json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(dst)
}

// decodeOptionalJSON accepts an empty body as an empty request object.
func decodeOptionalJSON(r *http.Request, dst any) error {
	if r.Body == nil {
		return nil
	}
	err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(dst)
	if errors.Is(err, io.EOF) {
		return nil
	}
	return err
}
