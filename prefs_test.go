package main

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
)

func TestWorkbenchPrefsDrawerAndEditors(t *testing.T) {
	tmpDir := t.TempDir()
	fsPath := filepath.Join(tmpDir, "filesystem.md")
	cwd, _ := mustGetwd(), ""
	handler := withTestAuth(t, newHandler(fsPath, cwd))

	// Generate filesystem.md via /api/rescan
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/rescan", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Prefs") {
		t.Fatalf("expected Prefs drawer icon on desktop: status=%d body=%s", rec.Code, rec.Body.String())
	}

	// Open Prefs drawer and verify all 8 Workbench 3.1 Prefs icons appear
	recOpen := httptest.NewRecorder()
	handler.ServeHTTP(recOpen, httptest.NewRequest(http.MethodGet, "/api/open?path=Prefs", nil))
	if recOpen.Code != http.StatusOK {
		t.Fatalf("GET /api/open?path=Prefs status = %d", recOpen.Code)
	}
	drawerHTML := recOpen.Body.String()
	for _, want := range []string{"Palette", "WBPattern", "Font", "Pointer", "ScreenMode", "IControl", "Time", "Sound", "#ico-prefs-palette-0", "#ico-prefs-pointer-0"} {
		if !strings.Contains(drawerHTML, want) {
			t.Errorf("Prefs drawer missing %q", want)
		}
	}

	// Open Palette Prefs window directly via /api/open?path=Prefs/Palette
	recPalWin := httptest.NewRecorder()
	handler.ServeHTTP(recPalWin, httptest.NewRequest(http.MethodGet, "/api/open?path=Prefs/Palette", nil))
	if recPalWin.Code != http.StatusOK || !strings.Contains(recPalWin.Body.String(), "prefs-palette-form") {
		t.Fatalf("failed to open Palette prefs window: %d %s", recPalWin.Code, recPalWin.Body.String())
	}

	// Test POST actions emit X-TalkDOM-Trigger with wb-prefs:
	for _, tc := range []struct {
		endpoint string
		form     url.Values
		wantSub  string
	}{
		{"/api/prefs/palette/save", url.Values{"palette": {"wb13"}}, `"palette":"wb13"`},
		{"/api/prefs/wbpattern/use", url.Values{"desktop_pattern": {"50% Dither"}, "window_pattern": {"Grid"}, "backdrop": {"true"}}, `"desktopPattern":"dither"`},
		{"/api/prefs/font/save", url.Values{"font_family": {"Topaz A1200"}, "font_size": {"18px (Large)"}}, `"fontSize":18`},
		{"/api/prefs/pointer/save", url.Values{"pointer_style": {"wb13"}, "pointer_size": {"Large (30px)"}}, `"pointerStyle":"wb13"`},
		{"/api/prefs/screenmode/save", url.Values{"show_membar": {"false"}, "show_stripes": {"true"}, "icon_spacing": {"Compact"}}, `"iconSpacing":"compact"`},
		{"/api/prefs/time/save", url.Values{"clock_24h": {"false"}, "clock_seconds": {"true"}, "clock_date": {"true"}}, `"clock24h":false`},
		{"/api/prefs/sound/save", url.Values{"display_beep": {"true"}, "audio_beep": {"true"}, "beep_pitch": {"660"}, "beep_volume": {"50"}}, `"beepPitch":660`},
	} {
		req := httptest.NewRequest(http.MethodPost, tc.endpoint, strings.NewReader(tc.form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("POST %s status=%d body=%s", tc.endpoint, w.Code, w.Body.String())
		}
		trig := w.Header().Get("X-TalkDOM-Trigger")
		decoded, _ := url.PathUnescape(trig)
		if !strings.Contains(trig, "desktop wb-prefs: ") || !strings.Contains(decoded, tc.wantSub) {
			t.Errorf("POST %s unexpected X-TalkDOM-Trigger: %q (decoded: %q)", tc.endpoint, trig, decoded)
		}
	}
}
