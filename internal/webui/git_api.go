package webui

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const (
	gitLocalTimeout   = 30 * time.Second
	gitNetworkTimeout = 2 * time.Minute
)

type gitStatusResponse struct {
	IsRepo     bool            `json:"is_repo"`
	Branch     string          `json:"branch"`
	OID        string          `json:"oid"`
	Upstream   string          `json:"upstream"`
	Ahead      int             `json:"ahead"`
	Behind     int             `json:"behind"`
	Files      []gitFileStatus `json:"files"`
	Ignored    []string        `json:"ignored"`
	Submodules []string        `json:"submodules"`
}

type gitFileStatus struct {
	Path           string `json:"path"`
	OrigPath       string `json:"orig_path,omitempty"`
	IndexStatus    string `json:"index_status"`
	WorktreeStatus string `json:"worktree_status"`
	Staged         bool   `json:"staged"`
	Unstaged       bool   `json:"unstaged"`
	Conflict       bool   `json:"conflict,omitempty"`
}

type gitDiffResponse struct {
	Path     string `json:"path"`
	OrigPath string `json:"orig_path,omitempty"`
	Staged   bool   `json:"staged"`
	Commit   string `json:"commit,omitempty"`
	Binary   bool   `json:"binary"`
	Original string `json:"original"`
	Modified string `json:"modified"`
}

type gitCommitSummary struct {
	OID         string `json:"oid"`
	ShortOID    string `json:"short_oid"`
	Subject     string `json:"subject"`
	AuthorName  string `json:"author_name"`
	AuthorEmail string `json:"author_email"`
	AuthorDate  string `json:"author_date"`
}

type gitCommitListResponse struct {
	Commits []gitCommitSummary `json:"commits"`
	HasMore bool               `json:"has_more"`
}

type gitCommitChange struct {
	Path     string `json:"path"`
	OrigPath string `json:"orig_path,omitempty"`
	Status   string `json:"status"`
}

type gitCommitDetailResponse struct {
	OID   string            `json:"oid"`
	Files []gitCommitChange `json:"files"`
}

type gitPathsRequest struct {
	Paths []string `json:"paths"`
}

type gitCommitRequest struct {
	Message string `json:"message"`
}

func (a *API) runGit(ctx context.Context, timeout time.Duration, args ...string) (string, string, error) {
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(runCtx, "git", args...)
	cmd.Dir = a.activeGuard().Workspace()
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	return stdout.String(), stderr.String(), err
}

func gitFailureMessage(err error, stderr, stdout string) string {
	msg := strings.TrimSpace(stderr)
	if msg == "" {
		msg = strings.TrimSpace(stdout)
	}
	if msg == "" && err != nil {
		msg = err.Error()
	}
	return msg
}

func writeGitError(w http.ResponseWriter, action string, err error, stderr, stdout string) {
	if errors.Is(err, exec.ErrNotFound) {
		writeError(w, http.StatusServiceUnavailable, "git is not installed in this environment")
		return
	}
	writeError(w, http.StatusBadRequest, action+": "+gitFailureMessage(err, stderr, stdout))
}

func (a *API) gitIsRepo(ctx context.Context) (bool, error) {
	stdout, stderr, err := a.runGit(ctx, gitLocalTimeout, "rev-parse", "--is-inside-work-tree")
	if err != nil {
		if strings.Contains(strings.ToLower(stderr), "not a git repository") {
			return false, nil
		}
		if errors.Is(err, exec.ErrNotFound) {
			return false, err
		}
		return false, fmt.Errorf("%s", gitFailureMessage(err, stderr, stdout))
	}
	return strings.TrimSpace(stdout) == "true", nil
}

func (a *API) requireGitRepo(w http.ResponseWriter, r *http.Request) bool {
	ok, err := a.gitIsRepo(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return false
	}
	if !ok {
		writeError(w, http.StatusBadRequest, "workspace is not a git repository")
		return false
	}
	return true
}

