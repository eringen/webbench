package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"webbench/pkg/wbui"
)

type wbTaskProcess struct {
	PID     int
	PPID    int
	User    string
	CPU     float64
	Mem     float64
	RSSKB   int64
	State   string
	Elapsed string
	Name    string
	Command string
}

type wbTaskQuery struct {
	Filter     string
	SortBy     string
	SortDir    string
	Scope      string
	Limit      string
	InspectPID int
}

// Overridable hooks for sandboxed unit tests.
var (
	wbTaskRunPS  = execSystemPS
	wbTaskSignal = func(pid int, sig syscall.Signal) error {
		return syscall.Kill(pid, sig)
	}
)

func execSystemPS(ctx context.Context) (string, error) {
	type psCmd struct {
		args []string
	}
	var attempts []psCmd
	if runtime.GOOS == "linux" {
		attempts = []psCmd{
			{args: []string{"-e", "-o", "pid=,ppid=,user=,%cpu=,%mem=,rss=,stat=,etime=,args="}},
			{args: []string{"-e", "-o", "pid=,ppid=,user=,%cpu=,%mem=,rss=,args="}},
		}
	} else {
		attempts = []psCmd{
			{args: []string{"-ax", "-o", "pid=,ppid=,user=,%cpu=,%mem=,rss=,stat=,etime=,command="}},
			{args: []string{"-e", "-o", "pid=,ppid=,user=,%cpu=,%mem=,rss=,stat=,etime=,args="}},
		}
	}

	var lastErr error
	for _, att := range attempts {
		cmd := exec.CommandContext(ctx, "ps", att.args...)
		out, err := cmd.Output()
		if err == nil && len(out) > 0 {
			return string(out), nil
		}
		if err != nil {
			lastErr = err
		}
	}
	if lastErr == nil {
		lastErr = errors.New("ps returned empty output")
	}
	return "", lastErr
}

// parsePSOutput parses 9-column (or 7-column fallback) output from `ps`.
func parsePSOutput(raw string) []wbTaskProcess {
	lines := strings.Split(raw, "\n")
	procs := make([]wbTaskProcess, 0, len(lines))
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		fields := splitNWhitespace(line, 9)
		if len(fields) < 7 {
			continue
		}
		pid, err := strconv.Atoi(fields[0])
		if err != nil || pid <= 0 {
			continue
		}
		ppid, _ := strconv.Atoi(fields[1])
		usr := fields[2]
		cpu, _ := strconv.ParseFloat(strings.ReplaceAll(fields[3], ",", "."), 64)
		mem, _ := strconv.ParseFloat(strings.ReplaceAll(fields[4], ",", "."), 64)
		rss, _ := strconv.ParseInt(fields[5], 10, 64)

		var state, elapsed, cmdLine string
		if len(fields) >= 9 {
			state = fields[6]
			elapsed = fields[7]
			cmdLine = strings.TrimSpace(fields[8])
		} else {
			state = "?"
			elapsed = "-"
			cmdLine = strings.TrimSpace(fields[6])
		}

		name := extractTaskName(cmdLine)
		procs = append(procs, wbTaskProcess{
			PID:     pid,
			PPID:    ppid,
			User:    usr,
			CPU:     cpu,
			Mem:     mem,
			RSSKB:   rss,
			State:   state,
			Elapsed: elapsed,
			Name:    name,
			Command: cmdLine,
		})
	}
	return procs
}

// splitNWhitespace splits s into at most n fields separated by ASCII whitespace,
// preserving internal spaces in the final field (used for the command line).
func splitNWhitespace(s string, n int) []string {
	if n <= 1 {
		t := strings.TrimSpace(s)
		if t == "" {
			return nil
		}
		return []string{t}
	}
	var out []string
	i := 0
	L := len(s)
	for len(out) < n-1 && i < L {
		for i < L && (s[i] == ' ' || s[i] == '\t') {
			i++
		}
		if i >= L {
			break
		}
		start := i
		for i < L && s[i] != ' ' && s[i] != '\t' {
			i++
		}
		out = append(out, s[start:i])
	}
	for i < L && (s[i] == ' ' || s[i] == '\t') {
		i++
	}
	if i < L {
		out = append(out, strings.TrimSpace(s[i:]))
	}
	return out
}

