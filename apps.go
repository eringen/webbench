package main

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"runtime"

	"webbench/pkg/wbui"
)

func buildAppRegistry() *wbui.Registry {
	reg := wbui.NewRegistry()
	reg.Register(newWBCodeApp())
	reg.Register(newWBOpusApp())
	reg.Register(newProxyBrowserApp())
	reg.Register(newChromiumApp())
	reg.Register(newNixOSApp())
	reg.Register(newSSHManagerApp())
	reg.Register(newWBDockerApp())
	reg.Register(newWBTaskApp())
	reg.Register(newUnpackerApp())
	reg.Register(newSysMonitorApp())
	reg.Register(newGadToolsGalleryApp())
	return reg
}

func renderLiveResourceSnapshot() wbui.Node {
	freeB, usedB, totalB := readSystemMemoryBytes()
	memPct := 0
	if totalB > 0 {
		memPct = int((usedB * 100) / totalB)
	}
	memLabel := fmt.Sprintf("RAM: %d%% (%s used / %s free)", memPct, formatBytesShort(usedB), formatBytesShort(freeB))

	drives := detectSystemDrives()
	var gauges []wbui.Node
	gauges = append(gauges, wbui.Field("Memory", wbui.Gauge(memPct, memLabel)))
	for _, d := range drives {
		pct := 0
		if d.CapacityK > 0 {
			pct = int((d.UsedK * 100) / d.CapacityK)
		}
		lbl := fmt.Sprintf("%s (%s): %d%% of %s", d.Name, d.Mount, pct, formatBytesShort(d.CapacityK*1024))
		gauges = append(gauges, wbui.Field(d.Name, wbui.Gauge(pct, lbl)))
	}
	return wbui.VBox(gauges...)
}

func newSysMonitorApp() *wbui.App {
	return &wbui.App{
		ID:      "sysmon",
		Name:    "SysMonitor",
		Icon:    "prefs",
		Width:   620,
		Height:  400,
		Comment: "Live Host & NixOS Resource Monitor (built with pkg/wbui)",
		Render: func(r *http.Request) wbui.Node {
			host, _ := os.Hostname()
			nixState := "Not detected (Standard POSIX Host)"
			if fileExists("/etc/NIXOS") {
				nixState = "Active (/etc/NIXOS present)"
			}

			drives := detectSystemDrives()
			rows := make([][]string, 0, len(drives))
			for _, d := range drives {
				pct := int64(0)
				if d.CapacityK > 0 {
					pct = (d.UsedK * 100) / d.CapacityK
				}
				rows = append(rows, []string{
					d.Name,
					d.Device,
					d.Mount,
					fmt.Sprintf("%d%% (%s)", pct, formatBytesShort(d.CapacityK*1024)),
				})
			}

			return wbui.Tabs("sysmon-tabs",
				wbui.Tab{
					Key:   "resources",
					Label: "Resources",
					Content: wbui.VBox(
						wbui.BevelBox("Live Gauges (Auto-Polling 3s via talkDOM)",
							wbui.PollReceiver("sysmon-live", "/api/apps/sysmon/live", "inner", "3s", "Sampling host metrics..."),
						),
						wbui.BevelBox("Mounted Volumes",
							wbui.Listview([]string{"Volume", "Device", "Mount", "Capacity"}, rows),
						),
					),
				},
				wbui.Tab{
					Key:   "host",
					Label: "Host & NixOS",
					Content: wbui.BevelBox("System Environment",
						wbui.Field("Hostname", wbui.Readout(host, true)),
						wbui.Field("Platform", wbui.Readout(fmt.Sprintf("%s / %s (%d CPUs)", runtime.GOOS, runtime.GOARCH, runtime.NumCPU()), true)),
						wbui.Field("Webbench Shell", wbui.Readout("fish (portable project-local runtime)", true)),
						wbui.Field("Fish Config", wbui.Readout("./fish/config/fish/config.fish", true)),
						wbui.Field("Fish History", wbui.Readout("./fish/data/fish/fish_history", true)),
						wbui.Field("NixOS Host", wbui.Readout(nixState, true)),
						wbui.Field("Go Runtime", wbui.Readout(runtime.Version(), true)),
					),
				},
			)
		},
		Views: map[string]func(r *http.Request) wbui.Node{
			"live": func(r *http.Request) wbui.Node {
				return renderLiveResourceSnapshot()
			},
		},
	}
}

