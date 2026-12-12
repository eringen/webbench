# AGENTS.md — Webbench 3.1 UI Styling & Framework Consistency Guide

This document defines the mandatory UI styling, visual tokens, and framework conventions for **Webbench 3.1**. Every desktop surface, built-in app, requester dialog, and SDK component must follow these rules so the entire system looks and behaves like a cohesive **AmigaOS 3.1 (Intuition V40 / GadTools)** desktop.

---

## 1. Visual Design Principles

- **Strict AmigaOS 3.1 aesthetic**: Flat 4-color pen palette, sharp 90-degree corners (`border-radius: 0`), pixel-crisp 1px/2px 3D bevels, and native 16px Topaz bitmap typography.
- **No modern web styling**: Never add rounded corners, soft drop shadows, CSS blur/glassmorphism, smooth gradients, transitions/animations, or system sans-serif fonts.
- **Both themes must work**: All UI elements must render cleanly in both the default **Classic 3.1** palette and the **Dark ("Ember")** palette (`:root[data-theme="dark"]`).

---

## 2. Color Tokens (Never Hardcode Colors)

All colors are defined in `webbench.css` (`:root` and `:root[data-theme="dark"]`). **Always use semantic CSS custom properties** — never hardcode hex or RGB values in component CSS, Go HTML, or inline styles.

| Token | Classic 3.1 | Dark ("Ember") | Role |
| --- | --- | --- | --- |
| `--wb-gray` | `#aaaaaa` | `#2a2220` | Panel, window, button, and bevelbox fill |
| `--wb-white` | `#ffffff` | `#6e4130` | Top/left highlight bevel ("shine" pen) |
| `--wb-black` | `#000000` | `#0b0807` | Right/bottom shadow bevel & frame lines |
| `--wb-fill` | `#6688bb` | `#a8402a` | Active titlebars, active tabs, pressed buttons, selected icons/rows, gauge fill |
| `--wb-fill-text` | `#ffffff` | `#fff1de` | Text/glyphs rendered on `--wb-fill` or `--wb-ink` |
| `--wb-text` | `#000000` | `#e6c7a4` | Primary text and outlines |
| `--wb-field` | `#ffffff` | `#191312` | High-contrast input focus, listview, document view, and white readout background |
| `--wb-ink` | `#000000` | `#c4502c` | Menu hover highlight, alert banner fill, inverted terminal cells |
| `--wb-accent` | `#6688bb` | `#f08a3c` | Caret color and shell command emphasis |
| `--wb-desktop` | `#aaaaaa` | `#141010` | Desktop screen surface |
| `--wb-dim` | `#555555` | `#8a7462` | Disabled buttons and dimmed terminal text |
| `--wb-ico-k/w/g/b` | 4-color pens | Ember pens | Pixel-art SVG icon and clock fills/strokes |

---

## 3. Bevel, Border & Surface Rules

Use only the three authentic AmigaOS 3.1 bevel patterns:

1. **Raised gadget** (`.wb-btn`, `.wb-mini-btn`, `.wb-cycle`, `.wb-tab-btn`, `.wb-gadget`, `.wb-window`):
   - `border-top` & `border-left`: `var(--wb-white)`
   - `border-right` & `border-bottom`: `var(--wb-black)`
   - Optional crisp outer frame: `outline: 1px solid var(--wb-text)`
   - Active/pressed state flips the bevel (`black` top/left, `white` right/bottom) and fills with `var(--wb-fill)` + `var(--wb-fill-text)`.
2. **Recessed display / list** (`.wb-readout`, `.wb-listview`, `.wb-doc-view`, `.wb-picker-list`, `.wb-checkbox-box`, `.wb-gauge`):
   - `border-top` & `border-left`: `var(--wb-black)`
   - `border-right` & `border-bottom`: `var(--wb-white)`
3. **Double-ridge frame** (`.wb-bevelbox`, `.wb-string-wrap` + `.wb-string`, `.wb-ereq-text`):
   - Outer bevel + inner opposing bevel (`box-shadow: inset 1px 1px 0 var(--wb-white), inset -1px -1px 0 var(--wb-black)` or wrapper `.wb-string-wrap` around `.wb-string`).
   - **Never** render a bare `<input class="wb-string">` without wrapping it in `<div class="wb-string-wrap">`.

---

## 4. Typography & Scrollbars

- **Font**: Always use `var(--wb-font)` (`'TopazPlus A1200', 'Topaz A1200', monospace`) at `16px` / `line-height: 16px`, `font-weight: 400`, with font smoothing disabled (`-webkit-font-smoothing: none`, `font-synthesis: none`).
- Ensure form elements (`button`, `input`, `select`, `output`, `textarea`, `pre`, `code`, `kbd`, `th`, `strong`) inherit `var(--wb-font)` and `16px` metrics.
- Any new scrollable container must use the shared Amiga Workbench 3.1 scrollbar styling defined in `webbench.css` (`16px` dithered checkerboard track, raised 3D beveled thumb, and beveled pixel chevron arrows; top-level `.wb-window` frames use live interactive `18px` Workbench 3.1 border scrollbars).

---

## 5. Mouse Cursor Standards

All cursors are defined in `ui/webbench-ui.css` as pixel-crisp (`shape-rendering='crispEdges'`) 16×16 AmigaOS 3.1 sprites using the classic 3-color sprite palette (`#EE4444` red, `#FFCCAA` cream highlight, `#000000` black shadow):

