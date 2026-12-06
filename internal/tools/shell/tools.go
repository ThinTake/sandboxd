package shell

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type shellArgs struct {
	Command    string `json:"command"`
	Workdir    string `json:"workdir,omitempty"`
	Timeout    int    `json:"timeout,omitempty"`
	Background bool   `json:"background,omitempty"`
}

func (g *Group) shell(ctx context.Context, args shellArgs) *mcp.CallToolResult {
	command := strings.TrimSpace(args.Command)
	if command == "" {
		return errorResult("shell: command is required")
	}
	if args.Timeout < 0 {
		return errorResult("shell: timeout must be zero or a positive number of milliseconds")
	}

	workdir, err := g.resolveWorkdir(args.Workdir)
	if err != nil {
		return errorResult("shell: %v", err)
	}

	if args.Background {
		var timeout time.Duration
		if args.Timeout > 0 {
			timeout = time.Duration(args.Timeout) * time.Millisecond
		}
		job, err := g.jobs.Start(g.shellBin, command, workdir, timeout)
		if err != nil {
			return errorResult("shell: %v", err)
		}

		payload, _ := json.Marshal(map[string]any{
			"job_id":   job.ID,
			"pid":      job.PID,
			"log_path": job.LogPath,
			"status":   "running",
		})
		return textResult("%s", payload)
	}

	timeout := g.defaultTimeout
	if args.Timeout > 0 {
		timeout = time.Duration(args.Timeout) * time.Millisecond
	}
	result, err := g.runForeground(ctx, command, workdir, timeout)
	if err != nil {
		return errorResult("shell: %v", err)
	}
	payload, _ := json.Marshal(result)
	return textResult("%s", payload)
}

type shellOutputArgs struct {
	JobID  string `json:"job_id"`
	Offset int64  `json:"offset,omitempty"`
	Limit  int64  `json:"limit,omitempty"`
}

type outputResult struct {
	JobID      string `json:"job_id"`
	Status     string `json:"status"`
	ExitCode   *int   `json:"exit_code,omitempty"`
	TimedOut   bool   `json:"timed_out,omitempty"`
	LogPath    string `json:"log_path"`
	LogSize    int64  `json:"log_size"`
	Offset     int64  `json:"offset"`
	NextOffset *int64 `json:"next_offset,omitempty"`
	Output     string `json:"output"`
}

func (g *Group) shellOutput(_ context.Context, args shellOutputArgs) *mcp.CallToolResult {
	job, errResult := g.lookupJob("shell_output", args.JobID)
	if errResult != nil {
		return errResult
	}
	if args.Offset < 0 {
		return errorResult("shell_output: offset must be zero or positive")
	}

	limit := args.Limit
	if limit <= 0 {
		limit = int64(g.maxOutputBytes)
	}

	chunk, size, next, err := readLogPage(job.LogPath, args.Offset, limit)
	if err != nil {
		return errorResult("shell_output: %v", err)
	}

	running, exitCode, timedOut := job.Snapshot()
	result := outputResult{
		JobID:      job.ID,
		Status:     "running",
		TimedOut:   timedOut,
		LogPath:    job.LogPath,
		LogSize:    size,
		Offset:     args.Offset,
		NextOffset: next,
		Output:     chunk,
	}
	if !running {
		code := exitCode
		result.Status = "exited"
		result.ExitCode = &code
	}

	payload, _ := json.Marshal(result)
	return textResult("%s", payload)
}

type shellKillArgs struct {
	JobID  string `json:"job_id"`
	Signal string `json:"signal,omitempty"`
}

type killResult struct {
	JobID    string `json:"job_id"`
	Signal   string `json:"signal"`
	Status   string `json:"status"`
	Signaled bool   `json:"signaled"`
	ExitCode *int   `json:"exit_code,omitempty"`
}

func (g *Group) shellKill(ctx context.Context, args shellKillArgs) *mcp.CallToolResult {
	job, errResult := g.lookupJob("shell_kill", args.JobID)
	if errResult != nil {
		return errResult
	}

	name := strings.ToUpper(strings.TrimSpace(args.Signal))
	if name == "" {
		name = "TERM"
	}
	var sig treeSignal
	switch name {
	case "TERM":
		sig = signalTerm
	case "KILL":
		sig = signalKill
	default:
		return errorResult("shell_kill: invalid signal %q (valid signals: TERM, KILL)", args.Signal)
	}

	result := killResult{JobID: job.ID, Signal: name, Status: "running"}
	if running, exitCode, _ := job.Snapshot(); !running {
		code := exitCode
		result.Status = "exited"
		result.ExitCode = &code
		payload, _ := json.Marshal(result)
		return textResult("%s", payload)
	}

	if err := job.signal(sig); err != nil {
		return errorResult("shell_kill: signal job %q: %v", job.ID, err)
	}
	result.Signaled = true

	if waitForJobExit(ctx, job, 2*time.Second) {
		_, exitCode, _ := job.Snapshot()
		code := exitCode
		result.Status = "exited"
		result.ExitCode = &code
	}

	payload, _ := json.Marshal(result)
	return textResult("%s", payload)
}

// lookupJob validates job_id and returns the registered job. It returns a
// non-nil tool result for every error.
func (g *Group) lookupJob(tool, id string) (*Job, *mcp.CallToolResult) {
	id = strings.TrimSpace(id)
	if id == "" {
		return nil, errorResult("%s: job_id is required", tool)
	}
	job, ok := g.jobs.Get(id)
	if !ok {
		return nil, errorResult("%s: unknown job_id %q", tool, id)
	}
	return job, nil
}

func (g *Group) resolveWorkdir(requested string) (string, error) {
	dir := strings.TrimSpace(requested)
	if dir == "" {
		dir = g.workspaceDir
	}
	if !filepath.IsAbs(dir) {
		dir = filepath.Join(g.workspaceDir, dir)
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", fmt.Errorf("resolve workdir %q: %w", requested, err)
	}
	info, err := os.Stat(abs)
	if err != nil {
		if os.IsNotExist(err) {
			return "", fmt.Errorf("workdir %q does not exist", abs)
		}
		return "", fmt.Errorf("stat workdir %q: %w", abs, err)
	}
	if !info.IsDir() {
		return "", fmt.Errorf("workdir %q is not a directory", abs)
	}
	return abs, nil
}

func readLogPage(path string, offset, limit int64) (chunk string, size int64, next *int64, err error) {
	f, err := os.Open(path)
	if err != nil {
		if os.IsNotExist(err) {
			return "", 0, nil, nil
		}
		return "", 0, nil, fmt.Errorf("open log %q: %w", path, err)
	}
	defer f.Close()

	info, err := f.Stat()
	if err != nil {
		return "", 0, nil, fmt.Errorf("stat log %q: %w", path, err)
	}
	size = info.Size()
	if offset > size {
		offset = size
	}
	if offset > 0 {
		if _, err := f.Seek(offset, io.SeekStart); err != nil {
			return "", size, nil, fmt.Errorf("seek log %q: %w", path, err)
		}
	}

	data, err := io.ReadAll(io.LimitReader(f, limit))
	if err != nil {
		return "", size, nil, fmt.Errorf("read log %q: %w", path, err)
	}
	end := offset + int64(len(data))
	if end < size {
		nextOffset := end
		next = &nextOffset
	}
	return string(data), size, next, nil
}

func waitForJobExit(ctx context.Context, job *Job, grace time.Duration) bool {
	timer := time.NewTimer(grace)
	defer timer.Stop()
	select {
	case <-job.done:
		return true
	case <-ctx.Done():
		return false
	case <-timer.C:
		return false
	}
}
