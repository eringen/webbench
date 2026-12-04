package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

const samplePSOutput = `
    1     0 root      0.1  0.2   12000 Ss    12:00:01 /sbin/init
  204     1 eringen  42.5  3.1  240000 R+    00:15:40 /usr/bin/go build -o dist/webbench .
  310   204 eringen   4.2 18.7 1520000 S     01:02:11 /Applications/Firefox.app/Contents/MacOS/firefox --profile /tmp/p 1
  412     1 root      0.0  0.0       0 I     05:00:00 [kworker/u8:2]
  515     1 nobody    0.5  0.8   64000 Z     00:01:02 /usr/sbin/nginx -g daemon off;
`

func TestParsePSOutputAndSorting(t *testing.T) {
	procs := parsePSOutput(samplePSOutput)
	if len(procs) != 5 {
		t.Fatalf("expected 5 processes, got %d", len(procs))
	}
	if procs[1].Name != "go" || !strings.Contains(procs[1].Command, "dist/webbench") {
		t.Fatalf("unexpected parsed proc[1]: %+v", procs[1])
	}
	if procs[2].Name != "firefox" || !strings.HasSuffix(procs[2].Command, "/tmp/p 1") {
		t.Fatalf("command with spaces truncated: %+v", procs[2])
	}
	if procs[3].Name != "[kworker/u8:2]" {
		t.Fatalf("kernel thread name mismatch: %q", procs[3].Name)
	}

	// Sort by CPU % desc (default)
	cpuDesc := filterAndSortTasks(procs, wbTaskQuery{SortBy: "CPU %", SortDir: "desc", Scope: "All Tasks", Limit: "50"}, "eringen")
	if cpuDesc[0].PID != 204 || cpuDesc[1].PID != 310 {
		t.Fatalf("CPU desc order wrong: first=%d second=%d", cpuDesc[0].PID, cpuDesc[1].PID)
	}

	// Sort by CPU % asc
	cpuAsc := filterAndSortTasks(procs, wbTaskQuery{SortBy: "CPU %", SortDir: "asc", Scope: "All Tasks", Limit: "50"}, "eringen")
	if cpuAsc[0].PID != 412 {
		t.Fatalf("CPU asc order wrong: first=%d", cpuAsc[0].PID)
	}

	// Sort by MEM % desc
	memDesc := filterAndSortTasks(procs, wbTaskQuery{SortBy: "MEM %", SortDir: "desc", Scope: "All Tasks", Limit: "50"}, "eringen")
	if memDesc[0].PID != 310 || memDesc[1].PID != 204 {
		t.Fatalf("MEM desc order wrong: first=%d second=%d", memDesc[0].PID, memDesc[1].PID)
	}

	// Sort by MEM % asc
	memAsc := filterAndSortTasks(procs, wbTaskQuery{SortBy: "MEM %", SortDir: "asc", Scope: "All Tasks", Limit: "50"}, "eringen")
	if memAsc[0].PID != 412 {
		t.Fatalf("MEM asc order wrong: first=%d", memAsc[0].PID)
	}

	// Filter by user scope + search query
	mine := filterAndSortTasks(procs, wbTaskQuery{Filter: "firefox", SortBy: "CPU %", SortDir: "desc", Scope: "My Tasks", Limit: "50"}, "eringen")
	if len(mine) != 1 || mine[0].PID != 310 {
		t.Fatalf("expected only firefox PID 310, got %+v", mine)
	}
}

