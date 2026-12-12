// Package wbui provides an Intuition / GadTools UI SDK for building Webbench 3.1
// applications in Go on top of talkDOM (talkdom.org) and the Webbench UI library.
package wbui

import (
	"errors"
	"fmt"
	"html"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
)

var winSeq uint64

// NextWindowID returns a unique server-generated Intuition window element ID.
func NextWindowID() string {
	return fmt.Sprintf("w%d", atomic.AddUint64(&winSeq, 1))
}

// Node represents any renderable Webbench UI element or layout container.
type Node interface {
	Render() string
}

type htmlNode string

func (h htmlNode) Render() string { return string(h) }

// Raw wraps trusted HTML markup as a Node.
func Raw(markup string) Node { return htmlNode(markup) }

// Text escapes plain text into a safe HTML Node.
func Text(s string) Node { return htmlNode(html.EscapeString(s)) }

func renderAll(nodes []Node) string {
	var b strings.Builder
	for _, n := range nodes {
		if n != nil {
			b.WriteString(n.Render())
		}
	}
	return b.String()
}

func esc(s string) string { return html.EscapeString(s) }

// ---------- talkDOM Message & Trigger Builders ----------

// Send formats a single talkDOM message: "<receiver> <selectorAndArgs>".
func Send(receiver, selectorAndArgs string) string {
	return strings.TrimSpace(receiver) + " " + strings.TrimSpace(selectorAndArgs)
}

// GetApply builds "<receiver> get: <url> apply: <mode>".
func GetApply(receiver, url, mode string) string {
	if mode == "" {
		mode = "inner"
	}
	return fmt.Sprintf("%s get: %s apply: %s", receiver, url, mode)
}

// Submit builds "<outReceiver> post: <endpoint> with: <formID> apply: inner" using native talkDOM form submission.
func Submit(outReceiver, formID, endpoint string) string {
	return fmt.Sprintf("%s post: %s with: %s apply: inner", outReceiver, endpoint, formID)
}

// SanitizeTriggerArg strips talkDOM message delimiters and control characters
// from untrusted text interpolated into talkDOM expressions or trigger headers.
func SanitizeTriggerArg(s string) string {
	r := strings.NewReplacer(
		":", " -",
		";", " ",
		"|", " ",
		"\r", " ",
		"\n", " ",
	)
	return strings.TrimSpace(r.Replace(s))
}

// Confirm gates a talkDOM message chain behind a native confirmation prompt.
func Confirm(receiver, prompt, next string) string {
	cleanPrompt := SanitizeTriggerArg(prompt)
	return fmt.Sprintf("%s confirm: %s | %s", receiver, cleanPrompt, next)
}

// Pipe joins sequential talkDOM steps with " | ".
func Pipe(steps ...string) string { return strings.Join(steps, " | ") }

// Chain joins parallel talkDOM message chains with "; ".
func Chain(chains ...string) string { return strings.Join(chains, "; ") }

// SetTrigger sets the X-TalkDOM-Trigger HTTP response header so the server
// can drive client-side Webbench receivers after an action completes.
func SetTrigger(w http.ResponseWriter, chains ...string) {
	if len(chains) == 0 {
		return
	}
	clean := make([]string, 0, len(chains))
	for _, c := range chains {
		c = strings.TrimSpace(strings.NewReplacer("\r", " ", "\n", " ").Replace(c))
		if c != "" {
			clean = append(clean, c)
		}
	}
	if len(clean) == 0 {
		return
	}
	w.Header().Set("X-TalkDOM-Trigger", strings.Join(clean, "; "))
}

// ---------- Layout & Container Builders ----------

func VBox(children ...Node) Node {
	return Raw(`<div class="wb-vbox">` + renderAll(children) + `</div>`)
}

func HBox(children ...Node) Node {
	return Raw(`<div class="wb-hbox">` + renderAll(children) + `</div>`)
}

func Grid2(children ...Node) Node {
	return Raw(`<div class="wb-grid-2">` + renderAll(children) + `</div>`)
}