func (a *API) gitStatus(ctx context.Context) (gitStatusResponse, error) {
	result := gitStatusResponse{
		Files:      []gitFileStatus{},
		Ignored:    []string{},
		Submodules: []string{},
	}
	ok, err := a.gitIsRepo(ctx)
	if err != nil {
		return result, err
	}
	if !ok {
		return result, nil
	}
	result.IsRepo = true
	stdout, stderr, err := a.runGit(ctx, gitLocalTimeout,
		"status", "--porcelain=v2", "--branch", "-z", "--untracked-files=all", "--ignored=matching")
	if err != nil {
		return result, fmt.Errorf("%s", gitFailureMessage(err, stderr, stdout))
	}

	tokens := strings.Split(stdout, "\x00")
	for i := 0; i < len(tokens); i++ {
		token := tokens[i]
		if token == "" {
			continue
		}
		switch {
		case strings.HasPrefix(token, "# "):
			fields := strings.Fields(token)
			if len(fields) < 3 {
				continue
			}
			switch fields[1] {
			case "branch.oid":
				if fields[2] != "(initial)" {
					result.OID = fields[2]
				}
			case "branch.head":
				result.Branch = fields[2]
			case "branch.upstream":
				result.Upstream = fields[2]
			case "branch.ab":
				for _, field := range fields[2:] {
					if strings.HasPrefix(field, "+") {
						result.Ahead, _ = strconv.Atoi(strings.TrimPrefix(field, "+"))
					} else if strings.HasPrefix(field, "-") {
						result.Behind, _ = strconv.Atoi(strings.TrimPrefix(field, "-"))
					}
				}
			}
		case strings.HasPrefix(token, "1 "):
			fields := strings.SplitN(token, " ", 9)
			if len(fields) < 9 {
				continue
			}
			result.Files = append(result.Files, gitFileFromXY(fields[1], fields[8], ""))
		case strings.HasPrefix(token, "2 "):
			fields := strings.SplitN(token, " ", 10)
			if len(fields) < 10 {
				continue
			}
			origPath := ""
			if i+1 < len(tokens) {
				i++
				origPath = tokens[i]
			}
			result.Files = append(result.Files, gitFileFromXY(fields[1], fields[9], origPath))
		case strings.HasPrefix(token, "u "):
			fields := strings.SplitN(token, " ", 11)
			if len(fields) < 11 || len(fields[1]) < 2 {
				continue
			}
			result.Files = append(result.Files, gitFileStatus{
				Path:           fields[10],
				IndexStatus:    fields[1][:1],
				WorktreeStatus: fields[1][1:2],
				Unstaged:       true,
				Conflict:       true,
			})
		case strings.HasPrefix(token, "? "):
			result.Files = append(result.Files, gitFileStatus{
				Path:           strings.TrimPrefix(token, "? "),
				IndexStatus:    ".",
				WorktreeStatus: "?",
				Unstaged:       true,
			})
		case strings.HasPrefix(token, "! "):
			ignoredPath := strings.TrimSuffix(strings.TrimPrefix(token, "! "), "/")
			if ignoredPath != "" {
				result.Ignored = append(result.Ignored, ignoredPath)
			}
		}
	}
	submodules, err := a.gitSubmodules(ctx)
	if err != nil {
		return result, err
	}
	result.Submodules = submodules
	return result, nil
}

// gitSubmodules lists gitlink paths from the index, relative to the workspace.
func (a *API) gitSubmodules(ctx context.Context) ([]string, error) {
	stdout, stderr, err := a.runGit(ctx, gitLocalTimeout, "ls-files", "--stage", "-z")
	if err != nil {
		return nil, fmt.Errorf("%s", gitFailureMessage(err, stderr, stdout))
	}
	submodules := make([]string, 0)
	for _, record := range strings.Split(stdout, "\x00") {
		meta, filePath, ok := strings.Cut(record, "\t")
		if !ok || filePath == "" {
			continue
		}
		fields := strings.Fields(meta)
		if len(fields) >= 3 && fields[0] == "160000" {
			submodules = append(submodules, filePath)
		}
	}
	return submodules, nil
}