func extractTaskName(cmdLine string) string {
	cmdLine = strings.TrimSpace(cmdLine)
	if cmdLine == "" {
		return "(unknown)"
	}
	// Kernel threads like [kworker/u8:2]
	if strings.HasPrefix(cmdLine, "[") {
		if idx := strings.Index(cmdLine, "]"); idx > 0 {
			return cmdLine[:idx+1]
		}
		return cmdLine
	}
	first := cmdLine
	if idx := strings.IndexAny(cmdLine, " \t"); idx > 0 {
		first = cmdLine[:idx]
	}
	base := filepath.Base(strings.TrimPrefix(first, "-"))
	if base == "" || base == "." || base == "/" {
		return first
	}
	return base
}

func listHostProcesses(ctx context.Context) ([]wbTaskProcess, error) {
	raw, err := wbTaskRunPS(ctx)
	if err != nil {
		return nil, err
	}
	return parsePSOutput(raw), nil
}

func currentTaskUsername() string {
	if u, err := user.Current(); err == nil && u.Username != "" {
		return u.Username
	}
	return os.Getenv("USER")
}

func filterAndSortTasks(procs []wbTaskProcess, q wbTaskQuery, myUser string) []wbTaskProcess {
	needle := strings.ToLower(strings.TrimSpace(q.Filter))
	onlyMine := q.Scope == "My Tasks" && myUser != ""

	filtered := make([]wbTaskProcess, 0, len(procs))
	for _, p := range procs {
		if onlyMine && p.User != myUser {
			continue
		}
		if needle != "" {
			match := strings.Contains(strings.ToLower(p.Name), needle) ||
				strings.Contains(strings.ToLower(p.Command), needle) ||
				strings.Contains(strings.ToLower(p.User), needle) ||
				strings.Contains(strconv.Itoa(p.PID), needle) ||
				strings.Contains(strings.ToLower(p.State), needle)
			if !match {
				continue
			}
		}
		filtered = append(filtered, p)
	}

	asc := strings.EqualFold(q.SortDir, "asc")
	sort.SliceStable(filtered, func(i, j int) bool {
		a, b := filtered[i], filtered[j]
		var less bool
		switch q.SortBy {
		case "MEM %":
			if a.Mem != b.Mem {
				less = a.Mem > b.Mem
				if asc {
					return !less
				}
				return less
			}
			if a.RSSKB != b.RSSKB {
				less = a.RSSKB > b.RSSKB
				if asc {
					return !less
				}
				return less
			}
		case "RSS":
			if a.RSSKB != b.RSSKB {
				less = a.RSSKB > b.RSSKB
				if asc {
					return !less
				}
				return less
			}
		case "PID":
			if a.PID != b.PID {
				less = a.PID < b.PID
				if !asc {
					return !less
				}
				return less
			}
		case "Name":
			na, nb := strings.ToLower(a.Name), strings.ToLower(b.Name)
			if na != nb {
				less = na < nb
				if !asc {
					return !less
				}
				return less
			}
		default: // "CPU %"
			if a.CPU != b.CPU {
				less = a.CPU > b.CPU
				if asc {
					return !less
				}
				return less
			}
			if a.RSSKB != b.RSSKB {
				less = a.RSSKB > b.RSSKB
				if asc {
					return !less
				}
				return less
			}
		}
		return a.PID < b.PID
	})

	limit := 50
	switch q.Limit {
	case "100":
		limit = 100
	case "250":
		limit = 250
	case "All":
		limit = 0
	}
	if limit > 0 && len(filtered) > limit {
		filtered = filtered[:limit]
	}
	return filtered
}