// Field renders a 2-column GadTools label + gadget row.
func Field(label string, control Node) Node {
	return Raw(fmt.Sprintf(`<div class="wb-field"><span class="wb-field-label">%s</span><div>%s</div></div>`,
		esc(label), renderAll([]Node{control})))
}

// BevelBox renders an Intuition 3D recessed/raised group frame with an optional header badge.
func BevelBox(title string, children ...Node) Node {
	hdr := ""
	if title != "" {
		hdr = fmt.Sprintf(`<div class="wb-bevelbox-title">%s</div>`, esc(title))
	}
	return Raw(fmt.Sprintf(`<section class="wb-bevelbox">%s<div class="wb-vbox">%s</div></section>`,
		hdr, renderAll(children)))
}

// Tab defines a single panel inside a GadTools ClickTab container.
type Tab struct {
	Key     string
	Label   string
	Content Node
}

// Tabs renders an interactive Amiga folder-tab container wired via talkDOM ui-tab:.
func Tabs(id string, tabs ...Tab) Node {
	return TabsActive(id, "", tabs...)
}

// TabsActive renders an interactive Amiga folder-tab container with activeKey initially selected.
func TabsActive(id, activeKey string, tabs ...Tab) Node {
	var bar, panels strings.Builder
	hasMatch := false
	for _, t := range tabs {
		if activeKey != "" && t.Key == activeKey {
			hasMatch = true
			break
		}
	}
	for i, t := range tabs {
		act := ""
		if (hasMatch && t.Key == activeKey) || (!hasMatch && i == 0) {
			act = " active"
		}
		bar.WriteString(fmt.Sprintf(
			`<button type="button" class="wb-tab-btn%s" data-tab="%s" sender="%s ui-tab: %s">%s</button>`,
			act, esc(t.Key), esc(id), esc(t.Key), esc(t.Label),
		))
		panels.WriteString(fmt.Sprintf(
			`<div class="wb-tab-panel%s" data-panel="%s">%s</div>`,
			act, esc(t.Key), renderAll([]Node{t.Content}),
		))
	}
	return Raw(fmt.Sprintf(`<div class="wb-tabs" receiver="%s"><div class="wb-tab-bar">%s</div>%s</div>`,
		esc(id), bar.String(), panels.String()))
}

// Form wraps GadTools inputs so SubmitButton / post:with:apply: can serialize them.
func Form(id string, children ...Node) Node {
	return Raw(fmt.Sprintf(`<form id="%s" class="wb-vbox">%s</form>`,
		esc(id), renderAll(children)))
}

// FormSubmit wraps GadTools inputs with a native talkDOM sender-submit handler,
// supporting Enter-key submission and clicked submitter name/value forwarding.
func FormSubmit(id, senderExpr string, children ...Node) Node {
	return Raw(fmt.Sprintf(`<form id="%s" class="wb-vbox" sender-submit="%s">%s</form>`,
		esc(id), esc(senderExpr), renderAll(children)))
}

// Receiver creates a named talkDOM target container.
func Receiver(name string, initial Node) Node {
	return Raw(fmt.Sprintf(`<div receiver="%s">%s</div>`, esc(name), renderAll([]Node{initial})))
}

// PollReceiver creates an auto-polling talkDOM receiver (e.g. interval "3s").
func PollReceiver(name, url, applyMode, interval, initialText string) Node {
	if applyMode == "" {
		applyMode = "inner"
	}
	spec := fmt.Sprintf("%s get: %s apply: %s poll: %s", name, url, applyMode, interval)
	return Raw(fmt.Sprintf(`<div class="wb-readout" receiver="%s">%s</div>`, esc(spec), esc(initialText)))
}

// ---------- GadTools 3.1 Widget Builders ----------

// Button renders a raised 3D Intuition action button wired to a talkDOM sender string.
func Button(label, senderExpr string) Node {
	return Raw(fmt.Sprintf(`<button type="button" class="wb-btn" sender="%s">%s</button>`,
		esc(senderExpr), esc(label)))
}

