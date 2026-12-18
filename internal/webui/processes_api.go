package webui

import (
	"net/http"
	"os"
	"sort"
	"strconv"
	"strings"
)

// Process sources reported by GET /api/v1/processes. Classification is by
// ancestry in a single /proc snapshot: a process belongs to a terminal (or
// MCP shell job) when the walk up its PPID chain reaches that root's PID,
// and to MCP when it reaches the daemon itself (foreground shell, code_run,
// and their descendants are all daemon children). Anything else — including
// processes that reparented to PID 1 after double-forking — is "system".
const (
	processSourceTerminal  = "terminal"
	processSourceMCPShell  = "mcp-shell"
	processSourceMCP       = "mcp"
	processSourceDaemon    = "sandboxd"
	processSourceSystem    = "system"
	processCommandMaxRunes = 240
	// Linux USER_HZ is 100 on every mainstream architecture; used only to
	// turn /proc start ticks into an approximate age.
	procTicksPerSecond = 100
)

type processInfo struct {
	PID        int    `json:"pid"`
	PPID       int    `json:"ppid"`
	UID        int    `json:"uid"`
	State      string `json:"state"`
	RSSKiB     int64  `json:"rss_kib"`
	UptimeSecs int64  `json:"uptime_secs"`
	Command    string `json:"command"`
	Source     string `json:"source"`
}

type processListResponse struct {
	Processes []processInfo `json:"processes"`
	Supported bool          `json:"supported"`
}

func (a *API) handleProcessList(w http.ResponseWriter, _ *http.Request) {
	daemonPID := os.Getpid()
	terminalPIDs := a.terminals.RunningPIDs()
	var jobPIDs map[int]bool
	if a.jobPIDs != nil {
		jobPIDs = a.jobPIDs()
	}

	procs, supported := scanProcFS(daemonPID, terminalPIDs, jobPIDs)
	if procs == nil {
		procs = []processInfo{}
	}
	sort.Slice(procs, func(i, j int) bool { return procs[i].PID < procs[j].PID })
	writeJSON(w, http.StatusOK, processListResponse{Processes: procs, Supported: supported})
}

// scanProcFS reads /proc once and classifies every process by ancestry.
// supported is false where /proc does not exist (Windows dev hosts); the
// caller still gets a well-formed empty list.
func scanProcFS(daemonPID int, terminalPIDs, jobPIDs map[int]bool) ([]processInfo, bool) {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return nil, false
	}

	raw := make([]processInfo, 0, len(entries))
	parents := make(map[int]int, len(entries))
	for _, entry := range entries {
		pid, err := strconv.Atoi(entry.Name())
		if err != nil || !entry.IsDir() {
			continue
		}
		stat, err := os.ReadFile("/proc/" + entry.Name() + "/stat")
		if err != nil {
			continue // exited mid-scan; skipping is correct, not an error
		}
		parsed, ok := parseProcStat(string(stat))
		if !ok {
			continue
		}
		info := processInfo{
			PID:        pid,
			PPID:       parsed.ppid,
			UID:        procUID(entry.Name()),
			State:      parsed.state,
			RSSKiB:     parsed.rssPages * int64(os.Getpagesize()) / 1024,
			UptimeSecs: procUptimeSecs(parsed.startTicks),
			Command:    procCommand(entry.Name(), parsed.comm),
		}
		raw = append(raw, info)
		parents[pid] = parsed.ppid
	}
	for i := range raw {
		raw[i].Source = classifyProcessSource(raw[i].PID, parents, daemonPID, terminalPIDs, jobPIDs)
	}
	return raw, true
}

type procStat struct {
	comm       string
	state      string
	ppid       int
	rssPages   int64
	startTicks uint64
}

// parseProcStat parses /proc/<pid>/stat. The comm field is parenthesized and
// may itself contain spaces or parentheses, so fields are anchored after the
// LAST ')': the remaining fields start at overall field 3 (state).
func parseProcStat(content string) (procStat, bool) {
	open := strings.Index(content, "(")
	closeParen := strings.LastIndex(content, ")")
	if open < 0 || closeParen <= open {
		return procStat{}, false
	}
	rest := strings.Fields(content[closeParen+1:])
	// rest[0]=state(3), rest[1]=ppid(4), ..., rss is field 24, starttime 22.
	if len(rest) < 22 {
		return procStat{}, false
	}
	ppid, err := strconv.Atoi(rest[1])
	if err != nil {
		return procStat{}, false
	}
	startTicks, err := strconv.ParseUint(rest[19], 10, 64)
	if err != nil {
		return procStat{}, false
	}
	rssPages, _ := strconv.ParseInt(rest[21], 10, 64)
	return procStat{
		comm:       content[open+1 : closeParen],
		state:      rest[0],
		ppid:       ppid,
		rssPages:   rssPages,
		startTicks: startTicks,
	}, true
}

func classifyProcessSource(pid int, parents map[int]int, daemonPID int, terminalPIDs, jobPIDs map[int]bool) string {
	visited := make(map[int]bool)
	for cur := pid; cur > 0 && !visited[cur]; {
		visited[cur] = true
		if terminalPIDs[cur] {
			return processSourceTerminal
		}
		if jobPIDs[cur] {
			return processSourceMCPShell
		}
		if cur == daemonPID {
			if pid == daemonPID {
				return processSourceDaemon
			}
			return processSourceMCP
		}
		parent, ok := parents[cur]
		if !ok || parent == cur {
			break
		}
		cur = parent
	}
	return processSourceSystem
}

func procUID(pidDir string) int {
	data, err := os.ReadFile("/proc/" + pidDir + "/status")
	if err != nil {
		return -1
	}
	for _, line := range strings.Split(string(data), "\n") {
		if strings.HasPrefix(line, "Uid:") {
			fields := strings.Fields(line)
			if len(fields) >= 2 {
				if uid, err := strconv.Atoi(fields[1]); err == nil {
					return uid
				}
			}
			return -1
		}
	}
	return -1
}

func procCommand(pidDir, comm string) string {
	data, err := os.ReadFile("/proc/" + pidDir + "/cmdline")
	if err == nil {
		cmd := strings.TrimSpace(strings.ReplaceAll(string(data), "\x00", " "))
		if cmd != "" {
			return truncateRunes(cmd, processCommandMaxRunes)
		}
	}
	return truncateRunes(comm, processCommandMaxRunes)
}

func procUptimeSecs(startTicks uint64) int64 {
	data, err := os.ReadFile("/proc/uptime")
	if err != nil {
		return -1
	}
	fields := strings.Fields(string(data))
	if len(fields) == 0 {
		return -1
	}
	uptime, err := strconv.ParseFloat(fields[0], 64)
	if err != nil {
		return -1
	}
	age := uptime - float64(startTicks)/procTicksPerSecond
	if age < 0 {
		return 0
	}
	return int64(age)
}

func truncateRunes(s string, max int) string {
	runes := []rune(s)
	if len(runes) <= max {
		return s
	}
	return string(runes[:max]) + "…"
}