- `--wb-arrow-cursor` (hotspot `0 0`): Default desktop, windows, buttons, icons, menus, links, selects, disabled buttons, read-only inputs, sliders, dialogs.
- `--wb-text-cursor` (hotspot `11 11`): Editable `input`, `textarea`, and `.wb-term-screen`.
- `--wb-nwse-resize-cursor` (hotspot `12 12`): `.wb-resize-handle`.

**Rules**:
- Always pair `var(--wb-*-cursor)` with a CSS fallback keyword (e.g., `cursor: var(--wb-arrow-cursor), pointer;`).
- Never let native OS pointer/hand/I-beam cursors leak onto custom interactive elements.

---

## 6. Framework Architecture (`pkg/wbui` + `ui/` + `talkDOM`)

Webbench has a single unified UI stack:

| Layer | Files | Responsibility |
| --- | --- | --- |
| Desktop shell & theme | `webbench.css`, `index.html`, `login.html`, `wb.js` | Topbar, menus, desktop icons, Intuition window chrome, MultiView, PTY shell, theme tokens |
| GadTools UI library | `ui/webbench-ui.css`, `ui/webbench-ui.js` | Layout primitives, GadTools widgets, system dialogs (`wbDialogs`), window manager, talkDOM methods |
| Go UI SDK | `pkg/wbui/wbui.go` | Server-side composable Go builders, `wbui.App` & `wbui.Registry`, talkDOM message helpers |

### Building Apps with `pkg/wbui`
- **Always compose apps from `pkg/wbui` builders** (`VBox`, `HBox`, `Grid2`, `Field`, `BevelBox`, `Tabs`, `Form`, `Button`, `SubmitButton`, `StringInput`, `Cycle`, `Checkbox`, `MX`, `Slider`, `Gauge`, `Readout`, `Listview`, `ListviewNodes`, `AlertBanner`, `Receiver`, `PollReceiver`).
- **Avoid `wbui.Raw(...)`** unless attaching a specific client hook (like `data-*` attributes) that has no SDK helper — and even then, always use standard `.wb-*` classes (`wb-vbox`, `wb-hbox`, `wb-bevelbox`, `wb-field`, `wb-string-wrap`, `wb-string`, `wb-btn`, `wb-readout`, `wb-doc-view`).
- **Standard App Anatomy**:
  1. Top-level `wbui.VBox(...)` (or `wbui.Tabs(...)` / `wbui.Receiver(...)`).
  2. Group related controls inside `wbui.BevelBox("Section Title", ...)` using `wbui.Field("Label", control)` for aligned label/control rows.
  3. Place primary actions in a horizontal `wbui.HBox(...)` of `wbui.Button` / `wbui.SubmitButton` (never stack full-width buttons vertically).
  4. Display status messages, help hints, or command results in `wbui.Readout(text, whiteBg)` or a `wbui.BevelBox` containing a recessed `.wb-doc-view` / `wbui.Listview`.
  5. Use `wbui.AlertBanner(...)` for errors or unavailable-service warnings.
- **App Registration**:
  1. Register every new `*wbui.App` in `buildAppRegistry()` in `apps.go` (auto-mounts `/api/apps/<id>` and publishes to the `Apps` drawer).
  2. Add a corresponding entry to the `Tools` dropdown menu in `index.html` so all SDK apps are accessible from both the `Apps` drawer and the `Tools` menu.

### Client Interactivity & Dialogs
- **Prefer declarative talkDOM** (`sender`, `receiver`, `sender-dblclick`, `sender-submit`, `post:with:apply:`, `X-TalkDOM-Trigger`) over ad-hoc event listeners.
- **Never use native browser dialogs** (`window.alert`, `window.confirm`, `window.prompt`). Always use:
  - `wbui.Confirm(...)` in talkDOM expressions, or
  - `window.wbDialogs.alert()`, `.confirm()`, `.prompt()`, `.pickPath()` in JS.
- **All `<dialog class="wb-ereq">` requesters** must include `.wb-ereq-titlebar` with `.wb-ereq-drag` + `<span class="wb-depth-mark wb-gadget wb-gadget-depth" aria-hidden="true"><span class="wb-glyph-depth"></span></span>`, `.wb-ereq-body`, `.wb-ereq-gadgets` with `.wb-btn` buttons, and `enableRequesterDrag(dialog)`.

### Icons & Clicking
- Desktop and drawer icons use 2-state pixel-art SVG symbols (`#ico-<name>-0` and `#ico-<name>-1`, `viewBox="0 0 28 19"`).
- Keep `pointer-events: none` on `.wb-icon > *` so swapping normal/selected SVG states on click 1 never interrupts `dblclick`.
- Paths encoded with Go's `url.QueryEscape` encode spaces as `+`; always decode `+` back to space before `decodeURIComponent` in JS.
- Keep focus-visible outlines (`.wb-btn:focus-visible`, etc.) and `Enter` key activation working on keyboard-focused controls and icons.

---

## 7. Pre-Completion Consistency Checklist

Before finishing any UI change:
- [ ] Uses only `--wb-*` color tokens (no hardcoded colors) and works in both Classic and Dark themes.
- [ ] Uses Topaz 16px metrics, zero border-radius, and authentic Amiga 3.1 bevels.
- [ ] Uses Amiga 3.1 mouse cursors (`--wb-arrow-cursor`, `--wb-text-cursor`, `--wb-nwse-resize-cursor`) on all interactive states including `:disabled` and `[readonly]`.
- [ ] Built with `pkg/wbui` primitives and consistent `.wb-*` classes; no unstyled raw `<select>`, `<pre>`, `<input>`, or `<output>` elements.
- [ ] Uses `wbDialogs` / talkDOM `confirm:` instead of native browser dialogs.
- [ ] Verified with `go test ./...` and `go build`.
