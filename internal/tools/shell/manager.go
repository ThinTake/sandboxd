package shell

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ThinTake/sandboxd/internal/agentenv"
)

// treeSignal identifies the portable signal requested for a process tree.
// Platform files translate it into the operating system's semantics.
type treeSignal int

const (
	signalTerm treeSignal = iota
	signalKill
)

// Job is one background command registered with the Manager.
type Job struct {
	ID      string
	PID     int
	LogPath string

	cmd     *exec.Cmd
	logFile *os.File
	done    chan struct{}

	mu       sync.Mutex
	finished bool
	exitCode int
	timedOut bool
	waitErr  error
}

// Snapshot reports whether the job is still running, its exit code once
// finished, and whether it was stopped by its explicit timeout.
func (j *Job) Snapshot() (running bool, exitCode int, timedOut bool) {
	j.mu.Lock()
	defer j.mu.Unlock()
	return !j.finished, j.exitCode, j.timedOut
}

func (j *Job) signal(sig treeSignal) error {
	if j == nil {
		return errors.New("job is nil")
	}
	return signalProcessTree(j.cmd, sig)
}

func (j *Job) wait(timer *time.Timer) {
	err := j.cmd.Wait()
	if timer != nil {
		timer.Stop()
	}

	exitCode := -1
	if state := j.cmd.ProcessState; state != nil {
		exitCode = state.ExitCode()
	}

	j.mu.Lock()
	j.finished = true
	j.exitCode = exitCode
	j.waitErr = err
	j.mu.Unlock()

	_ = j.logFile.Close()
	close(j.done)
}

// Manager owns the background jobs of a shell group and their log files.
type Manager struct {
	logDir    string
	pathStore *agentenv.Store
	counter   atomic.Uint64

	mu   sync.Mutex
	jobs map[string]*Job
}

// NewManager returns a job manager writing logs below logDir. pathStore
// may be nil (commands then inherit the daemon's PATH unchanged).
func NewManager(logDir string, pathStore *agentenv.Store) *Manager {
	return &Manager{
		logDir:    logDir,
		pathStore: pathStore,
		jobs:      make(map[string]*Job),
	}
}

// environ returns the environment for a spawned shell, or nil (inherit)
// when no path store is configured.
func (m *Manager) environ() []string {
	if m.pathStore == nil {
		return nil
	}
	return m.pathStore.Environ(os.Environ())
}

func (m *Manager) newJobID() string {
	return fmt.Sprintf("%d-%d", time.Now().UnixNano(), m.counter.Add(1))
}

func (m *Manager) createLog(id string) (*os.File, string, error) {
	if err := os.MkdirAll(m.logDir, 0o755); err != nil {
		return nil, "", fmt.Errorf("create log directory %q: %w", m.logDir, err)
	}
	path := filepath.Join(m.logDir, id+".log")
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return nil, "", fmt.Errorf("create job log %q: %w", path, err)
	}
	return f, path, nil
}

// Start launches shellBin -c command in the background. A positive timeout
// kills the process tree when it expires; zero means no timeout.
func (m *Manager) Start(shellBin, command, workdir string, timeout time.Duration) (*Job, error) {
	return m.StartWithEnv(shellBin, command, workdir, timeout, nil)
}

// StartWithEnv is Start with extra environment entries appended for the job.
func (m *Manager) StartWithEnv(shellBin, command, workdir string, timeout time.Duration, extraEnv []string) (*Job, error) {
	id := m.newJobID()
	logFile, logPath, err := m.createLog(id)
	if err != nil {
		return nil, err
	}

	cmd := exec.Command(shellBin, "-c", command)
	cmd.Dir = workdir
	cmd.Env = m.environ()
	if len(extraEnv) > 0 {
		if cmd.Env == nil {
			cmd.Env = os.Environ()
		}
		cmd.Env = append(cmd.Env, extraEnv...)
	}
	configureProcessGroup(cmd)
	// Both streams share the same *os.File, so os/exec does not need to copy
	// through pipes and output order is preserved in the log.
	cmd.Stdout = logFile
	cmd.Stderr = logFile

	if err := cmd.Start(); err != nil {
		_ = logFile.Close()
		_ = os.Remove(logPath)
		return nil, fmt.Errorf("start %q: %w", shellBin, err)
	}

	job := &Job{
		ID:      id,
		PID:     cmd.Process.Pid,
		LogPath: logPath,
		cmd:     cmd,
		logFile: logFile,
		done:    make(chan struct{}),
	}

	m.mu.Lock()
	m.jobs[id] = job
	m.mu.Unlock()

	var timer *time.Timer
	if timeout > 0 {
		timer = time.AfterFunc(timeout, func() {
			job.mu.Lock()
			if job.finished {
				job.mu.Unlock()
				return
			}
			job.timedOut = true
			job.mu.Unlock()
			_ = signalProcessTree(cmd, signalKill)
		})
	}

	go job.wait(timer)
	return job, nil
}

