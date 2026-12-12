# Webbench 3.1

An Amiga-inspired desktop for your browser, backed by your real macOS or Linux machine. Browse drives and folders, edit files, open an interactive fish terminal, and build desktop apps with the included Go SDK.

Webbench ships as a **single executable** containing the desktop frontend, Topaz fonts, talkDOM, UI components, a statically linked Git engine (`go-git`), a pure-Go SSH manager, a Directory Opus-style dual-pane file manager (**WBOpus**), a statically linked host-network proxy browser (**WBBrowser**), a browser IDE (**WBCode**), and a platform-specific fish shell. No separate frontend build, CDN access, git binary, `ssh-keygen`, browser binary, or fish installation is needed to use the desktop.

![Webbench desktop with a sample home drawer and the embedded fish terminal](docs/screenshots/desktop.png)

*The desktop running on macOS with sample folders and an interactive fish terminal.*

## What you can do

- **Explore your machine.** Open mounted drives, your home drawer, and registered apps from the desktop, select multiple icons or rows with **rubberband (marquee) drag-selection** or `Shift`/`Ctrl`/`Cmd`-click across the desktop and drawer windows, and toggle browser **fullscreen mode** from the top-right screen gadget.
- **Work with real files.** Create, rename, duplicate, edit, **upload** (drawer **Upload** button), **download** (**Icons → Download**), and delete files and folders. **MultiView** displays text, images (`PNG`, `JPEG`, `GIF`, `WebP`, `BMP`, `ICO`, `AVIF`, `SVG` with Fit / 1:1 zoom, `BUSY` loading indicator, and `[WxH]` pixel dimensions), and binary previews; watched directories refresh when files change outside Webbench.
- **Use a real terminal.** The embedded fish shell runs in a PTY with full-screen TUI support (`vim`, `nvim`, `htop`, `less` via alternate screen buffer, scroll regions, and automatic window resize), distinct theme-aware colors for folders/files/executables/symlinks/archives, completion, command history, and streamed output.
- **Code in the browser (WBCode).** Open **WBCode** for a statically linked, zero-dependency browser IDE with a host-filesystem Explorer, multi-tab syntax-highlighted editor, workspace search, isolated `./wbcode/` settings, and an integrated project-local `fish` terminal.
- **Dual-pane file manager (WBOpus).** Open **WBOpus** for an Amiga Directory Opus-style Source/Destination dual-pane file manager with toggle/pattern selection, Copy, Copy As, Move, Rename, MakeDir, Delete, Read, HexRead, GetSizes, Protect (`chmod`), `.zip`/`.tar.gz` archiving, Upload/Download, and keyboard shortcuts (`Tab`, `F5`–`F8`).
- **Browse via host network (WBBrowser & Chromium).** Open **WBBrowser** for a 100% statically linked, zero-dependency host-network proxy browser with complete cookie, storage, settings, and anti-SSRF host isolation (`./browser/`), or open **Chromium** for a full headless Chromium instance rendered over CDP into a WebGL/2D Canvas viewport (`./chromium/`).
- **Manage SSH keys & daemon.** Use **SSH Manager** to generate OpenSSH keys (`ed25519`, `ecdsa`, `rsa`), organize keys into groups, inspect public keys and SHA256 fingerprints, manage `authorized_keys`, and restart/activate `sshd` via `sudo`.
- **Customize the desktop (Workbench 3.1 Prefs).** Open the **Prefs** drawer on the desktop to configure **Palette**, **WBPattern**, **Font**, **Pointer**, **ScreenMode**, **IControl**, **Time**, and **Sound** (DisplayBeep flash & retro audio tone) with live **Save / Use / Reset** controls.
- **Manage processes (WBTask).** Inspect host tasks using `ps`, sort live by **CPU %**, **MEM %**, **RSS**, **PID**, or **Name** (ascending/descending), filter by command/user/PID, inspect full command lines, and send `SIGTERM`, `SIGKILL`, `SIGSTOP`, or `SIGCONT` with confirmation requesters.
- **Monitor the host.** See live memory usage in the desktop bar and open the included SysMonitor app.
- **Unpack archives.** Browse archive contents and extract files into a selected drawer with Unpacker.
- **Manage NixOS.** When running on NixOS, use **NixOS Config** to create or edit system configurations with a GUI or raw `.nix` editor, inspect and switch/roll back system generations, clone or pull configuration repos with the statically linked Git engine, and run `nixos-rebuild`.
- **Manage Docker.** Use WBDocker to inspect containers, resource usage, and image sizes, start or stop containers, remove images, and prune unused resources.
- **Build desktop tools.** Compose windows, forms, tabs, buttons, and other GadTools-inspired controls with `pkg/wbui`. The GadTools Gallery demonstrates the components.