func newGadToolsGalleryApp() *wbui.App {
	return &wbui.App{
		ID:      "gadtools",
		Name:    "GadTools Gallery",
		Icon:    "tool",
		Width:   640,
		Height:  430,
		Comment: "Interactive Webbench UI Library & Go SDK Showcase",
		Render: func(r *http.Request) wbui.Node {
			return wbui.VBox(
				wbui.Tabs("gt-tabs",
					wbui.Tab{
						Key:   "controls",
						Label: "GadTools Form",
						Content: wbui.Form("gt-form",
							wbui.BevelBox("Intuition / GadTools Controls",
								wbui.Field("Profile Name", wbui.StringInput("gt-prof", "profile", "NixOS-Workstation", "Enter profile...")),
								wbui.Field("Screen Mode", wbui.Cycle("gt-mode", "screen_mode", []string{
									"PAL - High Res Laced",
									"NTSC - High Res",
									"Multiscan - Productivity",
									"Super72 - 800x600",
								}, "PAL - High Res Laced")),
								wbui.Field("Key Repeat", wbui.Slider("gt-speed", "repeat_speed", 1, 100, 65)),
								wbui.Grid2(
									wbui.BevelBox("Options (CHECKBOX_KIND)",
										wbui.Checkbox("gt-chk-1", "show_dotfiles", "Show Hidden Dotfiles", showDots.Load()),
										wbui.Checkbox("gt-chk-2", "auto_sync", "Auto-Watch Directories", true),
									),
									wbui.BevelBox("Boot Target (MX_KIND)",
										wbui.MX("gt-mx", "boot_target", []wbui.MXOption{
											{Value: "graphical", Label: "Graphical Webbench"},
											{Value: "multi-user", Label: "Multi-User CLI"},
											{Value: "rescue", Label: "Rescue Target"},
										}, "graphical"),
									),
								),
							),
							wbui.HBox(
								wbui.SubmitButton("Apply GadTools Form", "gt-result", "gt-form", "/api/apps/gadtools/submit"),
								wbui.Button("Toggle Backdrop", "desktop toggle: backdrop"),
							),
							wbui.Receiver("gt-result", wbui.Readout("Adjust gadgets above and click Apply GadTools Form.", false)),
						),
					},
					wbui.Tab{
						Key:   "widgets",
						Label: "Indicators & Lists",
						Content: wbui.VBox(
							wbui.AlertBanner("Intuition AlertBanner: 4-Color AmigaOS 3.1 SDK Component"),
							wbui.BevelBox("Proportional Gauges",
								wbui.Field("Chip RAM", wbui.Gauge(34, "34% in use")),
								wbui.Field("Nix Store", wbui.Gauge(72, "72% allocated")),
							),
							wbui.BevelBox("Listview (LISTVIEW_KIND)",
								wbui.Listview(
									[]string{"Gadget", "SDK Builder", "talkDOM Method"},
									[][]string{
										{"Cycle", "wbui.Cycle(...)", "ui-cycle:"},
										{"Checkbox", "wbui.Checkbox(...)", "ui-check:"},
										{"MX Radio", "wbui.MX(...)", "ui-mx:"},
										{"Tabs", "wbui.Tabs(...)", "ui-tab:"},
										{"Form Submit", "wbui.SubmitButton(...)", "post:with:apply:"},
									},
								),
							),
						),
					},
				),
			)
		},
		Actions: map[string]wbui.ActionFunc{
			"submit": func(w http.ResponseWriter, r *http.Request) wbui.Node {
				prof := r.FormValue("profile")
				mode := r.FormValue("screen_mode")
				speed := r.FormValue("repeat_speed")
				dots := r.FormValue("show_dotfiles") == "true"
				target := r.FormValue("boot_target")

				// Live toggle showDots on backend if changed!
				triggers := []string{"status text: GadTools preferences saved"}
				if dots != showDots.Load() {
					showDots.Store(dots)
					triggers = append(triggers, refreshTrigger)
				}
				wbui.SetTrigger(w, triggers...)

				summary := fmt.Sprintf("Saved Profile=%q | Mode=%s | Speed=%s | Dotfiles=%v | Target=%s",
					filepath.Clean(prof), mode, speed, dots, target)
				return wbui.Readout(summary, true)
			},
		},
	}
}

func formatBytesShort(b int64) string {
	const (
		kb = 1024
		mb = 1024 * kb
		gb = 1024 * mb
	)
	switch {
	case b >= gb:
		return fmt.Sprintf("%.1fG", float64(b)/float64(gb))
	case b >= mb:
		return fmt.Sprintf("%dM", b/mb)
	case b >= kb:
		return fmt.Sprintf("%dK", b/kb)
	default:
		return fmt.Sprintf("%dB", b)
	}
}