// RunningPIDs returns the PIDs of background jobs that are still running,
// for process-source classification (MCP shell jobs and their descendants).
func (m *Manager) RunningPIDs() map[int]bool {
	pids := make(map[int]bool)
	if m == nil {
		return pids
	}
	for _, job := range m.snapshot() {
		if running, _, _ := job.Snapshot(); running && job.PID > 0 {
			pids[job.PID] = true
		}
	}
	return pids
}

// Get returns a registered background job.
func (m *Manager) Get(id string) (*Job, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	job, ok := m.jobs[id]
	return job, ok
}

func (m *Manager) snapshot() []*Job {
	m.mu.Lock()
	defer m.mu.Unlock()
	jobs := make([]*Job, 0, len(m.jobs))
	for _, job := range m.jobs {
		jobs = append(jobs, job)
	}
	return jobs
}

// Shutdown terminates every running background job: TERM first, then KILL for
// jobs that do not exit within the grace period.
func (m *Manager) Shutdown(ctx context.Context) error {
	if m == nil {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}

	jobs := m.snapshot()
	for _, job := range jobs {
		if running, _, _ := job.Snapshot(); running {
			_ = job.signal(signalTerm)
		}
	}
	waitForJobs(jobs, ctx, 2*time.Second)

	for _, job := range jobs {
		if running, _, _ := job.Snapshot(); running {
			_ = job.signal(signalKill)
		}
	}
	waitForJobs(jobs, ctx, 2*time.Second)
	return nil
}

func waitForJobs(jobs []*Job, ctx context.Context, grace time.Duration) {
	timer := time.NewTimer(grace)
	defer timer.Stop()
	for _, job := range jobs {
		select {
		case <-job.done:
		case <-ctx.Done():
			return
		case <-timer.C:
			return
		}
	}
}

// cappedBuffer keeps at most max bytes while counting everything written.
type cappedBuffer struct {
	mu    sync.Mutex
	max   int
	buf   bytes.Buffer
	total int64
}

func newCappedBuffer(max int) *cappedBuffer {
	return &cappedBuffer{max: max}
}

func (c *cappedBuffer) Write(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.total += int64(len(p))
	if c.max > c.buf.Len() {
		room := c.max - c.buf.Len()
		if room > len(p) {
			room = len(p)
		}
		_, _ = c.buf.Write(p[:room])
	}
	return len(p), nil
}

func (c *cappedBuffer) String() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.buf.String()
}

func (c *cappedBuffer) Total() int64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.total
}

// syncWriter serializes writes so stdout and stderr can safely share one
// destination even if os/exec copies them on separate goroutines.
type syncWriter struct {
	mu sync.Mutex
	w  io.Writer
}

func (w *syncWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.w.Write(p)
}

type foregroundResult struct {
	JobID        string `json:"job_id"`
	ExitCode     int    `json:"exit_code"`
	StdoutStderr string `json:"stdout_stderr"`
	TimedOut     bool   `json:"timed_out"`
	DurationMs   int64  `json:"duration_ms"`
	LogPath      string `json:"log_path"`
	Truncated    bool   `json:"truncated"`
}

// runForeground executes command and waits for it, killing the whole process
// tree if the timeout expires.
func (g *Group) runForeground(ctx context.Context, command, workdir string, timeout time.Duration) (foregroundResult, error) {
	result := foregroundResult{}

	id := g.jobs.newJobID()
	logFile, logPath, err := g.jobs.createLog(id)
	if err != nil {
		return result, err
	}
	result.JobID = id
	result.LogPath = logPath

	capped := newCappedBuffer(g.maxOutputBytes)
	combined := &syncWriter{w: io.MultiWriter(logFile, capped)}

	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	cmd := exec.CommandContext(runCtx, g.shellBin, "-c", command)
	cmd.Dir = workdir
	cmd.Env = g.environ()
	configureProcessGroup(cmd)
	cmd.Cancel = func() error {
		return signalProcessTree(cmd, signalKill)
	}
	cmd.WaitDelay = 5 * time.Second
	cmd.Stdout = combined
	cmd.Stderr = combined

	started := time.Now()
	runErr := cmd.Run()
	result.DurationMs = time.Since(started).Milliseconds()
	result.TimedOut = errors.Is(runCtx.Err(), context.DeadlineExceeded)

	_ = logFile.Close()

	if runErr != nil && cmd.ProcessState == nil {
		// The command never started (for example shell_bin is missing).
		_ = os.Remove(logPath)
		return foregroundResult{}, fmt.Errorf("run %q: %w", g.shellBin, runErr)
	}

	result.ExitCode = -1
	if cmd.ProcessState != nil {
		result.ExitCode = cmd.ProcessState.ExitCode()
	}
	result.StdoutStderr = capped.String()
	if capped.Total() > int64(g.maxOutputBytes) {
		result.Truncated = true
		result.StdoutStderr += fmt.Sprintf("\n[Output truncated. Full log saved at: %s]", logPath)
	}
	return result, nil
}
