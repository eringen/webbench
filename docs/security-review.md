# Security and performance review

Reviewed 2026-12-12 against GitHub main `65d9115`. This is a source review and
targeted regression exercise, not a penetration-test certification.

## Trust boundary

Webbench is a remote administration desktop for the OS account running it.
Authenticated file operations, terminal commands, Docker, SSH, and NixOS actions
have that account's host permissions. Run as a non-root user, keep its project
directory private, and restrict network exposure. `-allow-root` is an explicit
exception for the server; the Chromium application requires a non-root account
and keeps its OS sandbox enabled.

Use HTTPS for remote access. A reverse proxy must overwrite forwarded headers and
be explicitly listed in `-trusted-proxies`. Even a loopback proxy must report
`X-Forwarded-Proto: https`; otherwise its request is rejected. Plain local HTTP
works for direct clients on loopback when that peer is not a trusted proxy.

WBBrowser's cookie jar and Chromium's persistent profile belong to the host
account. They are separate from the user's client browser, but are not separate
accounts or tenants. LAN access and insecure upstream TLS remain explicit
WBBrowser settings. Chromium can access the host network and does not use
WBBrowser's destination filter.

## Findings addressed

| Area | Previous behavior | Protection now |
| --- | --- | --- |
| Startup | Fish/runtime preparation preceded the root/listener checks. | Reject unsafe startup before filesystem preparation or downloads. |
| Login admission | Full rate tables admitted untracked attempts and stopped incrementing existing counters. | Reserve both counters atomically; fail closed for new identities at capacity; existing counters continue counting. |
| Login input | Unbounded form parsing and unvalidated cookie text in the login template. | 16 KiB form limit; credentials only in the POST body; validate reusable CSRF cookies as hexadecimal tokens. |
| Sessions | Every request scanned an unbounded session map. | At most 128 active sessions and direct token lookup; retain expiry and resource revocation. |
| Proxy documents | Isolation relied on the embedding iframe. | CSP sandbox on every proxy response, including errors and redirects; no `allow-same-origin`, including when opened directly. |
| Proxy transport | Environment proxies could bypass destination checks; each request created an unmanaged connection pool. | Direct filtered dialing (including non-link-local Alibaba/EC2 metadata and opt-in shared-address space), shared bounded pools, header/dial/TLS timeouts, 16 concurrent proxy requests, and cancellation on logout. |
| Cookies | Public-suffix domains and partial path segments could match other sites/paths. | Public-suffix rejection, proper path boundaries, bounded storage, legacy-entry filtering, and atomic private cookie-file replacement. |
| Request bodies | LimitReader accepted truncated file contents, shell commands, and JSON prefixes. | Read complete bounded bodies before mutation; reject overflow, interrupted reads, and trailing JSON. |
| Files | Special files could hang reads/writes; predictable metadata temp files could follow a symlink. | Validate opened regular-file descriptors with nonblocking opens; unique metadata temp files; private new edits/uploads and preserved existing permissions. |
| Copy/archive | Copies and archives could overwrite existing destinations; an archive could include its growing output. | Exclusive destination creation; reject copying into the source, including through a symlink; require archives outside their inputs. |
| Chromium | Wildcard CDP origins, automatic root sandbox disabling, profile-lock process killing, and default-profile fallback. | Restrict CDP origin; require a dedicated profile and non-root sandbox; do not kill inferred profile owners or fall back to a normal browser profile. |
| Resource lifetime | Unbounded terminal/browser creation; Chromium startup and logout could race. | Eight terminals per login (64 total); one active persistent Chromium window; serialized startup, ownership checks, logout cancellation and bounded viewport size. |
| Streams/server | No idle timeout or stream write deadlines. | 32 KiB request headers, 10-second header timeout, two-minute request read timeout, 60-second idle timeout, and 10-second writes for terminal/Chromium streams. |
| Dependencies | Baseline govulncheck reported 32 reachable advisories in five modules. | Go 1.27.5 and patched Git, SSH, networking and crypto dependencies; no known vulnerabilities reported after upgrade. |

## Operational changes

- Close an existing Chromium window before opening another. A busy profile fails
  with an error instead of terminating a process or using a personal profile.
- Copies and archives require a new destination name. Uploads may replace an
  existing regular file, retaining its permissions; symbolic-link upload targets
  are rejected. New editor files and uploads default to mode `0600`.
- File/editor writes accept up to 4 MiB; shell input 64 KiB; proxy request bodies
  and HTML 8 MiB; proxy CSS 4 MiB; uploads 256 MiB. Overflow is rejected instead
  of silently truncating those operations. Other proxy responses are capped at 24 MiB: known oversized responses
  fail before streaming, and broken/oversized chunked transfers are aborted so
  clients cannot mistake partial content for a completed download.
- Slow uploads must finish within the server's two-minute request read timeout.
- Proxy requests do not use `HTTP_PROXY`, `HTTPS_PROXY`, or `ALL_PROXY`. Upstream
  access uses the host's direct routing and the selected LAN policy.
- Memory and drive data are shared for two seconds across requests. Manual
  rescans invalidate those samples. Host sampling commands time out after three
  seconds. Background polling does not keep abandoned login sessions alive.

## Verification

Regression tests cover rate-table saturation, proxy HTTPS handling, login body
limits and template input, startup without side effects, session capacity,
proxy response sandbox headers, cookie scope, connection reuse, logout
cancellation, rejected writes preserving files, special files, safe metadata,
copy/archive collisions, Chromium ownership and launch arguments, and sampling
coalescence/expiry. Fake Chromium executables and protocol peers test launch and
CDP behavior without controlling a personal browser.

