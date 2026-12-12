package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestChromiumLaunchKeepsIsolation(t *testing.T) {
	root := t.TempDir()
	binary := filepath.Join(root, "fake-chromium")
	argsFile := filepath.Join(root, "args")
	profile := filepath.Join(root, "profile")
	if err := os.Mkdir(profile, 0700); err != nil {
		t.Fatal(err)
	}
	lock := filepath.Join(profile, "SingletonLock")
	if err := os.Symlink("another-host-999999", lock); err != nil {
		t.Fatal(err)
	}
	t.Setenv("WB_CHROMIUM_TEST_ARGS", argsFile)
	if err := os.WriteFile(binary, []byte("#!/bin/sh\nprintf '%s\\n' \"$@\" > \"$WB_CHROMIUM_TEST_ARGS\"\nexit 1\n"), 0700); err != nil {
		t.Fatal(err)
	}
	if _, _, err := launchChromiumAttempt(binary, 9222, 960, 560, profile, ""); err == nil {
		t.Fatal("fake browser must fail startup")
	}
	if _, err := os.Lstat(lock); err != nil {
		t.Fatal("startup removed another profile owner's lock")
	}
	data, err := os.ReadFile(argsFile)
	if os.Geteuid() == 0 {
		if err == nil {
			t.Fatal("root launched a browser")
		}
		return
	}
	if err != nil {
		t.Fatal(err)
	}
	args := string(data)
	if strings.Contains(args, "--no-sandbox") || strings.Contains(args, "--remote-allow-origins=*") {
		t.Fatalf("unsafe Chromium flags: %s", args)
	}
	if !strings.Contains(args, "--remote-allow-origins=http://127.0.0.1\n") || !strings.Contains(args, "--user-data-dir="+profile) {
		t.Fatalf("missing isolation: %s", args)
	}
	if _, _, err := launchChromiumAttempt(binary, 9222, 960, 560, "", ""); err == nil {
		t.Fatal("default browser profile allowed")
	}
}

func TestChromiumOwnershipAndSessionLimit(t *testing.T) {
	oldStart := startChromiumSession
	starts := 0
	startChromiumSession = func(id, token, uid, url string, w, h int) (*chromiumSession, error) {
		starts++
		return &chromiumSession{ID: id, OwnerToken: token, OwnerUID: uid}, nil
	}
	t.Cleanup(func() { startChromiumSession = oldStart })
	a, err := createAuthSession(mustTestOwnerUser(t))
	if err != nil {
		t.Fatal(err)
	}
	defer destroySession(a.Token)
	b, err := createAuthSession(mustTestOwnerUser(t))
	if err != nil {
		t.Fatal(err)
	}
	defer destroySession(b.Token)
	first, err := getOrStartChromiumSession(a, "one", "", 960, 560)
	if err != nil {
		t.Fatal(err)
	}
	again, err := getOrStartChromiumSession(a, "one", "", 960, 560)
	if err != nil || first != again || starts != 1 {
		t.Fatal("reconnecting launched another process")
	}
	if _, err := getOrStartChromiumSession(b, "one", "", 960, 560); err == nil {
		t.Fatal("foreign session accessed browser")
	}
	if _, err := getOrStartChromiumSession(a, "two", "", 960, 560); err == nil {
		t.Fatal("shared profile allowed concurrent owner")
	}
	destroySession(a.Token)
	if _, err := getOrStartChromiumSession(a, "three", "", 960, 560); err == nil {
		t.Fatal("logged-out session started browser")
	}
	if _, err := getOrStartChromiumSession(b, "two", "", 960, 560); err != nil {
		t.Fatalf("logout did not release browser: %v", err)
	}
}

func TestChromiumLogoutDuringStartup(t *testing.T) {
	oldStart := startChromiumSession
	defer func() { startChromiumSession = oldStart }()
	a, err := createAuthSession(mustTestOwnerUser(t))
	if err != nil {
		t.Fatal(err)
	}
	defer destroySession(a.Token)
	var created *chromiumSession
	startChromiumSession = func(id, token, uid, url string, w, h int) (*chromiumSession, error) {
		created = &chromiumSession{ID: id, OwnerToken: token, OwnerUID: uid}
		destroySession(token)
		return created, nil
	}
	if _, err := getOrStartChromiumSession(a, "canceled", "", 960, 560); err == nil {
		t.Fatal("logged-out startup was published")
	}
	if !created.closed || getChromiumSession("canceled") != nil {
		t.Fatal("canceled startup leaked process")
	}
}

func TestShellCapacityBeforeProcessCreation(t *testing.T) {
	a, err := createAuthSession(mustTestOwnerUser(t))
	if err != nil {
		t.Fatal(err)
	}
	defer destroySession(a.Token)
	ptySessionsMu.Lock()
	old := ptySessions
	ptySessions = map[string]*ShellSession{}
	for i := 0; i < 8; i++ {
		ptySessions[string(rune('a'+i))] = &ShellSession{OwnerToken: a.Token}
	}
	ptySessionsMu.Unlock()
	defer func() { ptySessionsMu.Lock(); ptySessions = old; ptySessionsMu.Unlock() }()
	if _, err := getOrStartShellSession(a, "extra", "", ""); err == nil {
		t.Fatal("terminal limit allowed another process")
	}
}

func TestLimitedBufferConsumesFullWrite(t *testing.T) {
	buf := &limitedBuffer{max: 3}
	if n, err := buf.Write([]byte("12345")); n != 5 || err != nil {
		t.Fatalf("incorrect writer result: %d %v", n, err)
	}
	if buf.String() != "123" {
		t.Fatal("buffer exceeded limit")
	}
}
