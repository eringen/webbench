package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func TestDockerMissing(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	if got := renderDocker(context.Background(), "", "").Render(); got != "docker not installed" {
		t.Fatalf("unexpected message %q", got)
	}
}

func TestDockerActions(t *testing.T) {
	for _, action := range []string{"start", "stop", "remove-image", "prune"} {
		args, err := dockerActionArgs("desktop-linux", action, strings.Repeat("a", 64))
		if err != nil || len(args) < 4 || args[0] != "--context" || args[1] != "desktop-linux" {
			t.Fatalf("%s: %v %v", action, args, err)
		}
	}
	for _, action := range []string{"start", "stop", "remove-image", "exec"} {
		if _, err := dockerActionArgs("default", action, "--privileged"); err == nil {
			t.Fatalf("accepted invalid action or ID: %s", action)
		}
	}
}

func fakeDocker(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	script := `#!/bin/sh
if [ "$1 $2" = "context ls" ]; then
 echo '{"Name":"test","DockerEndpoint":"unix:///test.sock","Current":true}'
 exit
fi
if [ "$1 $2" != "--context test" ]; then exit 1; fi
shift 2
case "$1 $2" in
 "container ls")
 echo '{"ID":"aaaaaaaaaaaa","Names":"<server>","Image":"demo:latest","State":"running","Status":"Up 2 hours","Size":"12kB (virtual 10MB)"}'
 echo '{"ID":"bbbbbbbbbbbb","Names":"worker","Image":"demo:latest","State":"exited","Status":"Exited","Size":"4kB (virtual 10MB)"}'
 ;;
 "stats --all")
 if [ "$DOCKER_TEST_STATS_FAIL" = "1" ]; then echo "stats unavailable" >&2; exit 1; fi
 echo '{"ID":"aaaaaaaaaaaa","CPUPerc":"2.50%","MemUsage":"64MiB / 1GiB","MemPerc":"6.25%"}'
 ;;
 "image ls")
 echo '{"ID":"sha256:cccccccccccc","Repository":"demo","Tag":"latest","Size":"10MB"}'
 ;;
 "container start"|"container stop"|"image rm"|"system prune")
 echo "$*" > "$DOCKER_TEST_ACTION"
 echo completed
 ;;
 *) exit 2 ;;
esac
`
	if err := os.WriteFile(filepath.Join(dir, "docker"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	actionFile := filepath.Join(dir, "action")
	t.Setenv("DOCKER_TEST_ACTION", actionFile)
	return actionFile
}

func TestDockerHandler(t *testing.T) {
	actionFile := fakeDocker(t)
	for _, action := range []string{"start", "stop", "remove-image", "prune"} {
		req := httptest.NewRequest(http.MethodPost, dockerURL("test", action, "aaaaaaaaaaaa"), nil)
		req = req.WithContext(context.WithValue(req.Context(), authCtxKey{}, &AuthSession{UID: strconv.Itoa(os.Geteuid())}))
		rec := httptest.NewRecorder()
		dockerHandler(rec, req)
		if rec.Code != 200 {
			t.Fatalf("%s: %d %s", action, rec.Code, rec.Body.String())
		}
		if !strings.Contains(rec.Body.String(), "Completed.") {
			t.Fatal(rec.Body.String())
		}
		data, err := os.ReadFile(actionFile)
		if err != nil || len(data) == 0 {
			t.Fatalf("action failed: %v", err)
		}
	}
	html := renderDocker(context.Background(), "test", "").Render()
	for _, want := range []string{"&lt;server&gt;", "worker", "Containers (2)", "Images (1)", ">Start<", ">Stop<", ">Remove<", ">Prune<", "confirm:", "2.50%", "64MiB / 1GiB", "6.25%", "12kB (virtual 10MB)", "Image size", "10MB"} {
		if !strings.Contains(html, want) {
			t.Errorf("missing %q in rendered app", want)
		}
	}
	req := httptest.NewRequest(http.MethodPost, dockerURL("test", "prune", ""), nil)
	rec := httptest.NewRecorder()
	dockerHandler(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("unauthenticated action returned %d", rec.Code)
	}
}

func TestDockerStatsFailurePreservesControls(t *testing.T) {
	fakeDocker(t)
	t.Setenv("DOCKER_TEST_STATS_FAIL", "1")
	html := renderDocker(context.Background(), "test", "").Render()
	for _, want := range []string{"Resource statistics unavailable", "Unavailable", ">Stop<", ">Start<", "10MB"} {
		if !strings.Contains(html, want) {
			t.Errorf("missing %q", want)
		}
	}
}