// SubmitButton serializes formID and POSTs it to endpoint, applying the response to outReceiver.
func SubmitButton(label, outReceiver, formID, endpoint string) Node {
	return Button(label, Submit(outReceiver, formID, endpoint))
}

// NativeSubmitButton renders a native <button type="submit"> for use inside FormSubmit,
// forwarding optional name/value as the form submitter through talkDOM.
func NativeSubmitButton(label, name, value string) Node {
	attrs := ""
	if name != "" {
		attrs = fmt.Sprintf(` name="%s" value="%s"`, esc(name), esc(value))
	}
	return Raw(fmt.Sprintf(`<button type="submit" class="wb-btn"%s>%s</button>`, attrs, esc(label)))
}

// StringInput renders an authentic double-bevel Amiga GadTools STRING_KIND input.
func StringInput(id, name, value, placeholder string) Node {
	return Raw(fmt.Sprintf(
		`<div class="wb-string-wrap"><input class="wb-string" id="%s" name="%s" value="%s" placeholder="%s" autocomplete="off"></div>`,
		esc(id), esc(name), esc(value), esc(placeholder),
	))
}

const cycleArrowSVG = `<svg viewBox="0 0 14 14" aria-hidden="true"><rect x="3" y="2" width="7" height="2" fill="currentColor"/><rect x="9" y="2" width="2" height="6" fill="currentColor"/><rect x="4" y="10" width="7" height="2" fill="currentColor"/><rect x="3" y="6" width="2" height="6" fill="currentColor"/><rect x="1" y="6" width="5" height="2" fill="currentColor"/></svg>`

// Cycle renders an iconic AmigaOS 3.1 CYCLE_KIND gadget that cycles options on click via talkDOM.
func Cycle(id, name string, options []string, selected string) Node {
	if len(options) == 0 {
		options = []string{"Default"}
	}
	idx := 0
	for i, o := range options {
		if o == selected {
			idx = i
			break
		}
	}
	cur := options[idx]
	joined := strings.Join(options, "|")
	return Raw(fmt.Sprintf(
		`<button type="button" class="wb-cycle" receiver="%s" data-options="%s" data-index="%d" sender="%s ui-cycle: next"><span class="wb-cycle-glyph">%s</span><span class="wb-cycle-label">%s</span><input type="hidden" name="%s" value="%s"></button>`,
		esc(id), esc(joined), idx, esc(id), cycleArrowSVG, esc(cur), esc(name), esc(cur),
	))
}

// Checkbox renders a recessed Amiga CHECKBOX_KIND gadget toggled via talkDOM ui-check:.
func Checkbox(id, name, label string, checked bool) Node {
	cls, mark, val := "", "", "false"
	if checked {
		cls, mark, val = " checked", "x", "true"
	}
	return Raw(fmt.Sprintf(
		`<button type="button" class="wb-checkbox-btn%s" receiver="%s" sender="%s ui-check: toggle"><span class="wb-checkbox-box">%s</span><span>%s</span><input type="hidden" name="%s" value="%s"></button>`,
		cls, esc(id), esc(id), mark, esc(label), esc(name), val,
	))
}

// MXOption represents one radio choice in an MX (Mutual Exclude) gadget.
type MXOption struct {
	Value string
	Label string
}

// MX renders a GadTools MX_KIND mutual-exclusion radio group wired via talkDOM ui-mx:.
func MX(id, name string, options []MXOption, selected string) Node {
	if selected == "" && len(options) > 0 {
		selected = options[0].Value
	}
	var items strings.Builder
	for _, opt := range options {
		sel := ""
		if opt.Value == selected {
			sel = " selected"
		}
		items.WriteString(fmt.Sprintf(
			`<button type="button" class="wb-mx-item%s" data-value="%s" sender="%s ui-mx: %s"><span class="wb-mx-dot"></span><span>%s</span></button>`,
			sel, esc(opt.Value), esc(id), esc(opt.Value), esc(opt.Label),
		))
	}
	return Raw(fmt.Sprintf(`<div class="wb-mx-group" receiver="%s">%s<input type="hidden" name="%s" value="%s"></div>`,
		esc(id), items.String(), esc(name), esc(selected)))
}

