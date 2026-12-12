package wbui

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestGadToolsWidgetsAndRegistry(t *testing.T) {
	reg := NewRegistry()
	reg.Register(&App{
		ID:      "demo",
		Name:    "DemoApp",
		Icon:    "prefs",
		Width:   500,
		Height:  320,
		Comment: "Unit test app",
		Render: func(r *http.Request) Node {
			return Tabs("t1",
				Tab{
					Key:   "main",
					Label: "Main",
					Content: Form("f1",
						BevelBox("Settings",
							Field("Host", StringInput("in-host", "host", "amiga", "")),
							Field("Mode", Cycle("cyc-1", "mode", []string{"PAL", "NTSC"}, "NTSC")),
							Checkbox("chk-1", "dots", "Show Dots", true),
							MX("mx-1", "boot", []MXOption{{Value: "gui", Label: "GUI"}, {Value: "cli", Label: "CLI"}}, "gui"),
							Slider("sl-1", "vol", 0, 64, 48),
							Gauge(75, "75% used"),
						),
						SubmitButton("Save", "out-1", "f1", "/api/apps/demo/save"),
						Receiver("out-1", Readout("Idle", false)),
					),
				},
			)
		},
		Actions: map[string]ActionFunc{
			"save": func(w http.ResponseWriter, r *http.Request) Node {
				SetTrigger(w, "status text: Saved")
				return Readout("host="+r.FormValue("host")+",mode="+r.FormValue("mode"), true)
			},
		},
	})

	mux := http.NewServeMux()
	reg.Mount(mux, "/api/apps")

	// 1. Test initial GET /api/apps/demo render
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/apps/demo", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/apps/demo status = %d", rec.Code)
	}
	html := rec.Body.String()
	for _, want := range []string{
		`ui-tab: main`,
		`ui-cycle: next`,
		`data-index="1"`,
		`ui-check: toggle`,
		`ui-mx: gui`,
		`post: /api/apps/demo/save with: f1 apply: inner`,
		`width:75%`,
	} {
		if !strings.Contains(html, want) {
			t.Fatalf("rendered HTML missing %q:\n%s", want, html)
		}
	}

	// 2. Test POST /api/apps/demo/save action & X-TalkDOM-Trigger
	form := url.Values{"host": {"nixos"}, "mode": {"PAL"}}
	reqPost := httptest.NewRequest(http.MethodPost, "/api/apps/demo/save", strings.NewReader(form.Encode()))
	reqPost.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	recPost := httptest.NewRecorder()
	mux.ServeHTTP(recPost, reqPost)
	if recPost.Code != http.StatusOK || !strings.Contains(recPost.Body.String(), "host=nixos,mode=PAL") {
		t.Fatalf("POST action failed: %d %s", recPost.Code, recPost.Body.String())
	}

	// 3. Test FormSubmit + NativeSubmitButton markup
	fHTML := FormSubmit("f2", Submit("out2", "f2", "/api/apps/demo/save"), NativeSubmitButton("Publish", "action", "publish")).Render()
	if !strings.Contains(fHTML, `sender-submit="out2 post: /api/apps/demo/save with: f2 apply: inner"`) || !strings.Contains(fHTML, `type="submit" class="wb-btn" name="action" value="publish"`) {
		t.Fatalf("unexpected FormSubmit markup: %s", fHTML)
	}
	if recPost.Header().Get("X-TalkDOM-Trigger") != "status text: Saved" {
		t.Fatalf("unexpected trigger header: %q", recPost.Header().Get("X-TalkDOM-Trigger"))
	}

	// 3. Test filesystem.md Apps drawer emission
	var md strings.Builder
	reg.WriteFilesystemDrawer(&md, "/api/apps")
	if !strings.Contains(md.String(), "## Drawer: Apps") || !strings.Contains(md.String(), "- winurl: /api/apps/demo") {
		t.Fatalf("unexpected filesystem.md drawer:\n%s", md.String())
	}
}

func TestConfirmSanitizationAndActionBodyLimit(t *testing.T) {
	expr := Confirm("desktop", "Kill foo; status post: /api/fs/op?op=delete | evil\nline?", "wbtask-root post: /ok apply: inner")
	if strings.Contains(expr, ";") {
		t.Fatalf("Confirm leaked semicolon delimiter: %q", expr)
	}
	if strings.Count(expr, "|") != 1 {
		t.Fatalf("Confirm leaked extra pipe delimiter: %q", expr)
	}
	if strings.ContainsAny(expr, "\r\n") {
		t.Fatalf("Confirm leaked newline: %q", expr)
	}

	reg := NewRegistry()
	reg.Register(&App{
		ID:   "big",
		Name: "Big",
		Actions: map[string]ActionFunc{
			"submit": func(w http.ResponseWriter, r *http.Request) Node {
				return Text("ok")
			},
		},
	})
	mux := http.NewServeMux()
	reg.Mount(mux, "/api/apps")

	oversized := "x=" + strings.Repeat("a", (4<<20)+1024)
	req := httptest.NewRequest(http.MethodPost, "/api/apps/big/submit", strings.NewReader(oversized))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("expected 413 for oversized action body, got %d (%s)", rec.Code, rec.Body.String())
	}
}
