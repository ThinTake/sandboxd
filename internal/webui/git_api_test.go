package webui

import (
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func runGitCmd(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return string(out)
}

func setupGitRepo(t *testing.T, dir string) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not available on this host")
	}
	runGitCmd(t, dir, "init", "-q")
	runGitCmd(t, dir, "config", "user.email", "test@example.com")
	runGitCmd(t, dir, "config", "user.name", "Test User")
	runGitCmd(t, dir, "config", "core.autocrlf", "false")
}

func (e *testEnv) gitStatus(t *testing.T) gitStatusResponse {
	t.Helper()
	resp := e.request(t, http.MethodGet, "/api/v1/git/status", nil, "", true)
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("GET /git/status status = %d: %s", resp.StatusCode, body)
	}
	return decodeResponse[gitStatusResponse](t, resp)
}

func (e *testEnv) gitDiff(t *testing.T, path string, staged bool) gitDiffResponse {
	t.Helper()
	url := "/api/v1/git/diff?path=" + path
	if staged {
		url += "&staged=1"
	}
	resp := e.request(t, http.MethodGet, url, nil, "", true)
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("GET %s status = %d: %s", url, resp.StatusCode, body)
	}
	return decodeResponse[gitDiffResponse](t, resp)
}

func findGitFile(files []gitFileStatus, path string) (gitFileStatus, bool) {
	for _, file := range files {
		if file.Path == path {
			return file, true
		}
	}
	return gitFileStatus{}, false
}

func TestGitStatusNotARepo(t *testing.T) {
	env := newTestEnv(t, 1, false)
	status := env.gitStatus(t)
	if status.IsRepo {
		t.Fatalf("status = %+v, want is_repo false", status)
	}
	resp := env.requestJSON(t, http.MethodPost, "/api/v1/git/stage", map[string]any{"paths": []string{"x.txt"}})
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("stage outside repo status = %d, want 400", resp.StatusCode)
	}
}

