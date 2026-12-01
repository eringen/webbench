# Webbench 3.1

A faithful **Amiga Webbench 3.1** (Kickstart 40.68 / Webbench 40.42) web desktop backed by a Go server and a structured [`filesystem.md`](./filesystem.md) file, styled with **[rewtnull/amigafonts](https://github.com/rewtnull/amigafonts)** (`TopazPlus_a1200` / `Topaz_a1200` at native `16px`), and powered by **[talkDOM](https://talkdom.org)**.

## Run the Go Backend

```bash
go run .
```

Open [http://127.0.0.1:8080](http://127.0.0.1:8080). Flags:

```bash
go run . -addr 127.0.0.1:8080 -fs filesystem.md -dir . -dotfiles=false
```

## Key Capabilities

1. **Live Memory on Top Webbench Bar** — The top screen bar declaratively polls `/api/mem` (`receiver="membar get: /api/mem apply: text poll: 3s"`) to display live free and used RAM from `/proc/meminfo` (Linux/NixOS) or `sysctl hw.memsize` + `vm_stat` (macOS), plus active shell info.
2. **System Drives & Current User Drawer** — Automatically lists mounted host drives and places a `## Drawer: <username>` home drawer on the desktop, synced to [`filesystem.md`](./filesystem.md).
3. **Real Host Shell CLI (`Tools → Shell (CLI)`)** — Executes commands directly in your host `$SHELL` (`zsh`, `bash`, `fish`, `sh`) with persistent per-window working directories (`cd`), command history (`↑`/`↓`), and automatic `X-TalkDOM-Trigger` desktop/window updates.
4. **Live File Manipulations & External Sync** — Create drawers (`+Drawer` / `Window → New Drawer...`), create files (`+File` / `Window → New File...`), edit & save text files in MultiView (`Edit` / `Save`), duplicate (`Icons → Copy`), rename (`Icons → Rename...`), and delete (`Icons → Delete...`). File changes made in the GUI, in the CLI Shell, or externally on the host OS automatically refresh open Webbench windows via `X-TalkDOM-Trigger`.