func gitFileFromXY(xy, filePath, origPath string) gitFileStatus {
	indexStatus := "."
	worktreeStatus := "."
	if len(xy) >= 2 {
		indexStatus = xy[:1]
		worktreeStatus = xy[1:2]
	}
	return gitFileStatus{
		Path:           filePath,
		OrigPath:       origPath,
		IndexStatus:    indexStatus,
		WorktreeStatus: worktreeStatus,
		Staged:         indexStatus != ".",
		Unstaged:       worktreeStatus != ".",
	}
}

func (a *API) handleGitStatus(w http.ResponseWriter, r *http.Request) {
	status, err := a.gitStatus(r.Context())
	if err != nil {
		if errors.Is(err, exec.ErrNotFound) {
			writeError(w, http.StatusServiceUnavailable, "git is not installed in this environment")
			return
		}
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, status)
}

func normalizeGitPath(raw string) (string, error) {
	if raw == "" || strings.ContainsRune(raw, '\x00') {
		return "", errors.New("invalid empty git path")
	}
	slashed := strings.ReplaceAll(raw, "\\", "/")
	if strings.HasPrefix(slashed, "/") || filepath.IsAbs(raw) || (len(slashed) >= 2 && slashed[1] == ':') {
		return "", fmt.Errorf("path %q must be repository-relative", raw)
	}
	cleaned := path.Clean(slashed)
	if cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "../") {
		return "", fmt.Errorf("path %q escapes the repository", raw)
	}
	return cleaned, nil
}

func decodeGitPaths(r *http.Request) ([]string, error) {
	var req gitPathsRequest
	if err := decodeJSON(r, &req); err != nil {
		return nil, fmt.Errorf("invalid JSON body: %w", err)
	}
	if len(req.Paths) == 0 {
		return nil, errors.New("paths is required")
	}
	seen := make(map[string]bool, len(req.Paths))
	paths := make([]string, 0, len(req.Paths))
	for _, raw := range req.Paths {
		cleaned, err := normalizeGitPath(raw)
		if err != nil {
			return nil, err
		}
		if !seen[cleaned] {
			seen[cleaned] = true
			paths = append(paths, cleaned)
		}
	}
	return paths, nil
}

// gitShow returns the contents of spec (for example "HEAD:path" or ":path").
// A missing object/path (unborn HEAD, staged new file, ...) yields "".
func (a *API) gitShow(ctx context.Context, spec string) string {
	stdout, _, err := a.runGit(ctx, gitLocalTimeout, "show", spec)
	if err != nil {
		return ""
	}
	return stdout
}

func validateGitCommitOID(raw string) (string, error) {
	oid := strings.ToLower(strings.TrimSpace(raw))
	if len(oid) < 7 || len(oid) > 64 {
		return "", errors.New("commit oid must be 7-64 hex characters")
	}
	for i := 0; i < len(oid); i++ {
		c := oid[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return "", errors.New("commit oid must be 7-64 hex characters")
		}
	}
	return oid, nil
}

func (a *API) resolveGitCommit(ctx context.Context, raw string) (string, error) {
	oid, err := validateGitCommitOID(raw)
	if err != nil {
		return "", err
	}
	stdout, _, err := a.runGit(ctx, gitLocalTimeout, "rev-parse", "--verify", "--quiet", oid+"^{commit}")
	if err != nil || strings.TrimSpace(stdout) == "" {
		return "", fmt.Errorf("unknown commit %q", raw)
	}
	return strings.TrimSpace(stdout), nil
}

func (a *API) gitFirstParent(ctx context.Context, oid string) (string, error) {
	stdout, stderr, err := a.runGit(ctx, gitLocalTimeout, "rev-list", "--parents", "-n", "1", oid)
	if err != nil {
		return "", fmt.Errorf("%s", gitFailureMessage(err, stderr, stdout))
	}
	fields := strings.Fields(stdout)
	if len(fields) < 2 {
		return "", nil
	}
	return fields[1], nil
}