func TestGitStatusDiffStageCommitDiscard(t *testing.T) {
	env := newTestEnv(t, 1, false)
	setupGitRepo(t, env.workspace)
	writeWorkspaceFile(t, filepath.Join(env.workspace, "a.txt"), "one\n")
	runGitCmd(t, env.workspace, "add", "a.txt")
	runGitCmd(t, env.workspace, "commit", "-qm", "initial")

	writeWorkspaceFile(t, filepath.Join(env.workspace, "a.txt"), "two\n")
	writeWorkspaceFile(t, filepath.Join(env.workspace, "new.txt"), "new\n")
	writeWorkspaceFile(t, filepath.Join(env.workspace, "bin.dat"), "a\x00b")

	status := env.gitStatus(t)
	if !status.IsRepo || status.Branch == "" || status.OID == "" {
		t.Fatalf("status = %+v, want repo metadata", status)
	}
	a, ok := findGitFile(status.Files, "a.txt")
	if !ok || a.Staged || !a.Unstaged || a.WorktreeStatus != "M" {
		t.Fatalf("a.txt status = %+v, want unstaged modified", a)
	}
	newFile, ok := findGitFile(status.Files, "new.txt")
	if !ok || newFile.Staged || !newFile.Unstaged || newFile.WorktreeStatus != "?" {
		t.Fatalf("new.txt status = %+v, want untracked", newFile)
	}

	diff := env.gitDiff(t, "a.txt", false)
	if diff.Original != "one\n" || diff.Modified != "two\n" || diff.Binary {
		t.Fatalf("a.txt unstaged diff = %+v", diff)
	}
	diff = env.gitDiff(t, "new.txt", false)
	if diff.Original != "" || diff.Modified != "new\n" {
		t.Fatalf("new.txt diff = %+v, want empty original and worktree modified", diff)
	}
	if diff := env.gitDiff(t, "bin.dat", false); !diff.Binary {
		t.Fatalf("bin.dat diff = %+v, want binary", diff)
	}

	resp := env.requestJSON(t, http.MethodPost, "/api/v1/git/stage", map[string]any{"paths": []string{"a.txt", "new.txt"}})
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("stage status = %d: %s", resp.StatusCode, body)
	}
	status = env.gitStatus(t)
	if a, _ := findGitFile(status.Files, "a.txt"); !a.Staged || a.Unstaged || a.IndexStatus != "M" {
		t.Fatalf("a.txt after stage = %+v, want staged modified", a)
	}
	if n, _ := findGitFile(status.Files, "new.txt"); !n.Staged || n.Unstaged || n.IndexStatus != "A" {
		t.Fatalf("new.txt after stage = %+v, want staged added", n)
	}

	if diff := env.gitDiff(t, "new.txt", true); diff.Original != "" || diff.Modified != "new\n" {
		t.Fatalf("new.txt staged diff = %+v", diff)
	}

	// Modify the staged file again: staged and unstaged diffs now differ.
	writeWorkspaceFile(t, filepath.Join(env.workspace, "a.txt"), "three\n")
	if diff := env.gitDiff(t, "a.txt", true); diff.Original != "one\n" || diff.Modified != "two\n" {
		t.Fatalf("a.txt staged diff after edit = %+v", diff)
	}
	if diff := env.gitDiff(t, "a.txt", false); diff.Original != "two\n" || diff.Modified != "three\n" {
		t.Fatalf("a.txt unstaged diff after edit = %+v", diff)
	}

	resp = env.requestJSON(t, http.MethodPost, "/api/v1/git/commit", map[string]string{"message": "second"})
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("commit status = %d: %s", resp.StatusCode, body)
	}
	status = env.gitStatus(t)
	if n, ok := findGitFile(status.Files, "a.txt"); !ok || n.IndexStatus != "." || n.WorktreeStatus != "M" {
		t.Fatalf("a.txt after commit = %+v, want only the post-stage edit left", n)
	}

	// Discard the unstaged edit.
	resp = env.requestJSON(t, http.MethodPost, "/api/v1/git/discard", map[string]any{"paths": []string{"a.txt", "bin.dat"}})
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("discard status = %d: %s", resp.StatusCode, body)
	}
	if data, _ := os.ReadFile(filepath.Join(env.workspace, "a.txt")); string(data) != "two\n" {
		t.Fatalf("a.txt after discard = %q, want two\\n", data)
	}
	if _, err := os.Stat(filepath.Join(env.workspace, "bin.dat")); !os.IsNotExist(err) {
		t.Fatalf("untracked bin.dat still exists after discard: %v", err)
	}

	// Unstage a staged new file.
	writeWorkspaceFile(t, filepath.Join(env.workspace, "u2.txt"), "u2\n")
	resp = env.requestJSON(t, http.MethodPost, "/api/v1/git/stage", map[string]any{"paths": []string{"u2.txt"}})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("stage u2 status = %d", resp.StatusCode)
	}
	resp = env.requestJSON(t, http.MethodPost, "/api/v1/git/unstage", map[string]any{"paths": []string{"u2.txt"}})
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("unstage status = %d: %s", resp.StatusCode, body)
	}
	status = env.gitStatus(t)
	if u2, _ := findGitFile(status.Files, "u2.txt"); u2.Staged || !u2.Unstaged || u2.WorktreeStatus != "?" {
		t.Fatalf("u2.txt after unstage = %+v, want untracked", u2)
	}

	// Validation and error responses.
	if resp := env.requestJSON(t, http.MethodPost, "/api/v1/git/commit", map[string]string{"message": "  "}); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("empty commit message status = %d, want 400", resp.StatusCode)
	}
	if resp := env.requestJSON(t, http.MethodPost, "/api/v1/git/stage", map[string]any{"paths": []string{"../outside.txt"}}); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("traversal stage status = %d, want 400", resp.StatusCode)
	}
	if resp := env.request(t, http.MethodGet, "/api/v1/git/diff?path=../outside.txt", nil, "", true); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("traversal diff status = %d, want 400", resp.StatusCode)
	}
	if resp := env.requestJSON(t, http.MethodPost, "/api/v1/git/stage", map[string]any{"paths": []string{"/etc/passwd"}}); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("absolute stage status = %d, want 400", resp.StatusCode)
	}
}

func TestGitUnstageAndCommitOnUnbornBranch(t *testing.T) {
	env := newTestEnv(t, 1, false)
	setupGitRepo(t, env.workspace)
	writeWorkspaceFile(t, filepath.Join(env.workspace, "first.txt"), "first\n")

	resp := env.requestJSON(t, http.MethodPost, "/api/v1/git/stage", map[string]any{"paths": []string{"first.txt"}})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("stage status = %d", resp.StatusCode)
	}
	resp = env.requestJSON(t, http.MethodPost, "/api/v1/git/unstage", map[string]any{"paths": []string{"first.txt"}})
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("unstage on unborn branch status = %d: %s", resp.StatusCode, body)
	}
	status := env.gitStatus(t)
	if file, _ := findGitFile(status.Files, "first.txt"); file.Staged || file.WorktreeStatus != "?" {
		t.Fatalf("first.txt after unstage = %+v, want untracked", file)
	}

	resp = env.requestJSON(t, http.MethodPost, "/api/v1/git/stage", map[string]any{"paths": []string{"first.txt"}})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("restage status = %d", resp.StatusCode)
	}
	resp = env.requestJSON(t, http.MethodPost, "/api/v1/git/commit", map[string]string{"message": "initial"})
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("commit on unborn branch status = %d: %s", resp.StatusCode, body)
	}
	status = env.gitStatus(t)
	if len(status.Files) != 0 || status.OID == "" {
		t.Fatalf("status after initial commit = %+v, want clean with oid", status)
	}
}