func TestWBTaskSignalValidation(t *testing.T) {
	origSig := wbTaskSignal
	defer func() { wbTaskSignal = origSig }()

	var gotPID int
	var gotSig syscall.Signal
	wbTaskSignal = func(pid int, sig syscall.Signal) error {
		gotPID = pid
		gotSig = sig
		return nil
	}

	if err := validateAndSendTaskSignal(1, "TERM"); err == nil {
		t.Fatal("expected error when signaling PID 1")
	}
	if err := validateAndSendTaskSignal(os.Getpid(), "KILL"); err == nil {
		t.Fatal("expected error when signaling own PID")
	}
	if err := validateAndSendTaskSignal(99999, "INVALID"); err == nil {
		t.Fatal("expected error for invalid signal")
	}
	if err := validateAndSendTaskSignal(99999, "TERM"); err != nil {
		t.Fatalf("unexpected error for valid TERM: %v", err)
	}
	if gotPID != 99999 || gotSig != syscall.SIGTERM {
		t.Fatalf("unexpected signal dispatch: pid=%d sig=%v", gotPID, gotSig)
	}
}

func TestWBTaskEndpoints(t *testing.T) {
	origPS := wbTaskRunPS
	origSig := wbTaskSignal
	defer func() {
		wbTaskRunPS = origPS
		wbTaskSignal = origSig
	}()

	wbTaskRunPS = func(ctx context.Context) (string, error) {
		return samplePSOutput, nil
	}
	var signaledPID int
	var signaledSig syscall.Signal
	wbTaskSignal = func(pid int, sig syscall.Signal) error {
		signaledPID = pid
		signaledSig = sig
		return nil
	}

	fsPath := filepath.Join(t.TempDir(), "filesystem.md")
	handler := withTestAuth(t, newHandler(fsPath, ""))

	// Main app render
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/apps/wbtask", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/apps/wbtask status = %d", rec.Code)
	}
	body := rec.Body.String()
	if !strings.Contains(body, "Quick Sort:") || !strings.Contains(body, "CPU % [v]") || !strings.Contains(body, "MEM %") {
		t.Fatalf("expected quick sort buttons in WBTask UI:\n%s", body)
	}

	// Summary poll view
	recSum := httptest.NewRecorder()
	handler.ServeHTTP(recSum, httptest.NewRequest(http.MethodGet, "/api/apps/wbtask/summary", nil))
	if recSum.Code != http.StatusOK || !strings.Contains(recSum.Body.String(), "Tasks: 5 total") {
		t.Fatalf("GET /api/apps/wbtask/summary unexpected: %d %s", recSum.Code, recSum.Body.String())
	}

	// Sort by MEM % desc + inspect PID 310
	recMem := httptest.NewRecorder()
	handler.ServeHTTP(recMem, httptest.NewRequest(http.MethodGet, "/api/apps/wbtask/list?sort=MEM+%25&dir=desc&inspect=310", nil))
	if recMem.Code != http.StatusOK {
		t.Fatalf("GET /api/apps/wbtask/list status = %d", recMem.Code)
	}
	memBody := recMem.Body.String()
	if !strings.Contains(memBody, "Process Inspector — PID 310 (firefox)") || !strings.Contains(memBody, "MEM % [v]") {
		t.Fatalf("expected MEM sort indicator and PID 310 inspector:\n%s", memBody)
	}
	idxFirefox := strings.Index(memBody, "<td>310</td>")
	idxGo := strings.Index(memBody, "<td>204</td>")
	if idxFirefox < 0 || idxGo < 0 || idxFirefox > idxGo {
		t.Fatalf("expected PID 310 (18.7%% MEM) before PID 204 (3.1%% MEM)")
	}

	// Signal action (POST)
	recSig := httptest.NewRecorder()
	handler.ServeHTTP(recSig, httptest.NewRequest(http.MethodPost, "/api/apps/wbtask/signal?pid=310&sig=TERM", nil))
	if recSig.Code != http.StatusOK || !strings.Contains(recSig.Body.String(), "Sent SIGTERM to PID 310") {
		t.Fatalf("POST /api/apps/wbtask/signal failed: %d %s", recSig.Code, recSig.Body.String())
	}
	if signaledPID != 310 || signaledSig != syscall.SIGTERM {
		t.Fatalf("expected SIGTERM to 310, got pid=%d sig=%v", signaledPID, signaledSig)
	}
}