func (a *API) gitCommitLog(ctx context.Context, skip, limit int) ([]gitCommitSummary, bool, error) {
	if _, _, err := a.runGit(ctx, gitLocalTimeout, "rev-parse", "--verify", "--quiet", "HEAD"); err != nil {
		return []gitCommitSummary{}, false, nil
	}
	stdout, stderr, err := a.runGit(ctx, gitLocalTimeout,
		"log",
		fmt.Sprintf("--skip=%d", skip),
		fmt.Sprintf("--max-count=%d", limit+1),
		"--format=%H%x1f%h%x1f%an%x1f%ae%x1f%aI%x1f%s",
		"HEAD", "--",
	)
	if err != nil {
		return nil, false, fmt.Errorf("%s", gitFailureMessage(err, stderr, stdout))
	}
	commits := make([]gitCommitSummary, 0)
	for _, line := range strings.Split(strings.TrimRight(stdout, "\r\n"), "\n") {
		if line == "" {
			continue
		}
		fields := strings.SplitN(strings.TrimSuffix(line, "\r"), "\x1f", 6)
		if len(fields) != 6 {
			continue
		}
		commits = append(commits, gitCommitSummary{
			OID:         fields[0],
			ShortOID:    fields[1],
			AuthorName:  fields[2],
			AuthorEmail: fields[3],
			AuthorDate:  fields[4],
			Subject:     fields[5],
		})
	}
	hasMore := len(commits) > limit
	if hasMore {
		commits = commits[:limit]
	}
	return commits, hasMore, nil
}

func (a *API) gitCommitChanges(ctx context.Context, oid string) ([]gitCommitChange, error) {
	parent, err := a.gitFirstParent(ctx, oid)
	if err != nil {
		return nil, err
	}
	args := []string{
		"diff-tree", "--no-commit-id", "--name-status", "-r", "-z",
		"-M", "--no-ext-diff",
	}
	if parent == "" {
		args = append(args, "--root", oid)
	} else {
		args = append(args, parent, oid)
	}
	stdout, stderr, err := a.runGit(ctx, gitLocalTimeout, args...)
	if err != nil {
		return nil, fmt.Errorf("%s", gitFailureMessage(err, stderr, stdout))
	}
	changes := make([]gitCommitChange, 0)
	tokens := strings.Split(stdout, "\x00")
	for i := 0; i < len(tokens); {
		statusToken := tokens[i]
		i++
		if statusToken == "" {
			continue
		}
		status := statusToken[:1]
		rawOrig := ""
		rawPath := ""
		if status == "R" || status == "C" {
			if i+1 >= len(tokens) {
				return nil, errors.New("malformed git diff-tree output")
			}
			rawOrig = tokens[i]
			rawPath = tokens[i+1]
			i += 2
		} else {
			if i >= len(tokens) {
				return nil, errors.New("malformed git diff-tree output")
			}
			rawPath = tokens[i]
			i++
		}
		filePath, err := normalizeGitPath(rawPath)
		if err != nil {
			return nil, err
		}
		origPath := ""
		if rawOrig != "" {
			origPath, err = normalizeGitPath(rawOrig)
			if err != nil {
				return nil, err
			}
		}
		changes = append(changes, gitCommitChange{
			Path:     filePath,
			OrigPath: origPath,
			Status:   status,
		})
	}
	return changes, nil
}

func parseGitHistoryInt(r *http.Request, name string, def, min, max int) (int, error) {
	raw := strings.TrimSpace(r.URL.Query().Get(name))
	if raw == "" {
		return def, nil
	}
	value, err := strconv.Atoi(raw)
	if err != nil || value < min || value > max {
		return 0, fmt.Errorf("%s must be between %d and %d", name, min, max)
	}
	return value, nil
}

