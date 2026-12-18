package webui

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"runtime"
	"testing"

	"github.com/ThinTake/sandboxd/internal/terminal"
)

func TestParseProcStatHandlesParensInComm(t *testing.T) {
	// Fields after "(comm)": state ppid ... starttime is overall field 22
	// (index 19 here), rss is field 24 (index 21).
	content := "123 (my (weird) proc) R 100 123 123 0 -1 4194304 10 0 0 0 5 2 0 0 20 0 1 0 98765 0 42"
	got, ok := parseProcStat(content)
	if !ok {
		t.Fatal("parseProcStat rejected a valid stat line")
	}
	if got.comm != "my (weird) proc" {
		t.Errorf("comm = %q, want %q", got.comm, "my (weird) proc")
	}
	if got.state != "R" || got.ppid != 100 {
		t.Errorf("state/ppid = %q/%d, want R/100", got.state, got.ppid)
	}
	if got.startTicks != 98765 {
		t.Errorf("startTicks = %d, want 98765", got.startTicks)
	}
	if got.rssPages != 42 {
		t.Errorf("rssPages = %d, want 42", got.rssPages)
	}
	if _, ok := parseProcStat("garbage"); ok {
		t.Error("parseProcStat accepted garbage")
	}
}

func TestClassifyProcessSource(t *testing.T) {
	const daemon = 50
	parents := map[int]int{
		1:   0,   // init (tini)
		50:  1,   // daemon
		100: 50,  // terminal shell
		101: 100, // terminal child
		102: 101, // terminal grandchild
		200: 50,  // MCP background shell job
		201: 200, // job child
		300: 50,  // direct daemon child (foreground shell / code_run)
		301: 300, // its child
		400: 1,   // orphaned system process
		500: 501, // cycle guard
		501: 500,
	}
	terminalPIDs := map[int]bool{100: true}
	jobPIDs := map[int]bool{200: true}
	cases := map[int]string{
		1:   processSourceSystem,
		50:  processSourceDaemon,
		100: processSourceTerminal,
		102: processSourceTerminal,
		200: processSourceMCPShell,
		201: processSourceMCPShell,
		300: processSourceMCP,
		301: processSourceMCP,
		400: processSourceSystem,
		500: processSourceSystem,
	}
	for pid, want := range cases {
		if got := classifyProcessSource(pid, parents, daemon, terminalPIDs, jobPIDs); got != want {
			t.Errorf("classify(%d) = %q, want %q", pid, got, want)
		}
	}
}

func TestHandleProcessList(t *testing.T) {
	mgr := terminal.NewManager(terminal.Options{WorkspaceDir: t.TempDir()})
	api := &API{terminals: mgr}
	rec := httptest.NewRecorder()
	api.handleProcessList(rec, httptest.NewRequest(http.MethodGet, "/api/v1/processes", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body %s)", rec.Code, rec.Body.String())
	}
	var resp processListResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if resp.Processes == nil {
		t.Fatal("processes must be [] not null")
	}
	if runtime.GOOS == "linux" {
		if !resp.Supported {
			t.Fatal("supported = false on Linux, want true")
		}
		self, ok := findProcess(resp.Processes, os.Getpid())
		if !ok {
			t.Fatal("daemon's own process missing from list")
		}
		if self.Source != processSourceDaemon {
			t.Errorf("daemon source = %q, want %q", self.Source, processSourceDaemon)
		}
	} else if resp.Supported {
		t.Errorf("supported = true on %s without /proc, want false", runtime.GOOS)
	}
}

func findProcess(procs []processInfo, pid int) (processInfo, bool) {
	for _, p := range procs {
		if p.PID == pid {
			return p, true
		}
	}
	return processInfo{}, false
}