// Slider renders a dithered Amiga SLIDER_KIND range control with live numeric readout.
func Slider(id, name string, min, max, value int) Node {
	roID := id + "-val"
	return Raw(fmt.Sprintf(
		`<div class="wb-slider-row"><input type="range" class="wb-slider" id="%s" name="%s" min="%d" max="%d" value="%d" data-readout="%s"><span class="wb-slider-val" id="%s">%d</span></div>`,
		esc(id), esc(name), min, max, value, esc(roID), esc(roID), value,
	))
}

// Gauge renders a 50% dithered Amiga proportional usage bar (0..100%).
func Gauge(percent int, caption string) Node {
	if percent < 0 {
		percent = 0
	} else if percent > 100 {
		percent = 100
	}
	return Raw(fmt.Sprintf(
		`<div class="wb-gauge"><div class="wb-gauge-fill" style="width:%d%%"></div><span class="wb-gauge-text">%s</span></div>`,
		percent, esc(caption),
	))
}

// Readout renders a sunken GadTools TEXT_KIND box.
func Readout(text string, whiteBg bool) Node {
	cls := "wb-readout"
	if whiteBg {
		cls += " wb-readout-white"
	}
	return Raw(fmt.Sprintf(`<div class="%s">%s</div>`, cls, esc(text)))
}

// Listview renders a recessed GadTools LISTVIEW_KIND table.
func Listview(columns []string, rows [][]string) Node {
	cells := make([][]Node, len(rows))
	for i, row := range rows {
		for _, value := range row {
			cells[i] = append(cells[i], Text(value))
		}
	}
	return ListviewNodes(columns, cells)
}

// ListviewNodes supports standard gadgets alongside text in list cells.
func ListviewNodes(columns []string, rows [][]Node) Node {
	var th, tb strings.Builder
	for _, c := range columns {
		th.WriteString("<th>" + esc(c) + "</th>")
	}
	for _, row := range rows {
		tb.WriteString(`<tr class="wb-list-row">`)
		for _, cell := range row {
			tb.WriteString("<td>" + renderAll([]Node{cell}) + "</td>")
		}
		tb.WriteString("</tr>")
	}
	return Raw(fmt.Sprintf(`<div class="wb-listview"><table class="wb-list-table"><thead><tr>%s</tr></thead><tbody>%s</tbody></table></div>`, th.String(), tb.String()))
}

// AlertBanner renders a high-contrast Intuition alert box.
func AlertBanner(text string) Node {
	return Raw(fmt.Sprintf(`<div class="wb-sysalert">%s</div>`, esc(text)))
}

// ---------- Intuition Windows, Icons & Requesters ----------

// MiniButton renders a compact 3D Intuition sub-bar action gadget.
func MiniButton(label, senderExpr string) Node {
	return Raw(fmt.Sprintf(`<button type="button" class="wb-mini-btn" sender="%s">%s</button>`,
		esc(senderExpr), esc(label)))
}

var validIcons = map[string]bool{
	"ram": true, "disk": true, "hdd": true, "drawer": true, "trash": true,
	"shell": true, "prefs": true, "clock": true, "tool": true, "script": true, "doc": true,
	"prefs-palette": true, "prefs-pattern": true, "prefs-font": true, "prefs-pointer": true,
	"prefs-screen": true, "prefs-icontrol": true, "prefs-time": true, "prefs-sound": true,
}

// IconSVG renders a 2-state pixel-art Amiga icon referencing the SVG sprite sheet.
func IconSVG(iconType string) Node {
	k := iconType
	if !validIcons[k] {
		k = "doc"
	}
	return Raw(fmt.Sprintf(
		`<span class="wb-icon-art"><svg class="svg-normal" viewBox="0 0 28 19"><use href="#ico-%s-0"/></svg><svg class="svg-selected" viewBox="0 0 28 19"><use href="#ico-%s-1"/></svg></span>`,
		k, k,
	))
}

