# Webbench 3.1 UI Library & SDK Guide

Webbench 3.1 ships with two complementary layers modeled after AmigaOS 3.1 **Intuition** and **GadTools**:

1. **Webbench UI Library** (`ui/webbench-ui.css` + `ui/webbench-ui.js`) — 4-color AmigaOS 3.1 CSS components and declarative **[talkDOM](https://talkdom.org)** widget methods (`ui-cycle:`, `ui-check:`, `ui-mx:`, `ui-tab:`) alongside native talkDOM form submission (`post:with:apply:`).
2. **Go UI SDK** (`pkg/wbui`) — Composable Go component builders, talkDOM message/trigger helpers, and an application registry (`wbui.Registry`) that mounts HTTP endpoints and publishes apps into `filesystem.md` automatically.

---

## 1. Quickstart: Build a Webbench App in Go (`pkg/wbui`)

Create an `*wbui.App` and register it on `appRegistry` (see [`apps.go`](./apps.go) for complete examples):

```go
package main

import (
	"net/http"
	"os/exec"
	"webbench/pkg/wbui"
)

func newNixGenerationsApp() *wbui.App {
	return &wbui.App{
		ID:      "nix-gen",
		Name:    "Nix Generations",
		Icon:    "prefs",
		Width:   620,
		Height:  380,
		Comment: "Manage NixOS system generations",
		Render: func(r *http.Request) wbui.Node {
			return wbui.Form("nix-form",
				wbui.BevelBox("Switch Configuration",
					wbui.Field("Flake Target", wbui.StringInput("flake", "flake", "/etc/nixos#amiga", "")),
					wbui.Field("Action", wbui.Cycle("nix-act", "action", []string{"test", "switch", "boot"}, "switch")),
					wbui.Checkbox("nix-impure", "impure", "Allow --impure evaluation", false),
				),
				wbui.HBox(
					wbui.SubmitButton("Run Action", "nix-out", "nix-form", "/api/apps/nix-gen/run"),
				),
				wbui.Receiver("nix-out", wbui.Readout("Ready.", false)),
			)
		},
		Actions: map[string]wbui.ActionFunc{
			"run": func(w http.ResponseWriter, r *http.Request) wbui.Node {
				act := r.FormValue("action")
				flake := r.FormValue("flake")
				out, _ := exec.Command("echo", "nixos-rebuild", act, "--flake", flake).CombinedOutput()
				wbui.SetTrigger(w, "status text: Executed nixos-rebuild")
				return wbui.Readout(string(out), true)
			},
		},
	}
}
```

Registering the app (`appRegistry.Register(newNixGenerationsApp())`) automatically:
- Serves the window UI at `GET /api/apps/nix-gen`
- Routes form/button actions to `POST /api/apps/nix-gen/<action>`
- Publishes the app icon inside the **`Apps`** drawer in [`filesystem.md`](./filesystem.md) (`- winurl: /api/apps/nix-gen`)

---

## 2. Go SDK Reference (`pkg/wbui`)

### Windows, Icons & Requesters (Intuition V40)
| Builder | Description |
| --- | --- |
| `wbui.Window(wbui.WindowSpec{...})` | Complete floating Intuition window with Close, Zoom, Depth, Scrollbar, and Resize gadgets |
| `wbui.EasyRequest(key, title, w, h, content)` | Modal-style Intuition dialog window with an `OK` gadget |
| `wbui.Icon(label, icon, path, realPath, sender, dblSender)` | 2-state pixel-art Amiga icon button |
| `wbui.IconGrid(icons...)` | Wrapping Amiga drawer icon container |
| `wbui.MiniButton(label, sender)` | Compact 3D sub-bar action gadget |
| `wbui.ClockWidget()` | Analog + digital 4-color Amiga clock widget |

### Layout & Containers
| Builder | Description |
| --- | --- |
| `wbui.VBox(children...)` | Vertical stack with 8px Amiga grid spacing |
| `wbui.HBox(children...)` | Horizontal toolbar/button row |
| `wbui.Grid2(children...)` | Two-column equal grid |
| `wbui.Field(label, control)` | Aligned GadTools `label + gadget` row |
| `wbui.BevelBox(title, children...)` | 3D recessed/raised Intuition group box with blue header badge |
| `wbui.Tabs(id, wbui.Tab{Key, Label, Content}...)` | Interactive folder tabs (`ui-tab:`) |
| `wbui.Form(id, children...)` | Form container serialized by `SubmitButton` |
| `wbui.Receiver(name, initial)` | Named talkDOM target (`receiver="..."`) |
| `wbui.PollReceiver(name, url, mode, interval, text)` | Auto-polling talkDOM receiver (`poll: 3s`) |

### GadTools 3.1 Widgets
| Builder | GadTools Kind | Description |
| --- | --- | --- |
| `wbui.Button(label, sender)` | `BUTTON_KIND` | Raised 3D Intuition action button |
| `wbui.SubmitButton(label, outRecv, formID, url)` | `BUTTON_KIND` | Serializes `formID` and POSTs to `url` via native talkDOM `post:with:apply:` |
| `wbui.StringInput(id, name, val, placeholder)` | `STRING_KIND` | Signature double-bevel Amiga text input |
| `wbui.Cycle(id, name, options, selected)` | `CYCLE_KIND` | Iconic `↻` cycle button advancing through `options` |
| `wbui.Checkbox(id, name, label, checked)` | `CHECKBOX_KIND` | Recessed 16×16 checkmark toggle |
| `wbui.MX(id, name, options, selected)` | `MX_KIND` | Mutual-exclusion radio group |
| `wbui.Slider(id, name, min, max, val)` | `SLIDER_KIND` | Dithered proportional range slider + live numeric value |
| `wbui.Gauge(percent, caption)` | `SCROLLER_KIND` | 50% dithered proportional usage bar (`0..100%`) |
| `wbui.Readout(text, whiteBg)` | `TEXT_KIND` | Sunken status/output display box |
| `wbui.Listview(columns, rows)` | `LISTVIEW_KIND` | Scrollable recessed multi-column table |
| `wbui.AlertBanner(text)` | `EasyRequest` | High-contrast Intuition alert banner |

### talkDOM Helpers
- `wbui.Send(receiver, selectorAndArgs)` — Builds a talkDOM message string
- `wbui.GetApply(receiver, url, mode)` — Builds `<receiver> get: <url> apply: <mode>`
- `wbui.Submit(outReceiver, formID, url)` — Builds `<outReceiver> post: <url> with: <formID> apply: inner`
- `wbui.Confirm(receiver, prompt, next)` — Wraps `next` behind `confirm:`
- `wbui.Pipe(steps...)` / `wbui.Chain(chains...)` — Joins steps with `|` or `;`
- `wbui.SetTrigger(w, chains...)` — Emits the `X-TalkDOM-Trigger` HTTP response header

---

## 3. Declarative HTML + talkDOM UI Library (`ui/`)

You can also author standalone HTML partials without Go using [`ui/webbench-ui.css`](./ui/webbench-ui.css) and [`ui/webbench-ui.js`](./ui/webbench-ui.js):

```html
<!-- Cycle Gadget -->
<button type="button" class="wb-cycle" receiver="mode-cyc"
        data-options="PAL|NTSC|Multiscan" data-index="0"
        sender="mode-cyc ui-cycle: next">
  <span class="wb-cycle-glyph">↻</span>
  <span class="wb-cycle-label">PAL</span>
  <input type="hidden" name="mode" value="PAL">
</button>

<!-- Checkbox Gadget -->
<button type="button" class="wb-checkbox-btn checked" receiver="chk-1"
        sender="chk-1 ui-check: toggle">
  <span class="wb-checkbox-box">x</span>
  <span>Enable FastFileSystem</span>
  <input type="hidden" name="ffs" value="true">
</button>

<!-- Submit Form via talkDOM -->
<button type="button" class="wb-btn"
        sender="output post: /api/save with: my-form apply: inner">
  Save
</button>
<div receiver="output"></div>
```

To expose any static or dynamic HTML endpoint as an application icon in [`filesystem.md`](./filesystem.md), add `- winurl:`:

```markdown
### File: My Custom Tool
- icon: tool
- winurl: /partials/my-tool.html
- width: 560
- height: 360
- comment: Custom declarative Webbench UI window
```
