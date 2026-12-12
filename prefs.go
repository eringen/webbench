package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"webbench/pkg/wbui"
)

func buildPrefsRegistry() *wbui.Registry {
	reg := wbui.NewRegistry()
	reg.Register(newPalettePrefsApp())
	reg.Register(newWBPatternPrefsApp())
	reg.Register(newFontPrefsApp())
	reg.Register(newPointerPrefsApp())
	reg.Register(newScreenModePrefsApp())
	reg.Register(newIControlPrefsApp())
	reg.Register(newTimePrefsApp())
	reg.Register(newSoundPrefsApp())
	return reg
}

func writePrefsFilesystemDrawer(reg *wbui.Registry, b *strings.Builder, prefix string) {
	apps := reg.Apps()
	if len(apps) == 0 {
		return
	}
	prefix = strings.TrimRight(prefix, "/")
	b.WriteString("## Drawer: Prefs\n")
	b.WriteString("- device: SYS:\n")
	b.WriteString("- icon: drawer\n")
	b.WriteString("- capacity: 2048K\n")
	b.WriteString(fmt.Sprintf("- used: %dK\n", len(apps)*32))
	b.WriteString("- flags: ----rwed\n")
	b.WriteString("- comment: Webbench 3.1 System & UI Preferences\n\n")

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

func emitPrefsTrigger(w http.ResponseWriter, patch map[string]any, save bool, statusMsg string, extraTriggers ...string) {
	patch["__save"] = save
	raw, _ := json.Marshal(patch)
	triggers := []string{
		"desktop wb-prefs: " + url.PathEscape(string(raw)),
		"status text: " + statusMsg,
	}
	triggers = append(triggers, extraTriggers...)
	wbui.SetTrigger(w, triggers...)
}

func prefsActionBar(outRecv, formID, basePath string) wbui.Node {
	return wbui.HBox(
		wbui.SubmitButton("Save", outRecv, formID, basePath+"/save"),
		wbui.SubmitButton("Use", outRecv, formID, basePath+"/use"),
		wbui.Button("Reset Defaults", "desktop wb-prefs: reset; status text: Restored Webbench 3.1 defaults"),
	)
}

func newPalettePrefsApp() *wbui.App {
	handle := func(save bool) wbui.ActionFunc {
		return func(w http.ResponseWriter, r *http.Request) wbui.Node {
			pal := orDefault(r.FormValue("palette"), "classic")
			switch pal {
			case "classic", "dark", "wb13", "magicwb", "amber", "green":
			default:
				pal = "classic"
			}
			verb := "Applied"
			if save {
				verb = "Saved"
			}
			emitPrefsTrigger(w, map[string]any{"palette": pal}, save, verb+" Palette: "+pal)
			return wbui.Readout(fmt.Sprintf("%s palette %q.", verb, pal), true)
		}
	}
	return &wbui.App{
		ID:      "palette",
		Name:    "Palette",
		Icon:    "prefs-palette",
		Width:   480,
		Height:  380,
		Comment: "4-Color AmigaOS 3.1 & CRT Color Palettes",
		Render: func(r *http.Request) wbui.Node {
			return wbui.Form("prefs-palette-form",
				wbui.BevelBox("Color Palette (4-Pen Intuition Scheme)",
					wbui.MX("pp-mx", "palette", []wbui.MXOption{
						{Value: "classic", Label: "Classic Workbench 3.1 (Gray / Amiga Blue)"},
						{Value: "dark", Label: "Ember Dark (Charcoal / Rust / Amber)"},
						{Value: "wb13", Label: "Workbench 1.3 (Blue / White / Orange)"},
						{Value: "magicwb", Label: "MagicWB (Soft Slate / Steel Blue)"},
						{Value: "amber", Label: "Amber CRT (Phosphor Amber)"},
						{Value: "green", Label: "Green CRT (Phosphor Green)"},
					}, "classic"),
				),
				prefsActionBar("prefs-palette-out", "prefs-palette-form", "/api/prefs/palette"),
				wbui.Receiver("prefs-palette-out", wbui.Readout("Select a palette and click Save or Use.", false)),
			)
		},
		Actions: map[string]wbui.ActionFunc{
			"save": handle(true),
			"use":  handle(false),
		},
	}
}

func newWBPatternPrefsApp() *wbui.App {
	mapPattern := map[string]string{
		"Solid":      "solid",
		"50% Dither": "dither",
		"Grid":       "grid",
		"Diagonal":   "diagonal",
		"Checkered":  "checker",
		"Stripes":    "stripes",
		"Dots":       "dots",
	}
	handle := func(save bool) wbui.ActionFunc {
		return func(w http.ResponseWriter, r *http.Request) wbui.Node {
			dp := orDefault(mapPattern[r.FormValue("desktop_pattern")], "solid")
			wp := orDefault(mapPattern[r.FormValue("window_pattern")], "solid")
			bd := r.FormValue("backdrop") == "true"
			verb := "Applied"
			if save {
				verb = "Saved"
			}
			emitPrefsTrigger(w, map[string]any{
				"desktopPattern": dp,
				"windowPattern":  wp,
				"backdrop":       bd,
			}, save, verb+" WBPattern settings")
			return wbui.Readout(fmt.Sprintf("%s WBPattern (Desktop=%s, Window=%s, Backdrop=%v).", verb, dp, wp, bd), true)
		}
	}
	return &wbui.App{
		ID:      "wbpattern",
		Name:    "WBPattern",
		Icon:    "prefs-pattern",
		Width:   500,
		Height:  340,
		Comment: "Workbench Desktop & Window Background Patterns",
		Render: func(r *http.Request) wbui.Node {
			return wbui.Form("prefs-wbpat-form",
				wbui.BevelBox("Workbench Background Patterns",
					wbui.Field("Desktop", wbui.Cycle("pwp-desk", "desktop_pattern", []string{
						"Solid", "50% Dither", "Grid", "Diagonal", "Checkered", "Stripes", "Dots",
					}, "Solid")),
					wbui.Field("Windows", wbui.Cycle("pwp-win", "window_pattern", []string{
						"Solid", "50% Dither", "Grid",
					}, "Solid")),
					wbui.Checkbox("pwp-bd", "backdrop", "Show Desktop Backdrop Frame", false),
				),
				prefsActionBar("prefs-wbpat-out", "prefs-wbpat-form", "/api/prefs/wbpattern"),
				wbui.Receiver("prefs-wbpat-out", wbui.Readout("Choose desktop and window patterns, then click Save or Use.", false)),
			)
		},
		Actions: map[string]wbui.ActionFunc{
			"save": handle(true),
			"use":  handle(false),
		},
	}
}

func newFontPrefsApp() *wbui.App {
	fontKeys := map[string]string{
		"TopazPlus A1200 (Default)": "topaz-plus",
		"Topaz A1200":               "topaz",
		"System Monospace":          "mono",
	}
	sizeMap := map[string]int{
		"14px (Compact)":    14,
		"16px (Native 3.1)": 16,
		"18px (Large)":      18,
	}
	handle := func(save bool) wbui.ActionFunc {
		return func(w http.ResponseWriter, r *http.Request) wbui.Node {
			ff := orDefault(fontKeys[r.FormValue("font_family")], "topaz-plus")
			fs := sizeMap[r.FormValue("font_size")]
			if fs == 0 {
				fs = 16
			}
			verb := "Applied"
			if save {
				verb = "Saved"
			}
			emitPrefsTrigger(w, map[string]any{
				"fontFamily": ff,
				"fontSize":   fs,
			}, save, verb+" Font preferences")
			return wbui.Readout(fmt.Sprintf("%s Font=%s Size=%dpx.", verb, ff, fs), true)
		}
	}
	return &wbui.App{
		ID:      "font",
		Name:    "Font",
		Icon:    "prefs-font",
		Width:   500,
		Height:  340,
		Comment: "Workbench System & Icon Font Selection",
		Render: func(r *http.Request) wbui.Node {
			return wbui.Form("prefs-font-form",
				wbui.BevelBox("System Typography",
					wbui.Field("Typeface", wbui.Cycle("pf-fam", "font_family", []string{
						"TopazPlus A1200 (Default)", "Topaz A1200", "System Monospace",
					}, "TopazPlus A1200 (Default)")),
					wbui.Field("Font Size", wbui.Cycle("pf-sz", "font_size", []string{
						"14px (Compact)", "16px (Native 3.1)", "18px (Large)",
					}, "16px (Native 3.1)")),
				),
				wbui.BevelBox("Sample",
					wbui.Readout("The quick brown fox jumps over the lazy dog 0123456789", true),
				),
				prefsActionBar("prefs-font-out", "prefs-font-form", "/api/prefs/font"),
				wbui.Receiver("prefs-font-out", wbui.Readout("Choose font face and size, then click Save or Use.", false)),
			)
		},
		Actions: map[string]wbui.ActionFunc{
			"save": handle(true),
			"use":  handle(false),
		},
	}
}

func newPointerPrefsApp() *wbui.App {
	sizeMap := map[string]int{
		"Compact (18px)": 18,
		"Normal (24px)":  24,
		"Large (30px)":   30,
	}
	handle := func(save bool) wbui.ActionFunc {
		return func(w http.ResponseWriter, r *http.Request) wbui.Node {
			style := orDefault(r.FormValue("pointer_style"), "amiga31")
			switch style {
			case "amiga31", "wb13", "contrast", "ember":
			default:
				style = "amiga31"
			}
			sz := sizeMap[r.FormValue("pointer_size")]
			if sz == 0 {
				sz = 24
			}
			verb := "Applied"
			if save {
				verb = "Saved"
			}
			emitPrefsTrigger(w, map[string]any{
				"pointerStyle": style,
				"pointerSize":  sz,
			}, save, verb+" Pointer preferences")
			return wbui.Readout(fmt.Sprintf("%s Pointer=%s (%dpx).", verb, style, sz), true)
		}
	}
	return &wbui.App{
		ID:      "pointer",
		Name:    "Pointer",
		Icon:    "prefs-pointer",
		Width:   480,
		Height:  360,
		Comment: "AmigaOS 3.1 Mouse Pointer Sprite & Size",
		Render: func(r *http.Request) wbui.Node {
			return wbui.Form("prefs-ptr-form",
				wbui.BevelBox("Mouse Pointer Sprite",
					wbui.MX("pptr-style", "pointer_style", []wbui.MXOption{
						{Value: "amiga31", Label: "AmigaOS 3.1 (Classic Red / Cream / Black)"},
						{Value: "wb13", Label: "Workbench 1.3 (Orange / White)"},
						{Value: "contrast", Label: "High-Contrast (White / Black)"},
						{Value: "ember", Label: "Ember (Rust / Warm Cream)"},
					}, "amiga31"),
					wbui.Field("Sprite Size", wbui.Cycle("pptr-sz", "pointer_size", []string{
						"Compact (18px)", "Normal (24px)", "Large (30px)",
					}, "Normal (24px)")),
				),
				prefsActionBar("prefs-ptr-out", "prefs-ptr-form", "/api/prefs/pointer"),
				wbui.Receiver("prefs-ptr-out", wbui.Readout("Select pointer sprite colors and size, then click Save or Use.", false)),
			)
		},
		Actions: map[string]wbui.ActionFunc{
			"save": handle(true),
			"use":  handle(false),
		},
	}
}

func newScreenModePrefsApp() *wbui.App {
	spacingMap := map[string]string{
		"Compact":  "compact",
		"Normal":   "normal",
		"Spacious": "spacious",
	}
	handle := func(save bool) wbui.ActionFunc {
		return func(w http.ResponseWriter, r *http.Request) wbui.Node {
			hideMem := r.FormValue("show_membar") != "true"
			hideStr := r.FormValue("show_stripes") != "true"
			sp := orDefault(spacingMap[r.FormValue("icon_spacing")], "normal")
			verb := "Applied"
			if save {
				verb = "Saved"
			}
			emitPrefsTrigger(w, map[string]any{
				"hideMembar":  hideMem,
				"hideStripes": hideStr,
				"iconSpacing": sp,
			}, save, verb+" ScreenMode preferences")
			return wbui.Readout(fmt.Sprintf("%s ScreenMode (Membar=%v, Stripes=%v, Spacing=%s).", verb, !hideMem, !hideStr, sp), true)
		}
	}
	return &wbui.App{
		ID:      "screenmode",
		Name:    "ScreenMode",
		Icon:    "prefs-screen",
		Width:   480,
		Height:  330,
		Comment: "Screen Bar, Window Chrome & Icon Grid Density",
		Render: func(r *http.Request) wbui.Node {
			return wbui.Form("prefs-scr-form",
				wbui.BevelBox("Screen & Window Chrome",
					wbui.Checkbox("pscr-mem", "show_membar", "Show Live Memory Bar in Screen Title", true),
					wbui.Checkbox("pscr-str", "show_stripes", "Show Classic 1.3 Titlebar Drag Stripes", false),
					wbui.Field("Icon Spacing", wbui.Cycle("pscr-sp", "icon_spacing", []string{"Compact", "Normal", "Spacious"}, "Normal")),
				),
				prefsActionBar("prefs-scr-out", "prefs-scr-form", "/api/prefs/screenmode"),
				wbui.Receiver("prefs-scr-out", wbui.Readout("Adjust screen chrome options and click Save or Use.", false)),
			)
		},
		Actions: map[string]wbui.ActionFunc{
			"save": handle(true),
			"use":  handle(false),
		},
	}
}

func newIControlPrefsApp() *wbui.App {
	spacingMap := map[string]string{
		"Compact":  "compact",
		"Normal":   "normal",
		"Spacious": "spacious",
	}
	handle := func(save bool) wbui.ActionFunc {
		return func(w http.ResponseWriter, r *http.Request) wbui.Node {
			dots := r.FormValue("show_dotfiles") == "true"
			bd := r.FormValue("backdrop") == "true"
			sp := orDefault(spacingMap[r.FormValue("icon_spacing")], "normal")
			var extra []string
			if dots != showDots.Load() {
				showDots.Store(dots)
				extra = append(extra, refreshTrigger)
			}
			verb := "Applied"
			if save {
				verb = "Saved"
			}
			emitPrefsTrigger(w, map[string]any{
				"backdrop":    bd,
				"iconSpacing": sp,
			}, save, verb+" IControl preferences", extra...)
			return wbui.Readout(fmt.Sprintf("%s IControl (Dotfiles=%v, Backdrop=%v, Spacing=%s).", verb, dots, bd, sp), true)
		}
	}
	return &wbui.App{
		ID:      "icontrol",
		Name:    "IControl",
		Icon:    "prefs-icontrol",
		Width:   480,
		Height:  330,
		Comment: "Intuition Desktop Behavior & Drawer Options",
		Render: func(r *http.Request) wbui.Node {
			return wbui.Form("prefs-ic-form",
				wbui.BevelBox("Intuition Controls",
					wbui.Checkbox("pic-dots", "show_dotfiles", "Show Hidden Dotfiles in Drawers", showDots.Load()),
					wbui.Checkbox("pic-bd", "backdrop", "Enable Workbench Backdrop Border", false),
					wbui.Field("Icon Grid", wbui.Cycle("pic-sp", "icon_spacing", []string{"Compact", "Normal", "Spacious"}, "Normal")),
				),
				prefsActionBar("prefs-ic-out", "prefs-ic-form", "/api/prefs/icontrol"),
				wbui.Receiver("prefs-ic-out", wbui.Readout("Configure Intuition desktop behavior and click Save or Use.", false)),
			)
		},
		Actions: map[string]wbui.ActionFunc{
			"save": handle(true),
			"use":  handle(false),
		},
	}
}

func newTimePrefsApp() *wbui.App {
	handle := func(save bool) wbui.ActionFunc {
		return func(w http.ResponseWriter, r *http.Request) wbui.Node {
			c24 := r.FormValue("clock_24h") == "true"
			cSec := r.FormValue("clock_seconds") == "true"
			cDate := r.FormValue("clock_date") == "true"
			verb := "Applied"
			if save {
				verb = "Saved"
			}
			emitPrefsTrigger(w, map[string]any{
				"clock24h":     c24,
				"clockSeconds": cSec,
				"clockDate":    cDate,
			}, save, verb+" Time & Clock preferences")
			return wbui.Readout(fmt.Sprintf("%s Clock (24h=%v, Seconds=%v, Date=%v).", verb, c24, cSec, cDate), true)
		}
	}
	return &wbui.App{
		ID:      "time",
		Name:    "Time",
		Icon:    "prefs-time",
		Width:   480,
		Height:  430,
		Comment: "Clock Display Format & Live Preview",
		Render: func(r *http.Request) wbui.Node {
			return wbui.Form("prefs-time-form",
				wbui.Grid2(
					wbui.BevelBox("Clock Preview", wbui.ClockWidget()),
					wbui.BevelBox("Clock Format",
						wbui.Checkbox("pt-24", "clock_24h", "24-Hour Format", true),
						wbui.Checkbox("pt-sec", "clock_seconds", "Show Seconds", true),
						wbui.Checkbox("pt-dt", "clock_date", "Show ISO Date", false),
					),
				),
				prefsActionBar("prefs-time-out", "prefs-time-form", "/api/prefs/time"),
				wbui.Receiver("prefs-time-out", wbui.Readout("Adjust clock display format and click Save or Use.", false)),
			)
		},
		Actions: map[string]wbui.ActionFunc{
			"save": handle(true),
			"use":  handle(false),
		},
	}
}

func newSoundPrefsApp() *wbui.App {
	handle := func(save bool) wbui.ActionFunc {
		return func(w http.ResponseWriter, r *http.Request) wbui.Node {
			disp := r.FormValue("display_beep") == "true"
			aud := r.FormValue("audio_beep") == "true"
			pitch, _ := strconv.Atoi(r.FormValue("beep_pitch"))
			if pitch < 150 || pitch > 2000 {
				pitch = 440
			}
			vol, _ := strconv.Atoi(r.FormValue("beep_volume"))
			if vol < 0 || vol > 100 {
				vol = 35
			}
			verb := "Applied"
			if save {
				verb = "Saved"
			}
			emitPrefsTrigger(w, map[string]any{
				"displayBeep": disp,
				"audioBeep":   aud,
				"beepPitch":   pitch,
				"beepVolume":  vol,
			}, save, verb+" Sound preferences", "desktop wb-prefs: beep")
			return wbui.Readout(fmt.Sprintf("%s Sound (Flash=%v, Audio=%v, %dHz @ %d%%).", verb, disp, aud, pitch, vol), true)
		}
	}
	return &wbui.App{
		ID:      "sound",
		Name:    "Sound",
		Icon:    "prefs-sound",
		Width:   500,
		Height:  360,
		Comment: "Amiga Display Beep Flash & Audio Tone",
		Render: func(r *http.Request) wbui.Node {
			return wbui.Form("prefs-snd-form",
				wbui.BevelBox("System Alert & Display Beep",
					wbui.Checkbox("psnd-disp", "display_beep", "Flash Screen on Alert (DisplayBeep)", true),
					wbui.Checkbox("psnd-aud", "audio_beep", "Play Retro Audio Tone", true),
					wbui.Field("Tone Pitch (Hz)", wbui.Slider("psnd-pitch", "beep_pitch", 220, 1200, 440)),
					wbui.Field("Volume (%)", wbui.Slider("psnd-vol", "beep_volume", 0, 100, 35)),
				),
				wbui.HBox(
					wbui.SubmitButton("Save", "prefs-snd-out", "prefs-snd-form", "/api/prefs/sound/save"),
					wbui.SubmitButton("Use", "prefs-snd-out", "prefs-snd-form", "/api/prefs/sound/use"),
					wbui.Button("Test Beep", "desktop wb-prefs: beep"),
					wbui.Button("Reset Defaults", "desktop wb-prefs: reset; status text: Restored Webbench 3.1 defaults"),
				),
				wbui.Receiver("prefs-snd-out", wbui.Readout("Test or save DisplayBeep and audio settings.", false)),
			)
		},
		Actions: map[string]wbui.ActionFunc{
			"save": handle(true),
			"use":  handle(false),
		},
	}
}