// Icon renders a selectable & double-clickable 2-state Amiga Webbench icon.
func Icon(label, iconType, nodePath, realPath, senderExpr, dblSenderExpr string) Node {
	return Raw(fmt.Sprintf(
		`<button type="button" class="wb-icon" data-path="%s" data-realpath="%s" sender="%s" sender-dblclick="%s">%s<span class="wb-icon-label">%s</span></button>`,
		esc(nodePath), esc(realPath), esc(senderExpr), esc(dblSenderExpr), IconSVG(iconType).Render(), esc(label),
	))
}

// IconGrid wraps Icon nodes in a wrapping Amiga drawer grid.
func IconGrid(icons ...Node) Node {
	if len(icons) == 0 {
		return Raw(`<div class="wb-empty-drawer">(Drawer is empty)</div>`)
	}
	return Raw(`<div class="wb-icon-grid">` + renderAll(icons) + `</div>`)
}

// WindowSpec configures a floating AmigaOS 3.1 Intuition V40 window.
type WindowSpec struct {
	ID            string
	Key           string
	Title         string
	Path          string
	ParentPath    string
	RealPath      string
	RefreshTarget string
	RefreshURL    string
	RefreshMode   string
	Width         int
	Height        int
	BodyClass     string
	SubbarInfo    string
	SubbarActions []Node
	Body          Node
}

const (
	scrollUpSVG    = `<svg class="wb-arrow-svg" viewBox="0 0 11 8" shape-rendering="crispEdges" aria-hidden="true"><rect x="5" y="1" width="1" height="2"/><rect x="4" y="2" width="3" height="2"/><rect x="3" y="3" width="2" height="2"/><rect x="6" y="3" width="2" height="2"/><rect x="2" y="4" width="2" height="2"/><rect x="7" y="4" width="2" height="2"/><rect x="1" y="5" width="2" height="2"/><rect x="8" y="5" width="2" height="2"/></svg>`
	scrollDownSVG  = `<svg class="wb-arrow-svg" viewBox="0 0 11 8" shape-rendering="crispEdges" aria-hidden="true"><rect x="1" y="1" width="2" height="2"/><rect x="8" y="1" width="2" height="2"/><rect x="2" y="2" width="2" height="2"/><rect x="7" y="2" width="2" height="2"/><rect x="3" y="3" width="2" height="2"/><rect x="6" y="3" width="2" height="2"/><rect x="4" y="4" width="3" height="2"/><rect x="5" y="5" width="1" height="2"/></svg>`
	scrollLeftSVG  = `<svg class="wb-arrow-svg" viewBox="0 0 8 11" shape-rendering="crispEdges" aria-hidden="true"><rect x="1" y="5" width="2" height="1"/><rect x="2" y="4" width="2" height="3"/><rect x="3" y="3" width="2" height="2"/><rect x="3" y="6" width="2" height="2"/><rect x="4" y="2" width="2" height="2"/><rect x="4" y="7" width="2" height="2"/><rect x="5" y="1" width="2" height="2"/><rect x="5" y="8" width="2" height="2"/></svg>`
	scrollRightSVG = `<svg class="wb-arrow-svg" viewBox="0 0 8 11" shape-rendering="crispEdges" aria-hidden="true"><rect x="1" y="1" width="2" height="2"/><rect x="1" y="8" width="2" height="2"/><rect x="2" y="2" width="2" height="2"/><rect x="2" y="7" width="2" height="2"/><rect x="3" y="3" width="2" height="2"/><rect x="3" y="6" width="2" height="2"/><rect x="4" y="4" width="2" height="3"/><rect x="5" y="5" width="2" height="1"/></svg>`
	resizeTriSVG   = `<svg class="wb-resize-svg" viewBox="0 0 12 10" shape-rendering="crispEdges" aria-hidden="true"><path class="wb-rs-stroke" d="M9 1h2v8H1V7h2V6h1V5h1V4h1V3h1V2h2z"/><path class="wb-rs-fill" d="M9 2h1v6H3V7h1V6h1V5h1V4h1V3h2z"/></svg>`
)