func validateAndSendTaskSignal(pid int, sigName string) error {
	if pid <= 1 {
		return fmt.Errorf("refusing to signal protected system PID %d", pid)
	}
	if pid == os.Getpid() {
		return fmt.Errorf("refusing to signal Webbench's own process (PID %d)", pid)
	}
	var sig syscall.Signal
	switch strings.ToUpper(strings.TrimSpace(sigName)) {
	case "TERM", "SIGTERM":
		sig = syscall.SIGTERM
	case "KILL", "SIGKILL":
		sig = syscall.SIGKILL
	case "STOP", "SIGSTOP":
		sig = syscall.SIGSTOP
	case "CONT", "SIGCONT":
		sig = syscall.SIGCONT
	default:
		return fmt.Errorf("unsupported signal %q", sigName)
	}
	return wbTaskSignal(pid, sig)
}

func parseWBTaskQuery(r *http.Request) wbTaskQuery {
	_ = r.ParseForm()
	get := func(k, def string) string {
		if v := strings.TrimSpace(r.FormValue(k)); v != "" {
			return v
		}
		if v := strings.TrimSpace(r.URL.Query().Get(k)); v != "" {
			return v
		}
		return def
	}
	inspectPID, _ := strconv.Atoi(get("inspect", "0"))
	sortBy := get("sort", "CPU %")
	defaultDir := "desc"
	if sortBy == "PID" || sortBy == "Name" {
		defaultDir = "asc"
	}
	dir := strings.ToLower(get("dir", defaultDir))
	if dir != "asc" && dir != "desc" {
		dir = defaultDir
	}
	return wbTaskQuery{
		Filter:     get("q", ""),
		SortBy:     sortBy,
		SortDir:    dir,
		Scope:      get("scope", "All Tasks"),
		Limit:      get("limit", "50"),
		InspectPID: inspectPID,
	}
}

func encodeWBTaskQuery(q wbTaskQuery) string {
	v := url.Values{}
	if q.Filter != "" {
		v.Set("q", q.Filter)
	}
	if q.SortBy != "" {
		v.Set("sort", q.SortBy)
	}
	if q.SortDir != "" {
		v.Set("dir", q.SortDir)
	}
	if q.Scope != "" {
		v.Set("scope", q.Scope)
	}
	if q.Limit != "" {
		v.Set("limit", q.Limit)
	}
	if q.InspectPID > 0 {
		v.Set("inspect", strconv.Itoa(q.InspectPID))
	}
	return v.Encode()
}

func summarizeTasks(procs []wbTaskProcess) (total, running, sleeping, stopped, zombie int, cpuSum float64) {
	total = len(procs)
	for _, p := range procs {
		cpuSum += p.CPU
		if len(p.State) == 0 {
			continue
		}
		switch p.State[0] {
		case 'R':
			running++
		case 'S', 'I', 'D', 'U':
			sleeping++
		case 'T':
			stopped++
		case 'Z':
			zombie++
		}
	}
	return
}

func renderWBTaskSummary(ctx context.Context) wbui.Node {
	procs, err := listHostProcesses(ctx)
	if err != nil {
		return wbui.AlertBanner("ps error: " + err.Error())
	}
	total, running, sleeping, stopped, zombie, cpuSum := summarizeTasks(procs)

	_, usedB, totalB := readSystemMemoryBytes()
	memPct := 0
	if totalB > 0 {
		memPct = int((usedB * 100) / totalB)
	}
	memLabel := fmt.Sprintf("RAM: %d%% (%s / %s)", memPct, formatBytesShort(usedB), formatBytesShort(totalB))

	cpus := runtime.NumCPU()
	if cpus < 1 {
		cpus = 1
	}
	cpuNorm := int(cpuSum / float64(cpus))
	if cpuNorm > 100 {
		cpuNorm = 100
	}
	cpuLabel := fmt.Sprintf("CPU: %.1f%% across %d cores", cpuSum, cpus)
	counts := fmt.Sprintf("Tasks: %d total | %d running | %d sleeping | %d stopped | %d zombie (self PID %d)",
		total, running, sleeping, stopped, zombie, os.Getpid())

	return wbui.VBox(
		wbui.Grid2(
			wbui.Field("CPU Load", wbui.Gauge(cpuNorm, cpuLabel)),
			wbui.Field("Memory", wbui.Gauge(memPct, memLabel)),
		),
		wbui.Readout(counts, true),
	)
}

