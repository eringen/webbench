# Webbench 3.1

A faithful **Amiga Webbench 3.1** (Kickstart 40.68 / Webbench 40.42) web desktop, UI component library, and Go SDK — compiled into **one single self-contained binary** (embedding the frontend, Topaz fonts, talkDOM, UI library, and the **fish** shell itself).

## Build & Run Single Binary

```bash
# Native build (macOS or Linux/NixOS)
go build -o webbench .
./webbench

# Serve over encrypted HTTPS (auto-generated ECDSA P-256 TLS cert, or pass -tls-cert / -tls-key)
./webbench -https -addr 0.0.0.0:8443

# Cross-compile single binary for NixOS x86_64
GOOS=linux GOARCH=amd64 go build -o webbench-linux-amd64 .
```

Open [http://127.0.0.1:8080](http://127.0.0.1:8080) (or `https://...:8443` with `-https`) and sign in with your **host OS username and password**.

## Key Capabilities

0. **Host OS Authentication Gate** — Without signing in, the desktop, `wb.js`, `filesystem.md`, shell, and file endpoints are completely blocked (`401 Unauthorized`). Credentials are verified directly against the host OS (macOS OpenDirectory/PAM via `dscl`/`su` over an ephemeral PTY, or Linux/NixOS PAM via `/run/wrappers/bin/su` / `/bin/su` — never passing passwords in process arguments), issuing an `HttpOnly; SameSite=Strict` 256-bit session cookie with CSRF origin validation, CSP headers, and brute-force rate limiting.

1. **Live Memory on Top Webbench Bar** — Declaratively polls `/api/mem` (`poll: 3s`) to display live free and used RAM from `/proc/meminfo` (Linux/NixOS) or `sysctl hw.memsize` + `vm_stat` (macOS).
2. **System Drives, Current User Drawer & SDK Apps Drawer** — Automatically mounts host drives, adds a `## Drawer: <username>` home drawer, and publishes registered SDK apps under `## Drawer: Apps` in [`filesystem.md`](./filesystem.md).
3. **Embedded Single-Binary Fish Shell (`Tools → Fish Shell (CLI)`)** — Compiles standalone **[fish](https://fishshell.com)** directly into the `webbench` Go binary via `//go:embed` (`vendor-fish/fish-{darwin,linux}-{arm64,amd64}.gz`) and runs it without installing `fish` on the host OS (via anonymous RAM `memfd_create` on Linux/NixOS or `./fish/.bin/fish` inside the project folder on macOS). All configuration (`./fish/config/fish/config.fish`) and history (`./fish/data/fish/fish_history`) stay inside the project folder.
4. **Live File Manipulations & External Sync** — Create drawers/files, edit & save text files in MultiView, duplicate (`Copy_of_...`), rename, and delete, with automatic watched-directory detection for external OS file changes.
5. **GadTools / Intuition UI Library & Go SDK** — Build custom Webbench 3.1 & NixOS tools using [`ui/webbench-ui.css`](./ui/webbench-ui.css), [`ui/webbench-ui.js`](./ui/webbench-ui.js), and [`pkg/wbui`](./pkg/wbui/wbui.go) (`Tabs`, `BevelBox`, `Cycle ↻`, `Checkbox`, `MX Radio`, `Double-Bevel StringInput`, `Slider`, `Gauge`, `Listview`, `PollReceiver`, `SubmitButton`). See **[`SDK.md`](./SDK.md)** and open **Tools → GadTools Gallery** or **Tools → SysMonitor** inside Webbench!