// Window renders a complete AmigaOS 3.1 Intuition floating window with Close, Zoom,
// Depth, Scrollbar, and Resize gadgets wired declaratively to talkDOM.
func Window(spec WindowSpec) Node {
	id := spec.ID
	if id == "" {
		id = NextWindowID()
	}
	if spec.Width <= 0 {
		spec.Width = 540
	}
	if spec.Height <= 0 {
		spec.Height = 320
	}
	if spec.Key == "" {
		spec.Key = id
	}
	subbar := ""
	if spec.SubbarInfo != "" || len(spec.SubbarActions) > 0 {
		subbar = fmt.Sprintf(
			`<div class="wb-win-subbar"><span class="wb-subbar-info">%s</span><span class="wb-subbar-actions">%s</span></div>`,
			esc(spec.SubbarInfo), renderAll(spec.SubbarActions),
		)
	}
	return Raw(fmt.Sprintf(
		`<article class="wb-window active" id="%s" data-key="%s" data-path="%s" data-parent="%s" data-realpath="%s" data-refresh-target="%s" data-refresh-url="%s" data-refresh-mode="%s" style="width:%dpx;height:%dpx">`+
			`<header class="wb-win-titlebar">`+
			`<button type="button" class="wb-gadget wb-gadget-close" title="Close" aria-label="Close" sender="windows wb-close: %s"><span class="wb-glyph-close"></span></button>`+
			`<div class="wb-win-drag" data-drag="%s"><span class="wb-win-title">%s</span><span class="wb-win-stripes" aria-hidden="true"></span></div>`+
			`<button type="button" class="wb-gadget wb-gadget-zoom" title="Zoom" aria-label="Zoom" sender="windows wb-zoom: %s"><span class="wb-glyph-zoom"></span></button>`+
			`<button type="button" class="wb-gadget wb-gadget-depth" title="Depth" aria-label="Depth" sender="windows wb-depth: %s"><span class="wb-glyph-depth"></span></button>`+
			`</header>`+
			`<div class="wb-win-frame">`+
			`<div class="wb-win-leftborder"></div>`+
			`<div class="wb-win-main">%s<div class="wb-win-body %s" receiver="body-%s">%s</div></div>`+
			`<div class="wb-win-rightrail" data-vscroll="%s">`+
			`<div class="wb-scroll-track" data-scroll-track="y"><div class="wb-scroll-knob" data-scroll-knob="y"></div></div>`+
			`<button type="button" class="wb-scroll-arrow" data-scroll-dir="up" tabindex="-1" aria-label="Scroll Up">`+scrollUpSVG+`</button>`+
			`<button type="button" class="wb-scroll-arrow" data-scroll-dir="down" tabindex="-1" aria-label="Scroll Down">`+scrollDownSVG+`</button>`+
			`</div>`+
			`</div>`+
			`<footer class="wb-win-bottombar" data-hscroll="%s">`+
			`<div class="wb-hscroll-track" data-scroll-track="x"><div class="wb-hscroll-knob" data-scroll-knob="x"></div></div>`+
			`<button type="button" class="wb-hscroll-arrow" data-scroll-dir="left" tabindex="-1" aria-label="Scroll Left">`+scrollLeftSVG+`</button>`+
			`<button type="button" class="wb-hscroll-arrow" data-scroll-dir="right" tabindex="-1" aria-label="Scroll Right">`+scrollRightSVG+`</button>`+
			`<div class="wb-resize-handle" data-resize="%s" title="Resize">`+resizeTriSVG+`</div>`+
			`</footer>`+
			`</article>`,
		esc(id), esc(spec.Key), esc(spec.Path), esc(spec.ParentPath), esc(spec.RealPath),
		esc(spec.RefreshTarget), esc(spec.RefreshURL), esc(spec.RefreshMode),
		spec.Width, spec.Height,
		esc(id), esc(id), esc(spec.Title), esc(id), esc(id),
		subbar, esc(spec.BodyClass), esc(id), renderAll([]Node{spec.Body}), esc(id),
		esc(id), esc(id),
	))
}