func (a *API) handleGitCommits(w http.ResponseWriter, r *http.Request) {
	limit, err := parseGitHistoryInt(r, "limit", 20, 1, 100)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	skip, err := parseGitHistoryInt(r, "skip", 0, 0, 1_000_000)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if !a.requireGitRepo(w, r) {
		return
	}
	commits, hasMore, err := a.gitCommitLog(r.Context(), skip, limit)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, gitCommitListResponse{Commits: commits, HasMore: hasMore})
}

func (a *API) handleGitCommitDetail(w http.ResponseWriter, r *http.Request) {
	if !a.requireGitRepo(w, r) {
		return
	}
	oid, err := a.resolveGitCommit(r.Context(), r.PathValue("oid"))
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	files, err := a.gitCommitChanges(r.Context(), oid)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, gitCommitDetailResponse{OID: oid, Files: files})
}

func (a *API) handleGitDiff(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	relPath, err := normalizeGitPath(query.Get("path"))
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	origPath := ""
	if raw := query.Get("orig_path"); raw != "" {
		origPath, err = normalizeGitPath(raw)
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
	}
	if !a.requireGitRepo(w, r) {
		return
	}

	commitOID := ""
	if raw := strings.TrimSpace(query.Get("commit")); raw != "" {
		commitOID, err = a.resolveGitCommit(r.Context(), raw)
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
	}

	staged := commitOID == "" && truthy(query.Get("staged"))
	response := gitDiffResponse{Path: relPath, OrigPath: origPath, Staged: staged, Commit: commitOID}
	var original, modified string
	if commitOID != "" {
		parent, parentErr := a.gitFirstParent(r.Context(), commitOID)
		if parentErr != nil {
			writeError(w, http.StatusInternalServerError, parentErr.Error())
			return
		}
		oldSpec := relPath
		if origPath != "" {
			oldSpec = origPath
		}
		if parent != "" {
			original = a.gitShow(r.Context(), parent+":"+oldSpec)
		}
		modified = a.gitShow(r.Context(), commitOID+":"+relPath)
	} else if staged {
		oldSpec := relPath
		if origPath != "" {
			oldSpec = origPath
		}
		original = a.gitShow(r.Context(), "HEAD:"+oldSpec)
		modified = a.gitShow(r.Context(), ":"+relPath)
	} else {
		original = a.gitShow(r.Context(), ":"+relPath)
		abs, resolveErr := a.activeGuard().Resolve(filepath.FromSlash(relPath))
		if resolveErr != nil {
			writeError(w, http.StatusBadRequest, resolveErr.Error())
			return
		}
		info, statErr := os.Stat(abs)
		switch {
		case statErr == nil && info.IsDir():
			modified = ""
		case statErr == nil:
			if info.Size() > maxInlineFileBytes {
				writeError(w, http.StatusRequestEntityTooLarge, "file is too large to diff inline")
				return
			}
			data, readErr := os.ReadFile(abs)
			if readErr != nil {
				writeFileError(w, readErr)
				return
			}
			if isBinary(data) {
				response.Binary = true
			} else {
				modified = string(data)
			}
		case errors.Is(statErr, os.ErrNotExist):
			modified = ""
		default:
			writeFileError(w, statErr)
			return
		}
	}
	if !response.Binary && (isBinary([]byte(original)) || isBinary([]byte(modified))) {
		response.Binary = true
	}
	if !response.Binary {
		if len(original) > maxInlineFileBytes || len(modified) > maxInlineFileBytes {
			writeError(w, http.StatusRequestEntityTooLarge, "file is too large to diff inline")
			return
		}
		response.Original = original
		response.Modified = modified
	}
	writeJSON(w, http.StatusOK, response)
}

