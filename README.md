# Webbench 3.1

An Amiga-inspired desktop for your browser, backed by your real macOS or Linux machine. Browse drives and folders, edit files, open an interactive fish terminal, and build desktop apps with the included Go SDK.

Webbench ships as a **single executable** containing the desktop frontend, Topaz fonts, talkDOM, UI components, a statically linked Git engine (`go-git`), and a platform-specific fish shell. No separate frontend build, CDN access, git binary, or fish installation is needed to use the desktop.

![Webbench desktop with a sample home drawer and the embedded fish terminal](docs/screenshots/desktop.png)

*The desktop running on macOS with sample folders and an interactive fish terminal.*

## What you can do

- **Explore your machine.** Open mounted drives, your home drawer, and registered apps from the desktop.
- **Work with real files.** Create, rename, duplicate, edit, and delete files and folders. MultiView displays text and binary previews; watched directories refresh when files change outside Webbench.
- **Use a real terminal.** The embedded fish shell runs in a PTY with interactive programs, completion, command history, keyboard shortcuts, and streamed terminal output.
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
| **NixOS Config** | Detect NixOS, create/edit configurations via GUI or raw `.nix` files, manage generations, clone/pull Git config repos, and run `nixos-rebuild`. |
| **Unpacker** | Preview and extract TAR, ZIP, GZ, TAR.GZ, and TGZ archives. |
| **WBDocker** | Manage containers and images across configured Docker contexts. |
| **SysMonitor** | View host information, live memory usage, and mounted-volume capacity. |
| **GadTools Gallery** | Explore the shared UI components and Go SDK controls. |

### NixOS Config

**NixOS Config** automatically detects NixOS hosts via `/etc/NIXOS` and reads release metadata from `/etc/os-release`. On non-NixOS hosts, system rebuild and generation switching are disabled with a warning banner while the GUI config builder, `.nix` file editor, and embedded Git client remain available for previewing and preparing configurations.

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

## Screenshots

The **GadTools Gallery** demonstrates the Go SDK's controls alongside **SysMonitor**, which displays live memory and disk usage.

![GadTools Gallery form controls alongside SysMonitor's live resource gauges](docs/screenshots/apps.png)

**Unpacker** previews an archive's contents with a destination drawer selected for extraction.

![Unpacker showing a sample ZIP archive, its files, and the selected destination drawer](docs/screenshots/unpacker.png)

**WBDocker** shows container status alongside CPU, RAM, and disk usage.

![WBDocker Containers tab with live CPU, RAM, and disk usage](docs/screenshots/wbdocker-containers.png)

The **Images** tab displays image sizes and removal controls.

![WBDocker Images tab showing image names, IDs, sizes, and Remove buttons](docs/screenshots/wbdocker-images.png)

The **login screen** gates access to the desktop and host operations.

![Webbench login screen with OS username and password fields](docs/screenshots/login.png)

Screenshots were captured from the running application using a temporary local preview session and sample workspace. Resource readings come from the capture machine.

## Quick start

Build from the repository using Go 1.24 or later:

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
| `-project` | Working directory | Root for local fish configuration, history, cache, and disk runtime. |
| `-dir` | Unset | Serve frontend files from a directory instead of the embedded assets. |
| `-dotfiles` | `false` | Include hidden files in drawers. |
| `-provision-fish` | `false` | Prepare the embedded fish runtime and local configuration, then exit. |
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

When using a reverse proxy, keep the backend on loopback or a restricted network, configure only the actual proxy addresses in `-trusted-proxies`, and have the proxy enforce HTTPS and overwrite forwarded headers. The current backend's loopback exception also accepts HTTP forwarded by a local proxy, so HTTPS enforcement at that proxy is necessary.

## Authentication and security model

Webbench is designed for **one OS account**, with separate browser sessions. Login is restricted to the server process's effective UID; `-allow-user` can narrow that restriction further. Authentication does not create a sandbox or switch the server into another user's account.

The authentication layer includes:

- Random 256-bit session tokens and HttpOnly, SameSite=Strict cookies; Secure cookies for recognized HTTPS requests.
- Session-bound CSRF tokens and full origin checks for authenticated mutations.
- Per-session terminal ownership, logout revocation, and terminal-stream expiry checks.
- A minimal shell environment that avoids inheriting arbitrary server environment variables.
- Per-IP and per-account login attempt counters, plus a cap on concurrent credential checks.
- A 12-hour idle session timeout and a 24-hour maximum lifetime. Memory polling and terminal streams do not refresh idle expiry.

The login page and its assets are public; the desktop and operational APIs require a valid session. Passwords are verified against the host OS rather than stored in an application password database.

There are still known hardening gaps: login attempt tracking fails open when its tables reach capacity, and fish preparation currently happens before the root startup check. Do not launch Webbench with `sudo` or from a directory writable by untrusted users. This project should not be treated as a hardened public-facing or multi-user zero-trust service.

## Runtime files

Single-executable distribution still creates writable runtime state:

| Path | Contents |
| --- | --- |
| `filesystem.md` | Generated drive, drawer, and app description; updated during use. |
| `fish/config/fish/` | Fish configuration, functions, and Webbench integration hooks. |
| `fish/data/fish/` | Fish history and persistent shell data. |
| `fish/cache/fish/` | Shell cache. |
| `fish/.bin/fish` | Extracted shell on macOS and the Linux disk fallback. |

Fish paths are relative to `-project`; `-fs` is configured independently. On Linux, Webbench first attempts to execute the embedded shell from an anonymous memory-backed file. Your host's files remain in their original locations.

## Develop apps and UI

Read the [SDK guide](SDK.md) for component examples and app registration. Start with [apps.go](apps.go) for the bundled applications and [pkg/wbui](pkg/wbui/wbui.go) for the Go builders.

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