// EasyRequest renders an Intuition requester dialog window with an OK gadget.
func EasyRequest(key, title string, width, height int, content Node) Node {
	id := NextWindowID()
	return Window(WindowSpec{
		ID:     id,
		Key:    key,
		Title:  title,
		Width:  width,
		Height: height,
		Body: Raw(fmt.Sprintf(
			`<div class="wb-requester">%s<div class="wb-req-actions">%s</div></div>`,
			renderAll([]Node{content}),
			Button("OK", "windows wb-close: "+id).Render(),
		)),
	})
}

// ClockWidget renders the 4-color Amiga analog + digital clock component.
func ClockWidget() Node {
	return Raw(`<div class="wb-clock-wrap" data-clock-root>` +
		`<svg class="wb-clock-face" viewBox="0 0 100 100" shape-rendering="crispEdges">` +
		`<rect x="4" y="4" width="92" height="92" style="fill:var(--wb-ico-w);stroke:var(--wb-ico-k)" stroke-width="2"/>` +
		`<rect x="8" y="8" width="84" height="84" style="fill:var(--wb-ico-g);stroke:var(--wb-ico-k)" stroke-width="1"/>` +
		`<line x1="50" y1="10" x2="50" y2="16" style="stroke:var(--wb-ico-k)" stroke-width="2"/>` +
		`<line x1="50" y1="84" x2="50" y2="90" style="stroke:var(--wb-ico-k)" stroke-width="2"/>` +
		`<line x1="10" y1="50" x2="16" y2="50" style="stroke:var(--wb-ico-k)" stroke-width="2"/>` +
		`<line x1="84" y1="50" x2="90" y2="50" style="stroke:var(--wb-ico-k)" stroke-width="2"/>` +
		`<line class="clk-h" x1="50" y1="50" x2="50" y2="28" style="stroke:var(--wb-ico-k)" stroke-width="3"/>` +
		`<line class="clk-m" x1="50" y1="50" x2="50" y2="18" style="stroke:var(--wb-ico-k)" stroke-width="2"/>` +
		`<line class="clk-s" x1="50" y1="50" x2="50" y2="16" style="stroke:var(--wb-ico-b)" stroke-width="1"/>` +
		`<rect x="48" y="48" width="4" height="4" style="fill:var(--wb-ico-k)"/>` +
		`</svg>` +
		`<div class="wb-clock-digital" data-clock-digital>00:00:00</div>` +
		`</div>`)
}

// ---------- SDK Application & Registry ----------

// ActionFunc handles an interactive action or form submission and returns an updated UI Node.
type ActionFunc func(w http.ResponseWriter, r *http.Request) Node

// App defines a self-contained Webbench 3.1 UI application registered with the Go backend.
type App struct {
	ID      string
	Name    string
	Icon    string
	Width   int
	Height  int
	Comment string
	Render  func(r *http.Request) Node
	Views   map[string]func(r *http.Request) Node
	Actions map[string]ActionFunc
}

// Registry manages Webbench SDK applications, mounts their talkDOM HTTP endpoints,
// and publishes them into filesystem.md.
type Registry struct {
	mu    sync.RWMutex
	order []string
	apps  map[string]*App
}

func NewRegistry() *Registry {
	return &Registry{apps: make(map[string]*App)}
}

func (reg *Registry) Register(app *App) {
	if app == nil || app.ID == "" {
		return
	}
	if app.Icon == "" {
		app.Icon = "tool"
	}
	if app.Width <= 0 {
		app.Width = 560
	}
	if app.Height <= 0 {
		app.Height = 360
	}
	reg.mu.Lock()
	if _, exists := reg.apps[app.ID]; !exists {
		reg.order = append(reg.order, app.ID)
	}
	reg.apps[app.ID] = app
	reg.mu.Unlock()
}

