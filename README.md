# Webbench 3.1

A faithful **Amiga Webbench 3.1** (Kickstart 40.68 / Webbench 40.42) web desktop, UI component library, and Go SDK — backed by [`filesystem.md`](./filesystem.md), styled with **[rewtnull/amigafonts](https://github.com/rewtnull/amigafonts)** (`TopazPlus_a1200` / `Topaz_a1200` at native `16px`), and powered by **[talkDOM](https://talkdom.org)**.

## Run Webbench

```bash
go run .
```

Open [http://127.0.0.1:8080](http://127.0.0.1:8080). Flags:

```bash
go run . -addr 127.0.0.1:8080 -fs filesystem.md -dir . -dotfiles=false
```

## Key Capabilities

1. **Live Memory on Top Webbench Bar** — Declaratively polls `/api/mem` (`poll: 3s`) to display live free and used RAM from `/proc/meminfo` (Linux/NixOS) or `sysctl hw.memsize` + `vm_stat` (macOS).
2. **System Drives, Current User Drawer & SDK Apps Drawer** — Automatically mounts host drives, adds a `## Drawer: <username>` home drawer, and publishes registered SDK apps under `## Drawer: Apps` in [`filesystem.md`](./filesystem.md).
3. **Interactive PTY Shell (`Tools → Shell (CLI)` or `Shell` inside any Drawer)** — Spawns a persistent interactive `$SHELL -i` (`zsh`, `bash`, `fish`, `sh`) attached to a real kernel PTY (`pty_darwin.go` / `pty_linux.go`) with server-side VT100/ANSI emulation, live SSE streaming, `Tab` completion, `↑`/`↓` readline/ZLE history, `Ctrl+C` / `Ctrl+D` / `Ctrl+L` / `Ctrl+R`, clipboard paste, and live reflection of the active shell, subshells, and foreground command in both the Shell window and top Webbench bar.
4. **Live File Manipulations & External Sync** — Create drawers/files, edit & save text files in MultiView, duplicate (`Copy_of_...`), rename, and delete, with automatic watched-directory detection for external OS file changes.
5. **GadTools / Intuition UI Library & Go SDK** — Build custom Webbench 3.1 & NixOS tools using [`ui/webbench-ui.css`](./ui/webbench-ui.css), [`ui/webbench-ui.js`](./ui/webbench-ui.js), and [`pkg/wbui`](./pkg/wbui/wbui.go) (`Tabs`, `BevelBox`, `Cycle ↻`, `Checkbox`, `MX Radio`, `Double-Bevel StringInput`, `Slider`, `Gauge`, `Listview`, `PollReceiver`, `SubmitButton`). See **[`SDK.md`](./SDK.md)** and open **Tools → GadTools Gallery** or **Tools → SysMonitor** inside Webbench!
