package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWBCodeIsolatedSettingsAndHostFilesystem(t *testing.T) {
	origRoot := projectRoot
	tmpRoot := t.TempDir()
	projectRoot = tmpRoot
	t.Cleanup(func() { projectRoot = origRoot })

	wsDir := filepath.Join(tmpRoot, "workspace")
	if err := os.MkdirAll(filepath.Join(wsDir, "src"), 0755); err != nil {
		t.Fatal(err)
	}
	sampleFile := filepath.Join(wsDir, "src", "main.go")
	if err := os.WriteFile(sampleFile, []byte("package main\nfunc main() { println(\"hello wbcode\") }\n"), 0644); err != nil {
		t.Fatal(err)
	}

	fsPath := filepath.Join(tmpRoot, "filesystem.md")
	handler := withTestAuth(t, newHandler(fsPath, ""))

	// 1. Settings stay isolated in <projectRoot>/wbcode/config/settings.json
	postSet := httptest.NewRequest(http.MethodPost, "/api/wbcode/settings", strings.NewReader(`{"tabSize":4,"insertSpaces":true,"wordWrap":true,"lineNumbers":true,"autoSave":true,"showHidden":false}`))
	recSet := httptest.NewRecorder()
	handler.ServeHTTP(recSet, postSet)
	if recSet.Code != http.StatusOK {
		t.Fatalf("POST /api/wbcode/settings failed: %d %s", recSet.Code, recSet.Body.String())
	}
	if !fileExists(filepath.Join(tmpRoot, "wbcode", "config", "settings.json")) {
		t.Fatal("expected isolated settings.json under ./wbcode/config/")
	}
	var gotCfg wbCodeSettings
	if err := json.Unmarshal(recSet.Body.Bytes(), &gotCfg); err != nil || gotCfg.TabSize != 4 || gotCfg.Shell != "fish (project-local)" {
		t.Fatalf("unexpected settings response: %+v (%v)", gotCfg, err)
	}

	// 1b. Last session data (tabs, drafts, cursor, scroll, search) persists in <projectRoot>/wbcode/data/state.json
	statePayload := `{"workspace":"` + wsDir + `","openFiles":["` + sampleFile + `"],"active":"` + sampleFile + `","expanded":["` + wsDir + `"],"termOpen":false,"sideTab":"search","searchQuery":"hello","drafts":{"` + sampleFile + `":"unsaved draft"},"cursor":{"` + sampleFile + `":12},"scroll":{"` + sampleFile + `":48}}`
	recStPost := httptest.NewRecorder()
	handler.ServeHTTP(recStPost, httptest.NewRequest(http.MethodPost, "/api/wbcode/state", strings.NewReader(statePayload)))
	if recStPost.Code != http.StatusNoContent {
		t.Fatalf("POST /api/wbcode/state failed: %d", recStPost.Code)
	}
	if !fileExists(filepath.Join(tmpRoot, "wbcode", "data", "state.json")) {
		t.Fatal("expected isolated state.json under ./wbcode/data/")
	}
	recStGet := httptest.NewRecorder()
	handler.ServeHTTP(recStGet, httptest.NewRequest(http.MethodGet, "/api/wbcode/state", nil))
	var gotSt wbCodeState
	if err := json.Unmarshal(recStGet.Body.Bytes(), &gotSt); err != nil || gotSt.Active != sampleFile || gotSt.SideTab != "search" || gotSt.TermOpen == nil || *gotSt.TermOpen || gotSt.Drafts[sampleFile] != "unsaved draft" || gotSt.Cursor[sampleFile] != 12 || gotSt.Scroll[sampleFile] != 48 || gotSt.SearchQuery != "hello" {
		t.Fatalf("unexpected restored state: %+v (%v)", gotSt, err)
	}

	// 2. Host filesystem tree listing
	recTree := httptest.NewRecorder()
	handler.ServeHTTP(recTree, httptest.NewRequest(http.MethodGet, "/api/wbcode/tree?path="+url.QueryEscape(wsDir), nil))
	if recTree.Code != http.StatusOK || !strings.Contains(recTree.Body.String(), `"name":"src"`) {
		t.Fatalf("GET /api/wbcode/tree failed: %d %s", recTree.Code, recTree.Body.String())
	}

	// 3. Read & write host file
	recRead := httptest.NewRecorder()
	handler.ServeHTTP(recRead, httptest.NewRequest(http.MethodGet, "/api/wbcode/file?path="+url.QueryEscape(sampleFile), nil))
	if recRead.Code != http.StatusOK || !strings.Contains(recRead.Body.String(), "hello wbcode") {
		t.Fatalf("GET /api/wbcode/file failed: %d %s", recRead.Code, recRead.Body.String())
	}
	recWrite := httptest.NewRecorder()
	handler.ServeHTTP(recWrite, httptest.NewRequest(http.MethodPost, "/api/wbcode/file?path="+url.QueryEscape(sampleFile), strings.NewReader("package main\n// updated by wbcode\n")))
	if recWrite.Code != http.StatusOK {
		t.Fatalf("POST /api/wbcode/file failed: %d %s", recWrite.Code, recWrite.Body.String())
	}
	updated, _ := os.ReadFile(sampleFile)
	if !strings.Contains(string(updated), "updated by wbcode") {
		t.Fatalf("host file not updated: %q", string(updated))
	}

	// 4. Workspace search
	recSearch := httptest.NewRecorder()
	handler.ServeHTTP(recSearch, httptest.NewRequest(http.MethodGet, "/api/wbcode/search?workspace="+url.QueryEscape(wsDir)+"&q=updated", nil))
	if recSearch.Code != http.StatusOK || !strings.Contains(recSearch.Body.String(), "src/main.go") {
		t.Fatalf("GET /api/wbcode/search failed: %d %s", recSearch.Code, recSearch.Body.String())
	}

	// 5. App render + embedded ui/wbcode.js + integrated local fish terminal
	recApp := httptest.NewRecorder()
	handler.ServeHTTP(recApp, httptest.NewRequest(http.MethodGet, "/api/apps/wbcode", nil))
	if recApp.Code != http.StatusOK || !strings.Contains(recApp.Body.String(), "data-wbcode") || !strings.Contains(recApp.Body.String(), `data-term="wbcode-`) {
		t.Fatalf("GET /api/apps/wbcode failed: %d", recApp.Code)
	}
	recJS := httptest.NewRecorder()
	handler.ServeHTTP(recJS, httptest.NewRequest(http.MethodGet, "/ui/wbcode.js", nil))
	if recJS.Code != http.StatusOK || recJS.Body.Len() == 0 {
		t.Fatalf("embedded /ui/wbcode.js missing: status=%d len=%d", recJS.Code, recJS.Body.Len())
	}

	// 6. Auth gate blocks unauthenticated requests
	rawHandler := newHandler(fsPath, "")
	recUnauth := httptest.NewRecorder()
	rawHandler.ServeHTTP(recUnauth, httptest.NewRequest(http.MethodGet, "/api/wbcode/settings", nil))
	if recUnauth.Code != http.StatusUnauthorized && recUnauth.Code != http.StatusForbidden {
		t.Fatalf("expected 401/403 for unauthenticated /api/wbcode/settings, got %d", recUnauth.Code)
	}
}