File operations and terminal commands affect the host machine directly. Webbench is a remote administration interface, not an emulated filesystem or sandbox.

## Included apps

Double-click the **Apps** drawer on the desktop, then double-click an app to open it. Apps use Webbench's shared Amiga-inspired windows and controls.

| App | Purpose |
| --- | --- |
| **WBCode** | Statically linked, zero-dependency browser IDE editing the host filesystem with isolated `./wbcode/` settings and an integrated local `fish` terminal. |
| **WBOpus** | Amiga Directory Opus-style dual-pane (SRC/DST) orthodox file manager with copy/move/rename/delete, pattern select, `GetSizes`, `Protect` (`chmod`), `Read`/`HexRead`, `.zip`/`.tar.gz` archiving, upload/download, and keyboard shortcuts. |
| **WBBrowser** | 100% statically linked pure-Go host-network proxy browser with isolated server-side cookies (`./browser/data/cookies.json`), opaque-origin iframe sandboxing, anti-SSRF dial filtering, and separate `./browser/config/settings.json`. |
| **Chromium** | Full headless host Chromium rendered over CDP WebSocket into a WebGL/2D Canvas viewport with project-local `./chromium/` profile and optional portable Chrome-for-Testing provisioning (`-provision-chromium`). |
| **NixOS Config** | Detect NixOS, create/edit configurations via GUI or raw `.nix` files, manage generations, clone/pull Git config repos, and run `nixos-rebuild`. |
| **SSH Manager** | Generate, name, and group OpenSSH keys, inspect public keys/fingerprints, edit `authorized_keys`, and restart/activate SSH via `sudo`. |
| **WBDocker** | Manage containers and images across configured Docker contexts. |
| **WBTask** | Task manager built with Go stdlib + `ps`; sort by CPU %, MEM %, RSS, PID, or Name, filter/inspect processes, and send signals (`TERM`, `KILL`, `STOP`, `CONT`). |
| **Unpacker** | Preview and extract TAR, ZIP, GZ, TAR.GZ, and TGZ archives. |
| **SysMonitor** | View host information, live memory usage, and mounted-volume capacity. |
| **GadTools Gallery** | Explore the shared UI components and Go SDK controls. |

![Apps drawer with all 11 registered apps and both WBCode and WBOpus selected](docs/screenshots/apps-drawer.png)

### WBCode

**WBCode** is a VS Code-style browser IDE statically linked directly into the `webbench` binary with zero external dependencies (no Node.js, Electron, or CDN required).

![WBCode with a Go file open, its workspace tree expanded, and the integrated fish terminal below the editor](docs/screenshots/wbcode.png)

- **Host Filesystem Workspace**: Open any host folder via the shared File Browser, browse a collapsible Explorer tree, create files/folders, edit multiple files in tabs with line numbers and syntax highlighting, use Quick Open (`Ctrl/Cmd+P`), Save (`Ctrl/Cmd+S`), and run workspace-wide search.
- **Project-Local Isolated Storage & Hot-Exit**: All settings and full workspace session state (open tabs, unsaved drafts, cursor/scroll positions, expanded folders, search query, and terminal state) live under `./wbcode/config/settings.json`, `./wbcode/data/state.json`, and `./wbcode/cache/` (relative to `-project`), never touching `~/.config/Code` or `~/.vscode`.
- **Integrated Local Fish Terminal**: The built-in terminal pane uses Webbench's embedded, project-isolated `fish` PTY shell anchored to the active workspace directory.