func truncateTaskText(s string, max int) string {
	if max <= 3 || len(s) <= max {
		return s
	}
	return s[:max-3] + "..."
}

func renderWBTaskBody(ctx context.Context, q wbTaskQuery, notice, errMsg string) wbui.Node {
	procs, psErr := listHostProcesses(ctx)
	if psErr != nil && errMsg == "" {
		errMsg = "Failed to execute ps: " + psErr.Error()
	}

	myUser := currentTaskUsername()
	shown := filterAndSortTasks(procs, q, myUser)

	var inspected *wbTaskProcess
	if q.InspectPID > 0 {
		for i := range procs {
			if procs[i].PID == q.InspectPID {
				cp := procs[i]
				inspected = &cp
				break
			}
		}
	}

	refreshQ := encodeWBTaskQuery(q)
	filterForm := wbui.FormSubmit("wbtask-filter-form",
		wbui.Submit("wbtask-root", "wbtask-filter-form", "/api/apps/wbtask/filter"),
		wbui.Grid2(
			wbui.Field("Filter", wbui.StringInput("wbtask-q", "q", q.Filter, "name, cmd, user, or PID...")),
			wbui.Field("Sort By", wbui.Cycle("wbtask-sort", "sort", []string{"CPU %", "MEM %", "RSS", "PID", "Name"}, q.SortBy)),
		),
		wbui.Grid2(
			wbui.Field("Scope", wbui.Cycle("wbtask-scope", "scope", []string{"All Tasks", "My Tasks"}, q.Scope)),
			wbui.Field("Limit", wbui.Cycle("wbtask-limit", "limit", []string{"50", "100", "250", "All"}, q.Limit)),
		),
		wbui.HBox(
			wbui.NativeSubmitButton("Apply Filter", "", ""),
			wbui.Button("Refresh Now", wbui.GetApply("wbtask-root", "/api/apps/wbtask/list?"+refreshQ, "inner")),
			wbui.Button("Reset", wbui.GetApply("wbtask-root", "/api/apps/wbtask/list", "inner")),
		),
	)

	var sections []wbui.Node
	sections = append(sections,
		wbui.BevelBox("Live Host Overview (Auto-Polling 3s)",
			wbui.PollReceiver("wbtask-summary", "/api/apps/wbtask/summary", "inner", "3s", "Sampling host tasks..."),
		),
		wbui.BevelBox("Filter & Sort (ps)", filterForm),
	)

	if errMsg != "" {
		sections = append(sections, wbui.AlertBanner(errMsg))
	}
	if notice != "" {
		sections = append(sections, wbui.Readout(notice, true))
	}

	if inspected != nil {
		closeQ := q
		closeQ.InspectPID = 0
		baseSigQ := encodeWBTaskQuery(q)
		termURL := fmt.Sprintf("/api/apps/wbtask/signal?pid=%d&sig=TERM&%s", inspected.PID, baseSigQ)
		killURL := fmt.Sprintf("/api/apps/wbtask/signal?pid=%d&sig=KILL&%s", inspected.PID, baseSigQ)
		stopURL := fmt.Sprintf("/api/apps/wbtask/signal?pid=%d&sig=STOP&%s", inspected.PID, baseSigQ)
		contURL := fmt.Sprintf("/api/apps/wbtask/signal?pid=%d&sig=CONT&%s", inspected.PID, baseSigQ)

		sections = append(sections, wbui.BevelBox(
			fmt.Sprintf("Process Inspector — PID %d (%s)", inspected.PID, inspected.Name),
			wbui.Grid2(
				wbui.Field("PID / PPID", wbui.Readout(fmt.Sprintf("%d / %d", inspected.PID, inspected.PPID), true)),
				wbui.Field("User / State", wbui.Readout(fmt.Sprintf("%s (%s)", inspected.User, inspected.State), true)),
			),
			wbui.Grid2(
				wbui.Field("CPU / MEM", wbui.Readout(fmt.Sprintf("%.1f%% CPU | %.1f%% MEM | %s RSS", inspected.CPU, inspected.Mem, formatBytesShort(inspected.RSSKB*1024)), true)),
				wbui.Field("Elapsed", wbui.Readout(inspected.Elapsed, true)),
			),
			wbui.Field("Command", wbui.Readout(inspected.Command, true)),
			wbui.HBox(
				wbui.Button("Send SIGTERM", wbui.Confirm("desktop", fmt.Sprintf("Send SIGTERM to PID %d (%s)?", inspected.PID, inspected.Name), wbui.Send("wbtask-root", "post: "+termURL+" apply: inner"))),
				wbui.Button("Force SIGKILL", wbui.Confirm("desktop", fmt.Sprintf("Force kill PID %d (%s) with SIGKILL?", inspected.PID, inspected.Name), wbui.Send("wbtask-root", "post: "+killURL+" apply: inner"))),
				wbui.Button("Pause (STOP)", wbui.Confirm("desktop", fmt.Sprintf("Pause PID %d (%s) with SIGSTOP?", inspected.PID, inspected.Name), wbui.Send("wbtask-root", "post: "+stopURL+" apply: inner"))),
				wbui.Button("Resume (CONT)", wbui.Send("wbtask-root", "post: "+contURL+" apply: inner")),
				wbui.Button("Close", wbui.GetApply("wbtask-root", "/api/apps/wbtask/list?"+encodeWBTaskQuery(closeQ), "inner")),
			),
		))
	}

	rows := make([][]wbui.Node, 0, len(shown))
	selfPID := os.Getpid()
	for _, p := range shown {
		inspQ := q
		inspQ.InspectPID = p.PID
		sigQ := encodeWBTaskQuery(q)

		var actions []wbui.Node
		actions = append(actions, wbui.MiniButton("Info", wbui.GetApply("wbtask-root", "/api/apps/wbtask/list?"+encodeWBTaskQuery(inspQ), "inner")))
		if p.PID > 1 && p.PID != selfPID {
			termURL := fmt.Sprintf("/api/apps/wbtask/signal?pid=%d&sig=TERM&%s", p.PID, sigQ)
			killURL := fmt.Sprintf("/api/apps/wbtask/signal?pid=%d&sig=KILL&%s", p.PID, sigQ)
			actions = append(actions,
				wbui.MiniButton("Term", wbui.Confirm("desktop", fmt.Sprintf("Send SIGTERM to PID %d (%s)?", p.PID, p.Name), wbui.Send("wbtask-root", "post: "+termURL+" apply: inner"))),
				wbui.MiniButton("Kill", wbui.Confirm("desktop", fmt.Sprintf("Force kill PID %d (%s) with SIGKILL?", p.PID, p.Name), wbui.Send("wbtask-root", "post: "+killURL+" apply: inner"))),
			)
		}

		rows = append(rows, []wbui.Node{
			wbui.Text(strconv.Itoa(p.PID)),
			wbui.Text(truncateTaskText(p.User, 12)),
			wbui.Text(fmt.Sprintf("%.1f", p.CPU)),
			wbui.Text(fmt.Sprintf("%.1f", p.Mem)),
			wbui.Text(formatBytesShort(p.RSSKB * 1024)),
			wbui.Text(p.State),
			wbui.Text(p.Elapsed),
			wbui.Text(truncateTaskText(p.Command, 46)),
			wbui.HBox(actions...),
		})
	}

	tableTitle := fmt.Sprintf("Processes (%d shown of %d total — sorted by %s %s)", len(shown), len(procs), q.SortBy, strings.ToUpper(q.SortDir))
	sortBtn := func(label, col, defDir string) wbui.Node {
		nq := q
		nq.SortBy = col
		if q.SortBy == col {
			if q.SortDir == "desc" {
				nq.SortDir = "asc"
				label += " [v]"
			} else {
				nq.SortDir = "desc"
				label += " [^]"
			}
		} else {
			nq.SortDir = defDir
		}
		return wbui.MiniButton(label, wbui.GetApply("wbtask-root", "/api/apps/wbtask/list?"+encodeWBTaskQuery(nq), "inner"))
	}
	quickSortBar := wbui.HBox(
		wbui.Text("Quick Sort:"),
		sortBtn("CPU %", "CPU %", "desc"),
		sortBtn("MEM %", "MEM %", "desc"),
		sortBtn("RSS", "RSS", "desc"),
		sortBtn("PID", "PID", "asc"),
		sortBtn("Name", "Name", "asc"),
	)
	sections = append(sections, wbui.Raw(fmt.Sprintf(
		`<section class="wb-bevelbox wb-task-list-box"><div class="wb-bevelbox-title">%s</div><div class="wb-vbox">%s%s</div></section>`,
		htmlEscapeTask(tableTitle),
		quickSortBar.Render(),
		wbui.ListviewNodes([]string{"PID", "User", "CPU%", "MEM%", "RSS", "Stat", "Time", "Command", "Actions"}, rows).Render(),
	)))

	return wbui.VBox(sections...)
}