func (reg *Registry) Apps() []*App {
	reg.mu.RLock()
	defer reg.mu.RUnlock()
	out := make([]*App, 0, len(reg.order))
	for _, id := range reg.order {
		out = append(out, reg.apps[id])
	}
	return out
}

// Mount registers "/api/apps/<id>" (initial render) and "/api/apps/<id>/<action>" on mux.
func (reg *Registry) Mount(mux *http.ServeMux, prefix string) {
	prefix = strings.TrimRight(prefix, "/")
	mux.HandleFunc(prefix+"/", func(w http.ResponseWriter, r *http.Request) {
		rest := strings.Trim(strings.TrimPrefix(r.URL.Path, prefix+"/"), "/")
		if rest == "" {
			http.NotFound(w, r)
			return
		}
		parts := strings.SplitN(rest, "/", 2)
		appID := parts[0]

		reg.mu.RLock()
		app := reg.apps[appID]
		reg.mu.RUnlock()
		if app == nil {
			http.NotFound(w, r)
			return
		}

		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")

		if len(parts) == 1 {
			if r.Method != http.MethodGet && r.Method != http.MethodHead {
				http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
				return
			}
			if app.Render == nil {
				_, _ = w.Write([]byte(""))
				return
			}
			_, _ = w.Write([]byte(app.Render(r).Render()))
			return
		}

		subName := parts[1]
		if viewFn := app.Views[subName]; viewFn != nil && (r.Method == http.MethodGet || r.Method == http.MethodHead) {
			if node := viewFn(r); node != nil {
				_, _ = w.Write([]byte(node.Render()))
			}
			return
		}

		fn := app.Actions[subName]
		if fn == nil {
			http.NotFound(w, r)
			return
		}
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		const maxActionFormBytes = 4 << 20
		r.Body = http.MaxBytesReader(w, r.Body, maxActionFormBytes)
		if err := r.ParseForm(); err != nil {
			var maxErr *http.MaxBytesError
			if errors.As(err, &maxErr) {
				http.Error(w, "request body too large", http.StatusRequestEntityTooLarge)
				return
			}
			http.Error(w, "invalid form body", http.StatusBadRequest)
			return
		}
		node := fn(w, r)
		if node != nil {
			_, _ = w.Write([]byte(node.Render()))
		}
	})
}

// WriteFilesystemDrawer writes a "## Drawer: Apps" desktop drawer into filesystem.md
// so every registered SDK application appears as a native Webbench desktop drawer item.
func (reg *Registry) WriteFilesystemDrawer(b *strings.Builder, prefix string) {
	apps := reg.Apps()
	if len(apps) == 0 {
		return
	}
	prefix = strings.TrimRight(prefix, "/")
	b.WriteString("## Drawer: Apps\n")
	b.WriteString("- device: SDK:\n")
	b.WriteString("- icon: drawer\n")
	b.WriteString("- capacity: 4096K\n")
	b.WriteString(fmt.Sprintf("- used: %dK\n", len(apps)*64))
	b.WriteString("- flags: ----rwed\n")
	b.WriteString("- comment: Webbench UI SDK Applications\n\n")

	for _, a := range apps {
		b.WriteString(fmt.Sprintf("### File: %s\n", a.Name))
		b.WriteString(fmt.Sprintf("- icon: %s\n", a.Icon))
		b.WriteString("- flags: ----rwed\n")
		b.WriteString(fmt.Sprintf("- winurl: %s/%s\n", prefix, a.ID))
		b.WriteString(fmt.Sprintf("- width: %d\n", a.Width))
		b.WriteString(fmt.Sprintf("- height: %d\n", a.Height))
		if a.Comment != "" {
			b.WriteString(fmt.Sprintf("- comment: %s\n", a.Comment))
		}
		b.WriteString("\n")
	}
}