### WBOpus

**WBOpus** is an Amiga Directory Opus 4-inspired dual-pane orthodox file manager built with Go standard library packages and zero external dependencies.

![WBOpus with SDK.md selected in the source pane and the Examples drawer open in the destination pane](docs/screenshots/wbopus.png)

- **Dual Source/Destination Panes**: Click either pane (or press `Tab`) to flip `SRC` and `DST`, jump across mounted volumes via the quick drive strip, cycle sorting (`Name`, `Size`, `Date`), toggle hidden dotfiles, swap panes, or sync `DST` to `SRC`.
- **DOpus Selection & Command Bank**: Click rows to toggle multi-selection (`Shift+Click` for range select), use `All`, `None`, `Toggle`, or wildcard `Pattern` (`*.go`, `*.png`), and run **Copy** (`F5`), **Copy As**, **Move** (`F6`), **Rename**, **MakeDir** (`F7`), **NewFile**, **Delete** (`F8`), **Read**, **HexRead**, **GetSizes**, **Protect** (`chmod`), **Archive** (`.zip` / `.tar.gz`), **Upload**, **Download**, and **Shell** anchored at the Source directory.

### WBBrowser

**WBBrowser** is a 100% statically linked pure-Go host-network proxy browser compiled directly into `webbench` with zero external browser binaries or shared library dependencies. All HTTP/HTTPS traffic uses the **host computer's network** (DNS, VPN, LAN devices, and `127.0.0.1` services).

![WBBrowser displaying a local documentation page with its request visible in the Proxy Traffic log](docs/screenshots/wbbrowser.png)

- **Upstream Cookie & Storage Separation**: Upstream `Set-Cookie` headers are never forwarded to your local browser, and your local browser's cookies are never sent upstream. All proxied cookies live strictly in `./browser/data/cookies.json`, while pages render inside a sandboxed `<iframe>` without `allow-same-origin` (enforcing an opaque origin with isolated in-memory `localStorage`/`sessionStorage`, response-header `CSP` sandboxing, and `Permissions-Policy` blocking camera/mic/geolocation/USB/clipboard).
- **Website-to-Host SSRF Isolation**: Dial-time IP validation blocks link-local addresses (`169.254.0.0/16`, `fe80::/10`), known Alibaba/EC2 metadata endpoints, and Webbench's own server port on loopback. It also blocks loopback (`127.0.0.1`), shared-address space (`100.64.0.0/10`), and private LAN ranges (`10.x`, `172.16.x`, `192.168.x`) by default until explicitly enabled via **Allow Local / Private LAN Access** in Settings.
- **Separate Settings (`./browser/config/settings.json`)**: Configure Homepage, User-Agent, JavaScript toggle, Image loading toggle, **Allow Local / Private LAN Access**, and **Allow Self-Signed TLS** (for LAN routers, Proxmox, NAS, etc.) independently from your browser.
- **Built-in Developer Tools & Proxy Traffic Watcher**: Toggle **DevTools** or **Proxy Log** in the toolbar to open an Amiga-styled docked inspector with **Console** (live log/error capture + JS evaluator inside the sandboxed page), **Network** (`fetch`/`XHR` traffic monitor), **Proxy Traffic** (live auto-polling server-side proxy watch showing every upstream request, redirect, MIME type, byte size, latency, cookies sent/set, and SSRF/network errors with live filter & Pause/Resume), **Elements** (DOM snapshot & counts), and **Storage** (isolated server-side cookies + in-memory `localStorage`/`sessionStorage`).
- **Session State & Clear Data**: Remembers the last visited URL in `./browser/data/state.json` and provides a **Clear Data** button to wipe isolated cookies, history, and `./browser/cache/`.