func htmlEscapeTask(s string) string {
	return wbui.Text(s).Render()
}

func newWBTaskApp() *wbui.App {
	return &wbui.App{
		ID:      "wbtask",
		Name:    "WBTask",
		Icon:    "prefs",
		Width:   860,
		Height:  560,
		Comment: "Task Manager & Process Control (stdlib + ps)",
		Render: func(r *http.Request) wbui.Node {
			ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
			defer cancel()
			q := parseWBTaskQuery(r)
			return wbui.Raw(`<div class="wb-task-root" receiver="wbtask-root">` + renderWBTaskBody(ctx, q, "", "").Render() + `</div>`)
		},
		Views: map[string]func(r *http.Request) wbui.Node{
			"summary": func(r *http.Request) wbui.Node {
				ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
				defer cancel()
				return renderWBTaskSummary(ctx)
			},
			"list": func(r *http.Request) wbui.Node {
				ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
				defer cancel()
				q := parseWBTaskQuery(r)
				return renderWBTaskBody(ctx, q, "", "")
			},
		},
		Actions: map[string]wbui.ActionFunc{
			"filter": func(w http.ResponseWriter, r *http.Request) wbui.Node {
				ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
				defer cancel()
				q := parseWBTaskQuery(r)
				return renderWBTaskBody(ctx, q, "", "")
			},
			"signal": func(w http.ResponseWriter, r *http.Request) wbui.Node {
				sess := sessionFromRequest(r)
				if sess == nil || sess.UID != strconv.Itoa(os.Geteuid()) {
					w.WriteHeader(http.StatusForbidden)
					return wbui.AlertBanner("Forbidden: owner session required")
				}
				ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
				defer cancel()
				q := parseWBTaskQuery(r)
				pid, err := strconv.Atoi(strings.TrimSpace(r.URL.Query().Get("pid")))
				sigName := strings.TrimSpace(r.URL.Query().Get("sig"))
				if err != nil || pid <= 0 {
					return renderWBTaskBody(ctx, q, "", "Invalid PID")
				}
				if err := validateAndSendTaskSignal(pid, sigName); err != nil {
					return renderWBTaskBody(ctx, q, "", fmt.Sprintf("Signal SIG%s to PID %d failed: %v", strings.ToUpper(sigName), pid, err))
				}
				notice := fmt.Sprintf("Sent SIG%s to PID %d", strings.ToUpper(sigName), pid)
				return renderWBTaskBody(ctx, q, notice, "")
			},
		},
	}
}