The final revision passed the full race-enabled test suite, `go vet`, module
verification and govulncheck. `make all` built Linux and macOS binaries for both
amd64 and arm64. The macOS arm64 binary also passed HTTP smoke tests in three
modes: direct loopback HTTP, trusted-proxy HTTPS forwarding, and native HTTPS.
Each mode served the login page and its seven assets, denied unauthenticated
operational APIs, returned sandbox headers on proxy errors, and rejected invalid
origins (403), oversized login bodies (413), and oversized headers (431). Trusted
proxy requests missing HTTPS forwarding were rejected, and HTTPS login cookies
carried the Secure attribute. Temporary test servers were stopped afterward.

Repeat the checks from the repository root:

```sh
go test -race ./...
go vet ./...
go mod verify
go run golang.org/x/vuln/cmd/govulncheck@v1.11.0 ./...
make all
go test -run '^$' -bench BenchmarkSessionLookup -benchmem -count=3
go test -run '^$' -bench 'BenchmarkSystemMemorySample|BenchmarkDriveSample' -benchtime=100x -benchmem -count=3
```

On the review machine (Apple M4, macOS arm64), uncached memory sampling cost
about 3 ms and drive sampling about 2 ms. With 128 active sessions, token lookup
fell from about 1.66 microseconds to about 0.16 microseconds (roughly 10x). Both
session measurements used Go 1.27.5, with the original auth implementation loaded
through a Go source overlay for the baseline. Within the two-second reuse window,
memory reads cost about 44 ns with no allocations and drive reads about
120–270 ns with one defensive slice copy. These are sampling microbenchmarks,
not whole-page latency measurements. The local upstream regression verifies
that three sequential proxy requests reuse one TCP connection instead of three.

CI now runs race tests, vet, and a vulnerability scan before the existing build
and release steps. Vulnerability results describe the database at scan time;
rerun them before release.

## Follow-up audit findings addressed (2026-12-12)

A second audit against `ddae0ce` covered remaining app modules (`sshman`, `docker`,
`wbtask`, `nixos`, `unpacker`, `chromium_provision`, `wbcode`, `wbopus`, `prefs`,
`pkg/wbui`) and frontend scripts (`ui/wb-csrf.js`, `ui/wbcode.js`):

| Area | Previous behavior | Protection now |
| --- | --- | --- |
| talkDOM expressions | `wbui.Confirm` only replaced `:` and `SetTrigger` did not sanitize `;`, `\|`, or control chars, allowing untrusted process/container/file names to inject talkDOM chains. | `wbui.SanitizeTriggerArg` strips `:`, `;`, `\|`, `\r`, `\n`; `wbui.Confirm` and `SetTrigger` sanitize inputs. |
| SDK action bodies | `wbui.Registry.Mount` parsed POST forms without a body cap. | Enforce 4 MiB `http.MaxBytesReader` with HTTP 413 on overflow. |
| Client CSRF & DOM | `ui/wb-csrf.js` used prefix `startsWith(origin)` and missed `//evil.com`; `ui/wbcode.js` `escHTML` did not escape `"` or `'` in tab close attributes. | Exact `new URL(..., window.location.href).origin === window.location.origin` check; quote-safe `escHTML`. |
| SSH Manager | `appendAuthorizedKey` ignored trailing lines and `authorized_keys` options, followed symlinks, and omitted `-k`/`--` on `sudo`. | Reject multiline/option payloads and symlinks; canonicalize keys and write atomically (`0600`) under mutex; create keys with `O_EXCL`; pass `sudo -k -S -p "" --`. |
| Unpacker & Chromium zip | `unpackArchive` used `os.Stat`+`os.Open`, had `uint64`→`int64` size overflow, and unbounded gzip decompression; `extractZipSafe` did not check symlink targets. | Use `openRegularFile`, check `uint64` before cast, bound gzip streams to 512 MiB, reject `.` entries; `extractZipSafe` blocks escaping symlinks and enforces a 2 GiB cap. |
| Authorization & flags | `GET /api/docker?context=...` did not validate unknown contexts; `wbtask` `signal` and `/api/picker` lacked owner UID checks. | Validate Docker context on GET and POST; enforce owner UID session checks on `wbtask` signal and `/api/picker`. |
| File safety & concurrency | `wbcode` stored drafts world-readable (`0644`); `nixos` allowed `;`/`\|` filenames; `wbopus` allowed rename overwrites and deleting home; `showDots` had an unsynchronized data race. | Private `0700`/`0600` atomic `wbcode` storage and `readRegularFile` search; strict Nix filenames + `writeRegularFile`; `Lstat` no-overwrite rename + home delete guard; `atomic.Bool` for `showDots`. |

## Limits of this review

No live instance is deployed or reconfigured by these commits. Actual host OS
password authentication, real Chromium sandbox execution, client-browser CSP
enforcement, and VPN/reverse-proxy routing still need deployment-environment
checks. HTTP integration tests verify routes, headers, assets and API behavior;
they do not substitute for browser enforcement testing.

Authenticated users can intentionally run destructive commands. Multi-file
operations are not transactions, regular file edits are not crash-atomic, and
the filesystem is not an isolation boundary against another process with the
same OS privileges. These controls reduce accidental damage and exposure; they
do not change that trust model.

References: [Go vulnerability checking](https://go.dev/doc/security/vuln/),
[Go releases](https://go.dev/dl/), and
[CSP sandbox behavior](https://developer.mozilla.org/en-US/docs/Web/HTTP/Reference/Headers/Content-Security-Policy/sandbox),
[EC2 metadata endpoints](https://docs.aws.amazon.com/AWSEC2/latest/UserGuide/instancedata-data-retrieval.html),
and [Alibaba metadata endpoints](https://www.alibabacloud.com/help/en/ecs/user-guide/view-instance-metadata).