func TestGitRenameDiffAndUnstage(t *testing.T) {
	env := newTestEnv(t, 1, false)
	setupGitRepo(t, env.workspace)
	writeWorkspaceFile(t, filepath.Join(env.workspace, "old.txt"), "old\n")
	runGitCmd(t, env.workspace, "add", "old.txt")
	runGitCmd(t, env.workspace, "commit", "-qm", "initial")
	runGitCmd(t, env.workspace, "mv", "old.txt", "new.txt")

	status := env.gitStatus(t)
	moved, ok := findGitFile(status.Files, "new.txt")
	if !ok || !moved.Staged || moved.OrigPath != "old.txt" {
		t.Fatalf("renamed status = %+v (found=%v), want staged rename from old.txt", moved, ok)
	}

	resp := env.request(t, http.MethodGet, "/api/v1/git/diff?path=new.txt&staged=1&orig_path=old.txt", nil, "", true)
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("rename diff status = %d: %s", resp.StatusCode, body)
	}
	diff := decodeResponse[gitDiffResponse](t, resp)
	if diff.Original != "old\n" || diff.Modified != "old\n" {
		t.Fatalf("rename diff = %+v, want old.txt content on both sides", diff)
	}

	resp = env.requestJSON(t, http.MethodPost, "/api/v1/git/unstage", map[string]any{"paths": []string{"new.txt"}})
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("unstage rename status = %d: %s", resp.StatusCode, body)
	}
	status = env.gitStatus(t)
	if old, _ := findGitFile(status.Files, "old.txt"); old.Staged || old.WorktreeStatus != "D" {
		t.Fatalf("old.txt after unstage = %+v, want deleted in worktree only", old)
	}
	if moved, _ := findGitFile(status.Files, "new.txt"); moved.Staged || moved.WorktreeStatus != "?" {
		t.Fatalf("new.txt after unstage = %+v, want untracked", moved)
	}
}

func TestGitPushPullWithLocalRemote(t *testing.T) {
	env := newTestEnv(t, 1, false)
	setupGitRepo(t, env.workspace)
	writeWorkspaceFile(t, filepath.Join(env.workspace, "a.txt"), "one\n")
	runGitCmd(t, env.workspace, "add", "a.txt")
	runGitCmd(t, env.workspace, "commit", "-qm", "initial")

	remote := filepath.Join(t.TempDir(), "remote.git")
	runGitCmd(t, t.TempDir(), "init", "--bare", "-q", remote)
	runGitCmd(t, env.workspace, "remote", "add", "origin", remote)
	runGitCmd(t, env.workspace, "push", "-q", "-u", "origin", "HEAD")

	writeWorkspaceFile(t, filepath.Join(env.workspace, "a.txt"), "two\n")
	if resp := env.requestJSON(t, http.MethodPost, "/api/v1/git/stage", map[string]any{"paths": []string{"a.txt"}}); resp.StatusCode != http.StatusOK {
		t.Fatalf("stage status = %d", resp.StatusCode)
	}
	if resp := env.requestJSON(t, http.MethodPost, "/api/v1/git/commit", map[string]string{"message": "local change"}); resp.StatusCode != http.StatusOK {
		t.Fatalf("commit status = %d", resp.StatusCode)
	}
	if resp := env.request(t, http.MethodPost, "/api/v1/git/push", nil, "", true); resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("push status = %d: %s", resp.StatusCode, body)
	}

	other := filepath.Join(t.TempDir(), "other")
	runGitCmd(t, filepath.Dir(other), "clone", "-q", remote, other)
	runGitCmd(t, other, "config", "user.email", "other@example.com")
	runGitCmd(t, other, "config", "user.name", "Other")
	runGitCmd(t, other, "config", "core.autocrlf", "false")
	writeWorkspaceFile(t, filepath.Join(other, "a.txt"), "remote\n")
	runGitCmd(t, other, "add", "a.txt")
	runGitCmd(t, other, "commit", "-qm", "remote change")
	runGitCmd(t, other, "push", "-q")

	if resp := env.request(t, http.MethodPost, "/api/v1/git/pull", nil, "", true); resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("pull status = %d: %s", resp.StatusCode, body)
	}
	if data, _ := os.ReadFile(filepath.Join(env.workspace, "a.txt")); string(data) != "remote\n" {
		t.Fatalf("a.txt after pull = %q, want remote\\n", data)
	}
}

func TestGitRoutesRequireAuth(t *testing.T) {
	env := newTestEnv(t, 1, false)
	cases := []struct {
		method string
		path   string
	}{
		{http.MethodGet, "/api/v1/git/status"},
		{http.MethodGet, "/api/v1/git/diff?path=a.txt"},
		{http.MethodPost, "/api/v1/git/stage"},
		{http.MethodPost, "/api/v1/git/unstage"},
		{http.MethodPost, "/api/v1/git/discard"},
		{http.MethodPost, "/api/v1/git/commit"},
		{http.MethodPost, "/api/v1/git/pull"},
		{http.MethodPost, "/api/v1/git/push"},
	}
	for _, tc := range cases {
		resp := env.request(t, tc.method, tc.path, nil, "", false)
		if resp.StatusCode != http.StatusUnauthorized {
			t.Errorf("%s %s without auth status = %d, want 401", tc.method, tc.path, resp.StatusCode)
		}
	}
}