### Chromium

**Chromium** runs a full headless Chromium instance on the host machine and streams frames over Chrome DevTools Protocol (CDP) into a WebGL (with 2D Canvas fallback) viewport inside Webbench:

- **Zero-Config Discovery & Portable Provisioning**: Automatically detects system Chromium/Chrome/Brave (including Ubuntu Snap with automatic confinement fallbacks), or click **Provision** (or run `./webbench -provision-chromium`) to download portable Chrome for Testing into `./chromium/runtime/`.
- **Isolated Profile**: Uses one active Chromium window with a dedicated profile, session state, and cache under `./chromium/{data,cache}` (separate from both your personal Chrome profile and WBBrowser's `./browser/`), with a **Clear Data** button that wipes profile/cache while keeping the provisioned runtime.

![Chromium rendering the sample workspace documentation in a WebGL viewport](docs/screenshots/chromium.png)

### SSH Manager

**SSH Manager** uses pure-Go `golang.org/x/crypto/ssh` (statically linked—no `ssh-keygen` required) to manage keys and the host SSH daemon.

![SSH Manager’s Create Key tab with an ed25519 key named id_ed25519_work in the work group](docs/screenshots/sshman.png)

- **Keys & Public Key Inspector**: Lists keys from `~/.ssh` (`General`) and named groups under `~/.ssh/groups/<group>/`, with group filters, a **Public Key** inspector displaying the `SHA256:` fingerprint and copyable OpenSSH `.pub` key, **Authorize** (adds to `authorized_keys`), and **Delete**.
- **Create Key**: Generates OpenSSH-format key pairs (`ed25519`, `ecdsa-256`, `ecdsa-384`, `ecdsa-521`, `rsa-4096`, `rsa-2048`) with custom name, group, comment, and optional passphrase (`0600` private key permissions).
- **Authorized Keys**: Inspects `~/.ssh/authorized_keys`, lets you paste new public keys, and removes entries with confirmation.
- **Service & Sudo**: Detects `sshd`/`ssh` (Linux/NixOS) or `com.openssh.sshd` (macOS) and runs `restart`, `reload`, `start`, `stop`, or `status` via `sudo -S`, piping the password exclusively over stdin (never on the command line or stored).

### Workbench 3.1 Prefs

Double-click the **Prefs** drawer on the desktop (or choose **Webbench → Prefs...**) to customize Webbench with 8 AmigaOS 3.1-style preference editors, each supporting **Save** (persisted in `localStorage` and applied before first paint), **Use** (current session), and **Reset Defaults**:

- **Palette**: Classic Workbench 3.1, Ember Dark, Workbench 1.3, MagicWB, Amber CRT, and Green CRT.
- **WBPattern**: Desktop patterns (`Solid`, `50% Dither`, `Grid`, `Diagonal`, `Checkered`, `Stripes`, `Dots`), window patterns, and backdrop border.
- **Font**: `TopazPlus A1200`, `Topaz A1200`, or `System Monospace` at `14px`, `16px`, or `18px`.
- **Pointer**: Pixel-crisp AmigaOS 3.1, Workbench 1.3, High-Contrast, and Ember mouse pointer sprites in `18px`, `24px`, or `30px`.
- **ScreenMode & IControl**: Toggle topbar memory readout, titlebar drag stripes, desktop backdrop, icon grid density (`Compact`, `Normal`, `Spacious`), and hidden dotfiles.
- **Time & Sound**: Configure 24h/12h clock format, seconds, ISO date, Amiga **DisplayBeep** screen flash, and retro square-wave audio tone pitch/volume.

![The eight editors in the Prefs drawer alongside the Palette editor with Classic Workbench 3.1 selected](docs/screenshots/prefs.png)

### NixOS Config

**NixOS Config** automatically detects NixOS hosts via `/etc/NIXOS` and reads release metadata from `/etc/os-release`. On non-NixOS hosts, system rebuild and generation switching are disabled with a warning banner while the GUI config builder, `.nix` file editor, and embedded Git client remain available for previewing and preparing configurations.

![NixOS GUI Config editor showing hostname, bootloader, networking, services, and system packages](docs/screenshots/nixos.png)

- **Overview & Rebuild** displays host NixOS status, active generation, config directory mode (`flake.nix` vs `configuration.nix`), and lets you run `nixos-rebuild` (`switch`, `boot`, `test`, `dry-build`, `dry-activate`) with an optional flake target and `--upgrade`, `--impure`, or `--show-trace` flags.
- **GUI Config** parses existing `configuration.nix` / `webbench.nix` settings and provides GadTools controls for hostname, time zone, locale, `system.stateVersion`, bootloader (`systemd-boot`, `grub`, `none`), NetworkManager, OpenSSH, firewall, Docker, PipeWire, Flakes, unfree packages, auto-upgrade, and `environment.systemPackages`, with **Save Config** and **Save & Rebuild**.
- **Nix Files** lists `.nix` files in the active configuration directory and lets you create or edit any `.nix` file directly.
- **Generations** lists previous NixOS system builds (via `nixos-rebuild list-generations --json` with fallback to `/nix/var/nix/profiles/system-*-link`), letting you **Switch** to a specific generation, **Rollback Previous**, or **Collect Garbage** (`nix-collect-garbage -d`).
- **Git Repo** uses a **statically linked pure-Go Git implementation (`go-git`)** compiled directly into Webbench—no external `git` binary is required. Inspect branch/commit status and recent commits, **Clone Repo** (with optional branch and HTTPS access token), **Pull Latest**, or **Pull & Rebuild**.

System rebuilds, config writes, generation switches, rollbacks, garbage collection, and repository clones use Webbench's system confirmation requesters. Performing host rebuilds or writing to `/etc/nixos` requires an account with the necessary permissions on the NixOS host.

### Unpacker

Choose **Browse archives…** to select a host archive through the shared file browser and preview its entries. Choose **Choose drawer…** to select the destination, then **Extract**. Extraction creates a new subdirectory inside that drawer and displays its path on completion. A plain GZ archive produces a single decompressed file.

Unpacker supports regular files and directories, with limits of 10,000 entries and 512 MiB of extracted file data. Archive paths are validated, and a failed extraction removes its partially created output directory.

### WBDocker

WBDocker discovers the Docker contexts configured for the account running Webbench. Select a context under **Docker agents** to inspect its daemon.

- **Containers** lists running and stopped containers, their status, CPU percentage, RAM used and limit, RAM percentage, and disk size. **Start** and **Stop** control individual containers.
- **Disk** shows the container's writable layer size, followed by the combined image and writable layer size in parentheses. Mounted volumes have separate storage usage.
- **Images** lists image names, IDs, and individual image sizes, with a **Remove** button for each image.
- **Refresh** updates the lists and resource readings. Stopped containers display a dash for CPU and RAM usage.
- **Prune** removes stopped containers, unused networks, dangling images, and unused build cache in the selected context.

Stopping containers, removing images, and pruning use Webbench's system confirmation requesters.

The Docker executable must be available on the Webbench process's `PATH`, and its account must have access to the selected daemon. If the executable is missing, the app displays **docker not installed**. Connection failures and unavailable resource statistics appear inside the app.

### WBTask

**WBTask** is a host task manager built exclusively with Go standard library packages and `ps` (supporting both macOS BSD `ps` and Linux `ps` with automatic fallback).

![WBTask showing live host resource gauges and processes matching the kworker filter](docs/screenshots/wbtask.png)

- **Live Host Overview**: Auto-polls every 3 seconds to display CPU load and host RAM gauges alongside total, running, sleeping, stopped, and zombie task counts.
- **CPU & Memory Sorting + Filtering**: One-click **Quick Sort** buttons (`CPU %`, `MEM %`, `RSS`, `PID`, `Name`) toggle descending/ascending order immediately, alongside keyword filtering (name, command, user, PID), `All Tasks` / `My Tasks` scope, and a full-height process list that resizes dynamically with the window.
- **Process Inspector & Signals**: Click **Info** on any process to inspect its PPID, full command line, RSS, and elapsed time, and send `SIGTERM`, `SIGKILL`, `SIGSTOP`, or `SIGCONT` gated by Webbench confirmation requesters (with built-in protection against signaling PID `<= 1` or Webbench's own process).

## Screenshots

The **GadTools Gallery** demonstrates the Go SDK's controls alongside **SysMonitor**, which displays live memory and disk usage.

![GadTools Gallery form controls alongside SysMonitor's live resource gauges](docs/screenshots/apps.png)

**Unpacker** previews an archive's contents with a destination drawer selected for extraction.

![Unpacker showing a sample ZIP archive, its files, and the selected destination drawer](docs/screenshots/unpacker.png)

**WBDocker** shows container status alongside CPU, RAM, and disk usage.

![WBDocker Containers tab with live CPU, RAM, and disk usage](docs/screenshots/wbdocker-containers.png)

The **Images** tab displays image sizes and removal controls.

![WBDocker Images tab showing image names, IDs, sizes, and Remove buttons](docs/screenshots/wbdocker-images.png)

**Tools → Fish Config** opens the project’s fish configuration in MultiView. **Tools → Clock** opens the analog and digital clock alongside it.

![MultiView displaying config.fish next to the Workbench Clock](docs/screenshots/multiview.png)

The **login screen** gates access to the desktop and host operations.

![Webbench login screen with OS username and password fields](docs/screenshots/login.png)

Screenshots were captured from the running application using a temporary local preview session and sample workspace. Resource readings come from the capture machine.

## Quick start

Download the executable for your OS and architecture from [GitHub Releases](https://github.com/eringen/webbench/releases). Linux and macOS builds are available for `amd64` (Intel/AMD) and `arm64` (ARM/Apple Silicon). Rename the downloaded executable to `webbench`, then run `chmod +x ./webbench` and `./webbench`. Each release includes `checksums.txt` with SHA-256 hashes.

Build from the repository using Go 1.27.5 or later:

```sh
make build
./dist/webbench
```

Open [http://127.0.0.1:8080](http://127.0.0.1:8080) and sign in with the **OS account that owns the Webbench process**. Run Webbench as your ordinary user, from a directory you own and can write to.

If you already have a binary for your platform, Go and the source tree are not needed at runtime:

```sh
chmod +x ./webbench
./webbench
```

The default listener is loopback-only. On first launch, Webbench generates `filesystem.md` and prepares its local fish configuration and data directories.

## Build for macOS and Linux

Embedded fish payloads and statically linked Git (`go-git`) are included for all four targets. Use the included [Makefile](Makefile) from the repository root to build optimized, stripped binaries into `dist/`:

```sh
# Build all Linux (statically linked) and macOS binaries
make all

# Or build by platform
make linux   # dist/webbench-linux-amd64, dist/webbench-linux-arm64
make macos   # dist/webbench-darwin-amd64, dist/webbench-darwin-arm64
make build   # dist/webbench (current host)
```

Copy the matching executable to the target machine. The build embeds the assets as they exist at compile time; rebuild after changing the frontend or embedded shell payloads.

The host still provides OS authentication, PTY support, and commands you run inside the terminal. Linux/NixOS authentication uses the host's `su`/PAM setup; macOS uses OpenDirectory through `dscl`, with a `su` fallback.

## Publishing releases

The [Build and release workflow](.github/workflows/release.yml) tests on Linux and macOS and checks all four release builds on pushes to `main` and pull requests. Push a version tag to publish a release after these checks pass:

```sh
git tag -a v3.1.0 -m "Webbench v3.1.0"
git push origin v3.1.0
```

Use a new version tag for each release: `v1`, `v3.1`, and `v3.1.0` are all supported. Tags such as `v3.2.0-rc.1` produce prereleases. The workflow uploads the four standalone executables and `checksums.txt`, generates release notes, and publishes only after all uploads succeed. Publishing a release through GitHub also triggers the binary build. It uses GitHub's built-in token; no additional secrets are required.

To add binaries to an existing release, open **Actions → Build and release → Run workflow**, select `main`, and enter its version tag in the **tag** field. The workflow tests and builds the source at that exact tag. Rerunning a failed release completes its draft or uploads missing files to a published release without replacing existing assets. A manual run against a branch with no tag entered only runs validation.

Download the `webbench-linux-*` or `webbench-darwin-*` assets to run the application. GitHub also automatically lists **Source code (zip)** and **Source code (tar.gz)**; those are source archives, not executable downloads.

To verify downloaded files, place the executables and `checksums.txt` in the same directory and run `sha256sum --check --ignore-missing checksums.txt` on Linux. On macOS, use `shasum -a 256 ./webbench-darwin-arm64` (or the `amd64` filename) and compare the result with its entry in `checksums.txt` before renaming the executable.

## Configuration

Use `./webbench -h` to see the available flags.

| Flag | Default | Purpose |
| --- | --- | --- |
| `-addr` | `127.0.0.1:8080` | HTTP or HTTPS listen address. |
| `-https` | `false` | Enable TLS; generate a temporary self-signed certificate if no certificate pair is supplied. |
| `-tls-cert`, `-tls-key` | Unset | Use a PEM certificate and private key; supply both. |
| `-allow-user` | Unset | Further restrict login to a named account. Its UID must still match the server's effective UID. |
| `-trusted-proxies` | Unset | Comma-separated proxy IPs/CIDRs trusted to supply forwarded scheme and client IP information. |
| `-fs` | `filesystem.md` | Location of the generated desktop filesystem description. |
| `-project` | Working directory | Root for project-local `./fish`, `./browser`, `./chromium`, and `./wbcode` storage. |
| `-dir` | Unset | Serve frontend files from a directory instead of the embedded assets. |
| `-dotfiles` | `false` | Include hidden files in drawers. |
| `-provision-fish` | `false` | Prepare the embedded fish runtime and local configuration, then exit. |
| `-provision-chromium` | `false` | Download/setup portable Chrome for Testing into `./chromium/runtime` and exit. |
| `-allow-root` | `false` | Explicitly permit root operation. Avoid this for ordinary use. |

For example, keep runtime files in a dedicated directory:

```sh
mkdir -p "$HOME/.local/share/webbench"
./webbench \
  -project "$HOME/.local/share/webbench" \
  -fs "$HOME/.local/share/webbench/filesystem.md"
```

`-project` controls fish's local storage. It does **not** restrict which host files the desktop or terminal can access.

## HTTPS and remote access

For remote use, supply a certificate trusted by your clients:

```sh
./webbench -addr 0.0.0.0:8443 \
  -tls-cert /path/to/cert.pem \
  -tls-key /path/to/key.pem
```

For local TLS testing, `./webbench -https -addr 127.0.0.1:8443` generates an in-memory self-signed certificate. Browsers will not trust it automatically, and it changes when the process restarts.

When using a reverse proxy, keep the backend on loopback or a restricted network, configure only the actual proxy addresses in `-trusted-proxies`, and have the proxy enforce HTTPS and overwrite forwarded headers. Requests from a configured proxy must report `X-Forwarded-Proto: https`, including proxies on loopback. Direct loopback HTTP remains available when that peer is not configured as a proxy.

## Authentication and security model

Webbench is designed for **one OS account**, with separate browser sessions. Login is restricted to the server process's effective UID; `-allow-user` can narrow that restriction further. Authentication does not create a sandbox or switch the server into another user's account.

The authentication layer includes:

- Random 256-bit session tokens and HttpOnly, SameSite=Strict cookies; Secure cookies for recognized HTTPS requests.
- Session-bound CSRF tokens and full origin checks for authenticated mutations.
- Per-session terminal, WBBrowser proxy token, and Chromium ownership with logout/expiry revocation.
- Dial-time anti-SSRF IP filtering and opaque-origin iframe plus response-header CSP sandboxing for WBBrowser, including direct navigation to proxy URLs. Proxy connections ignore environment proxy variables so destination checks cannot be bypassed.
- A minimal shell environment that avoids inheriting arbitrary server environment variables.
- Five login attempts per minute per IP/account, fail-closed counter capacity, two concurrent credential checks, and at most 128 active sessions.
- A 12-hour idle session timeout and a 24-hour maximum lifetime. Memory/traffic polling and terminal/Chromium streams do not refresh idle expiry.

The login page and its assets are public; the desktop and operational APIs require a valid session. Passwords are verified against the host OS rather than stored in an application password database.

Startup security checks run before runtime preparation. Login throttling fails closed at capacity, and active sessions are bounded. Use a non-root account and a project directory writable only by that account. Webbench still grants the authenticated owner real host control; it is not a public multi-user service. See the [security review and operational limits](docs/security-review.md) for the implemented protections, verification, and remaining boundaries.

## Runtime files

Single-executable distribution still creates writable runtime state:

| Path | Contents |
| --- | --- |
| `filesystem.md` | Generated drive, drawer, and app description; updated during use. |
| `fish/config/fish/` | Fish configuration, functions, and Webbench integration hooks. |
| `fish/data/fish/` | Fish history and persistent shell data. |
| `fish/cache/fish/` | Shell cache. |
| `fish/.bin/fish` | Extracted shell on macOS and the Linux disk fallback. |
| `browser/config/`, `browser/data/`, `browser/cache/` | Isolated WBBrowser settings (`config/settings.json`), server-side cookies (`data/cookies.json`), last URL (`data/state.json`), and cache (`cache/`), clearable via **Clear Data**. |
| `chromium/runtime/`, `chromium/data/`, `chromium/cache/` | Portable Chrome for Testing runtime (`runtime/`), isolated Chromium profile and last URL (`data/`), and cache (`cache/`). **Clear Data** wipes `data/` and `cache/` while preserving `runtime/`. |
| `wbcode/config/`, `wbcode/data/`, `wbcode/cache/` | Isolated WBCode IDE settings (`settings.json`), workspace/hot-exit state (`state.json`), and cache. |

App and shell paths (`fish/`, `browser/`, `chromium/`, `wbcode/`) are relative to `-project`; `-fs` is configured independently. On Linux, Webbench first attempts to execute the embedded shell from an anonymous memory-backed file. Your host's files remain in their original locations.

## Develop apps and UI

Read the [SDK guide](SDK.md) for component examples and app registration, and [AGENTS.md](AGENTS.md) for mandatory AmigaOS 3.1 UI styling tokens, bevel rules, cursors, and framework consistency conventions. Start with [apps.go](apps.go) for the bundled applications and [pkg/wbui](pkg/wbui/wbui.go) for the Go builders.

The frontend uses declarative talkDOM interactions with the shared [UI stylesheet](ui/webbench-ui.css) and [UI methods](ui/webbench-ui.js). For local frontend development:

```sh
go run . -dir .
```

State-changing app endpoints must use POST and comply with the authentication and CSRF middleware. The desktop loads `ui/wb-csrf.js` to attach CSRF headers to frontend requests.

Run the test suite with:

```sh
go test ./...
go test -race ./...
```

Tests cover backend operations, UI components, and authentication/session controls. Credential verification is mocked in the login tests; verify real OS login behavior on each deployment platform.

## Credits

Webbench's visual language is inspired by AmigaOS 3.1, Intuition, and GadTools. It includes Topaz fonts from [rewtnull/amigafonts](https://github.com/rewtnull/amigafonts), [talkDOM](https://talkdom.org), [go-git](https://github.com/go-git/go-git), and the [fish shell](https://fishshell.com).