func (a *API) handleGitStage(w http.ResponseWriter, r *http.Request) {
	paths, err := decodeGitPaths(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if !a.requireGitRepo(w, r) {
		return
	}
	args := append([]string{"add", "-A", "--"}, paths...)
	stdout, stderr, err := a.runGit(r.Context(), gitLocalTimeout, args...)
	if err != nil {
		writeGitError(w, "stage failed", err, stderr, stdout)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (a *API) handleGitUnstage(w http.ResponseWriter, r *http.Request) {
	paths, err := decodeGitPaths(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if !a.requireGitRepo(w, r) {
		return
	}
	// A staged rename is two index changes (delete old, add new): unstage both.
	status, statusErr := a.gitStatus(r.Context())
	if statusErr != nil {
		writeError(w, http.StatusInternalServerError, statusErr.Error())
		return
	}
	origByPath := make(map[string]string, len(status.Files))
	for _, file := range status.Files {
		if file.OrigPath != "" {
			origByPath[file.Path] = file.OrigPath
		}
	}
	expanded := make([]string, 0, len(paths))
	seen := make(map[string]bool, len(paths))
	addPath := func(p string) {
		if !seen[p] {
			seen[p] = true
			expanded = append(expanded, p)
		}
	}
	for _, relPath := range paths {
		addPath(relPath)
		if orig := origByPath[relPath]; orig != "" {
			addPath(orig)
		}
	}
	// `git reset -- <paths>` also works on an unborn branch, unlike
	// `git restore --staged` which needs HEAD to resolve.
	args := append([]string{"reset", "-q", "--"}, expanded...)
	stdout, stderr, err := a.runGit(r.Context(), gitLocalTimeout, args...)
	if err != nil {
		writeGitError(w, "unstage failed", err, stderr, stdout)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (a *API) handleGitDiscard(w http.ResponseWriter, r *http.Request) {
	paths, err := decodeGitPaths(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if !a.requireGitRepo(w, r) {
		return
	}
	status, err := a.gitStatus(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	byPath := make(map[string]gitFileStatus, len(status.Files))
	for _, file := range status.Files {
		byPath[file.Path] = file
	}
	var tracked []string
	for _, relPath := range paths {
		file, known := byPath[relPath]
		if known && file.IndexStatus == "." && file.WorktreeStatus == "?" {
			abs, resolveErr := a.activeGuard().Resolve(filepath.FromSlash(relPath))
			if resolveErr != nil {
				writeError(w, http.StatusBadRequest, resolveErr.Error())
				return
			}
			if removeErr := os.Remove(abs); removeErr != nil && !errors.Is(removeErr, os.ErrNotExist) {
				writeFileError(w, removeErr)
				return
			}
			continue
		}
		tracked = append(tracked, relPath)
	}
	if len(tracked) > 0 {
		args := append([]string{"restore", "--worktree", "--"}, tracked...)
		stdout, stderr, err := a.runGit(r.Context(), gitLocalTimeout, args...)
		if err != nil {
			writeGitError(w, "discard failed", err, stderr, stdout)
			return
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (a *API) handleGitCommit(w http.ResponseWriter, r *http.Request) {
	var req gitCommitRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body: "+err.Error())
		return
	}
	message := strings.TrimSpace(req.Message)
	if message == "" {
		writeError(w, http.StatusBadRequest, "commit message is required")
		return
	}
	if !a.requireGitRepo(w, r) {
		return
	}
	stdout, stderr, err := a.runGit(r.Context(), gitLocalTimeout, "commit", "-m", message)
	if err != nil {
		writeGitError(w, "commit failed", err, stderr, stdout)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"output": strings.TrimSpace(stdout + stderr)})
}

func (a *API) handleGitPull(w http.ResponseWriter, r *http.Request) {
	if !a.requireGitRepo(w, r) {
		return
	}
	stdout, stderr, err := a.runGit(r.Context(), gitNetworkTimeout, "pull", "--no-edit")
	if err != nil {
		writeGitError(w, "pull failed", err, stderr, stdout)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"output": strings.TrimSpace(stdout + stderr)})
}

func (a *API) handleGitPush(w http.ResponseWriter, r *http.Request) {
	if !a.requireGitRepo(w, r) {
		return
	}
	stdout, stderr, err := a.runGit(r.Context(), gitNetworkTimeout, "push")
	if err != nil {
		writeGitError(w, "push failed", err, stderr, stdout)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"output": strings.TrimSpace(stdout + stderr)})
}
