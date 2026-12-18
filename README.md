# claimward-vpn-app-osx


The Claimward VPN client for macOS: a **native app written in Go** — one window and
a menu-bar status item — drawn by [go-widgets](https://github.com/go-widgets), with
the system's own text fields and pop-up buttons embedded in it. There is no webview,
no local web server and no JavaScript.

The CI release workflow attaches both DMGs to each tagged version's
[release](https://github.com/claimward/claimward-vpn-app-osx/releases), from
v0.13.2 on; for v0.13.0 and v0.13.1 the graphical installer was built locally
and uploaded by hand. Next to `Claimward-Installer.dmg` it attaches
`Claimward-Installer.dmg.sha256` and `Claimward-Installer.dmg.head` (the commit
it was built from, whether the worktree was clean, and the DMG's SHA-256; see
[Release & CI](#release--ci)). Neither DMG is signed with a Developer ID or
notarized (internal use), so macOS asks you to allow the first launch (see
[Graphical installer](#graphical-installer-dmg-internal-use)):

- **`Claimward-Installer.dmg`**
  ([v0.13.2](https://github.com/claimward/claimward-vpn-app-osx/releases/download/v0.13.2/Claimward-Installer.dmg),
  SHA-256 `b463f2d1de0ae5725cf0a0192b6951da9f13118e68b49c3c11a374ce5bd55bcf`):
  the graphical installer. It places `Claimward.app` and installs the privileged
  helper after you approve it as an administrator. Uninstall with the same
  installer (**Uninstall from this destination**), or the helper alone with
  `sudo ./scripts/uninstall-helper.sh` (what stays behind is listed below).
- **`Claimward.dmg`**: the app alone, from v0.1.0; it still needs the helper
  installed by hand, see below.

## How it's put together

```
┌──────────────────────────── claimward-app (one process) ─────────────────────────┐
│  window           ── go-widgets, with NSTextField / NSPopUpButton embedded       │
│  status item      ── go-widgets/tray: status, Open, Connect, Disconnect, Quit    │
│  notifications    ── tray.Notify when the tunnel drops or the session expires    │
│  ViewModel        ── internal/ui over appvm (claimward-vpn-client), bound with   │
│                      mvvm; the same model drives the Linux and Windows apps      │
└───────────────────────────────────────────────┬──────────────────────────────────┘
                                                │ Unix socket (JSON)
                                                ▼
                                 ┌──────────────────────────────┐
                                 │ claimward-helper (root daemon)│
                                 │ enrolls, wireguard-go utun    │
                                 └──────────────────────────────┘
```

- **The app** is one unprivileged process that owns all state and talks to the
  helper. The text input (the server URL) is the system's
  `NSTextField`, with its input method and spell checking; the identity-provider
  and tenant choices are `NSPopUpButton`s. The painted widgets under them are the
  fallback a host that cannot embed controls shows. Only changed rectangles are
  re-presented, taken from the view model's changes.
- **Notifications** (tunnel dropped, session expired) are posted once per
  transition and need the app to run from the `Claimward.app` bundle; from a bare
  binary they are logged instead.
- **Privileged helper** is the only component that runs as root. The app sends
  it a *connect* request over a Unix socket (server URL, bearer, device key,
  tenant); the helper enrolls with that server — only if it is named in `helper.json` or approved —
  creates the `utun` device and brings the WireGuard tunnel up/down via
  `wireguard-go` (`claimward-vpn-client/pkg/helper`, `pkg/wgtun`), and watches
  the route pushes.

Why a separate helper? Tunnel setup needs root, which the unprivileged app must
not have.

## Layout

| Path | What |
|------|------|
| `cmd/claimward-app` | the app: window, status item, notifications |
| `cmd/claimward-helper` | privileged root daemon (LaunchDaemon) |
| `internal/ui` | the view model (over `appvm`), the bound widgets, the host |
| `internal/brand` | the brand assets (status-item icon) |
| `deploy/`, `scripts/` | LaunchDaemon plist, Info.plist + install/uninstall |

The app's logic (sign-in, tenant choice, connect) and the helper's
(`pkg/appcore`, `pkg/helper`, `pkg/hproto`, `pkg/helperclient`) are in
[claimward-vpn-client](https://github.com/claimward/claimward-vpn-client), shared
with the Linux and Windows apps. This repository is the macOS shell around
them.

## The window and the status item

Closing the window hides it: the app keeps running in the menu-bar status item
and quits only through its **Quit** item. **Open Claimward** brings the window
back (one main window, never a second).

The window opens at 800 x 480 points, the size of WireGuard's macOS manager,
and is laid out as:

- **Servers sidebar** (left): one row per server, with its logo (a neutral mark
  when the server has none), its name and its state (Connected, Signed in,
  Signed out). **+**, **−** and the gear are under the list. Several servers may
  be connected at once.
- **Detail panel** (right), in the manner of WireGuard's tunnel panel: a
  key/value table with section titles that hides every empty field except
  **Status**. **Server** (name and logo, URL, provider and signed-in identity,
  tenant, exclusive, helper approval), then the **Status** row with its icon and
  the **Connect** / **Disconnect** buttons, then **Interface** (address, DNS,
  MTU, lease expiry in relative time) and **Peer** (endpoint, allowed IPs, latest
  handshake as "12 s ago", transfer as KiB / MiB), each hidden while empty. The
  values refresh every second. **Edit** is at the bottom right. When the server
  lists several identity providers, sign-in shows one button per provider.
- **Icons and long text**: every button carries a Tabler icon
  (go-widgets/tabler-icons, MIT), and a server's logo is drawn by the toolkit's
  SVG logo widget. Unlike WireGuard's rows, which truncate, any text wider than
  its box **wraps**: URLs, identities, routes, refusal reasons and the connection
  log. Rows grow to hold their lines, and the detail panel scrolls when it is
  taller than the window, so nothing is clipped or runs past the edge.
- **Add a server**: **+** opens a window with a URL field only. **Next** asks the
  server for its public discovery document and previews its name, logo,
  providers and whether it is *exclusive*; the person confirms before the server
  is added. A server that does not answer as a Claimward server is told in plain
  words. The gear (or **Edit**) opens the same window on the selected server and
  can change its identity provider. The window opens as tall as the card it
  shows and follows the card (no empty band under the buttons, bounded by a
  minimum and a maximum, the same size in points at 1x and 2x). A banner with
  the Claimward mark titles it: "Add a server", or "Edit server" when editing.
  (Apple HIG, Windows: "Choose an initial window size that minimizes empty
  areas within it"; Panels: a brief title and simple controls.)
- **Approval**: Connect on a server the helper has not approved asks macOS for
  the administrator's authorization, naming the server's host, then approves it
  and connects. A refusal is shown as such. **−** offers to revoke the approval
  with the removal.
- **Exclusive servers** (one that must be the only connection, or a connection
  that blocks the others): Connect is disabled and says why, for instance
  "Alpha is connected and exclusive".

## Quick start (Task)

With [go-task](https://taskfile.dev) (`pkgx install task`):

```sh
task config:init     # write a starter ~/Library/Application Support/Claimward/config.json
task install-helper SERVER=https://vpn.example.org  # build + install the root helper (asks for sudo)
task start:bundle    # build Claimward.app and launch it (recommended)
```

`task --list` shows everything (`build`, `bundle`, `run`, `dmg`, …).

> **Run the bundle, not the bare binary.** Use **`task start:bundle`**.
> Notifications (UNUserNotificationCenter) refuse a process that is not in an
> app bundle, so the tunnel dropping would only reach the log. `task run` (bare
> binary) is for quick dev only.

## Build (manual)

```sh
# Build the app (cgo: Cocoa) and the helper (pure Go); no Node toolchain
CGO_ENABLED=1 go build -o bin/claimward-app    ./cmd/claimward-app
CGO_ENABLED=0 go build -o bin/claimward-helper  ./cmd/claimward-helper
```

## Configure

There is nothing to write by hand: **+** adds a server by its URL. The server
publishes everything else (its name, logo and identity providers: GitHub, OIDC,
[go-authn](https://github.com/go-authn/bridge), ...) in its discovery document,
and the app keeps the list in `~/Library/Application Support/Claimward/config.json`
(version 2, claimward-vpn-client v0.11.0). **A v0.9 file** (`server_url`,
`provider`, `github_client_id`, ...) **is migrated once, on first start**, and
its session is adopted by the matching server. `CLAIMWARD_HELPER_SOCKET` still
names the helper's socket.

Sign-in is the provider's device flow. At every connection the app registers
the device's **public** key there (the private key stays in the session store),
and enrolls with the token that registration returns.

## Install the helper, then run

```sh
sudo ./scripts/install-helper.sh https://vpn.example.org   # root LaunchDaemon + Unix socket; several servers may follow
./bin/claimward-app                # tray app; click Connect
```

## Graphical installer (DMG, internal use)

`task dmg:installer` builds `dist/Claimward-Installer.dmg`, holding
`Claimward.app` and `Claimward Installer.app`. Set `SERVERS=helper.json` to bake
the server list into the installer (it is validated before use; an existing
helper configuration is preserved on upgrade). The task builds the installer
**pinned**: it hashes the signed helper of `dist/Claimward.app` and links the
SHA-256 into the installer (`go build -ldflags -X`, see `cmd/pinldflags`), with
that of the `helper.json` it writes. A plain `task build:installer` has no
digest and installs nothing. The `helper.json` pin is active only when the
build sets `SERVERS=`; the app bundle itself is not pinned, only the helper.

The build is **ad-hoc signed only** (no Developer ID, no notarisation), so
Gatekeeper blocks the first launch. **Before opening it, verify the download**:

```sh
shasum -a 256 ~/Downloads/Claimward-Installer.dmg
```

The digest must equal the one shown for the asset on the GitHub release page
(GitHub displays an asset's SHA-256) and, for v0.13.2,
`b463f2d1de0ae5725cf0a0192b6951da9f13118e68b49c3c11a374ce5bd55bcf`. Only when it
matches, follow Apple's guide ("Open a Mac app from an unknown developer",
support.apple.com): try to open `Claimward Installer` once, then System Settings
\> Privacy & Security > Security > **Open Anyway** (available for about an hour
after the attempt), then your login password. Apple describes this as a last
resort; never use it for a file whose digest did not match. Do not disable
Gatekeeper. The pin below does not authenticate the download: it protects the
helper against a swap inside the bundle, not the DMG itself.

The window follows the system Installer: a picture and the list of steps on
the left (the current one marked), the step on the right, **Go Back** and
**Continue** at the bottom right. The steps are Introduction, Destination,
Install and Summary.

**Destination** chooses where `Claimward.app` goes: `/Applications` (default,
all users), `~/Applications`, or any other folder whose full path you type. The
volume and its free space are shown. For `/Applications`, the privileged step
copies the app and the helper. For any other folder the app is copied first, as
you, and only then does **Install** ask for administrator approval for the
helper: if you cancel the dialog, or the helper is refused, the app stays in
that folder and the helper is not installed. **Install** asks for administrator
rights (system dialog, Touch ID or password), writes the `com.claimward.helper`
LaunchDaemon and starts it. Success is reported only once the helper answers on
`/var/db/claimward-helper/helper.sock`. Re-running upgrades in place; **Uninstall
from this destination** removes the helper, the daemon and the app.

Whatever the destination, the root helper is always copied to
`/Library/PrivilegedHelperTools/claimward-helper` (root:wheel 0755) and the
LaunchDaemon points there: it never runs from a folder a user can write.

Check by hand:

```sh
launchctl print system/com.claimward.helper
ls -ld /var/db/claimward-helper                         # root wheel, drwxr-xr-x
ls -l /var/db/claimward-helper/helper.sock              # root admin, srw-rw----
ls -l /Library/PrivilegedHelperTools/claimward-helper   # root wheel
ls -ld /Applications/Claimward.app                       # root wheel, if chosen
```

Security model: the installer re-executes itself as root in a hidden mode that
takes a single fixed argument (`--privileged-install`,
`--privileged-install-helper`, `--privileged-uninstall` or
`--privileged-uninstall-helper`); **no path ever
crosses the privilege boundary**. For `/Applications`, root copies the app
(root:wheel, so a user cannot swap it). For any other folder the unprivileged
process validates the destination (absolute, clean, no NUL, not `/`, no
symbolic link in the path, an existing folder) and copies the app as the user;
root then installs only the helper, config and plist, taking the helper from the
`Claimward.app` beside the installer, so root never writes into, or follows a
link inside, a folder the user controls. The source is refused if it holds
symlinks, non-regular files, or exceeds file and size caps.

**Trust anchor: a pinned digest.** What root installs is decided by the SHA-256
linked into the installer, not by where the files are or who can write there.
The pin covers the helper executable and `Resources/helper.json`. As root, the
installer copies both into a private folder only root can enter
(`/Library/Application Support/Claimward/.staging`, root:wheel 0700), reading
every file through an open descriptor (no link followed, regular files only,
sizes and counts bounded while copying), then hashes **that copy**, compares it
with the pin in constant time and installs from that copy only. A mismatch (the
helper, or `helper.json`, or a `helper.json` that is missing or that the build
did not ship) is refused with a clear error and the helper is not installed (for a
folder other than `/Applications` the app was already copied there). A swap
of the source after it was copied has no effect: the bytes that were hashed are
the bytes that are installed. The private copy of the app is then renamed into
`/Applications`; if that rename must cross volumes, the new app is copied
beside the old one first and the old one is removed only after that copy
succeeded. If the upgrade fails after the old helper was stopped, the old helper
is started again. The app itself is not pinned and never runs as root: only the
helper does.

`task e2e:installer` runs the built DMG end to end in a throwaway Tart macOS VM
(pinned image digest, `tart exec`, never on the host): privileged install,
idempotence, the GUI back-end path, both uninstalls, a pin mismatch and App
Translocation. It is behind the `e2e` build tag and writes its log outside the
repository (`../claimward-vpn-app-osx-e2e-logs`, or `E2E_LOGDIR`). It does not
test the authorization dialog itself (the right is set to allow in the guest).
The guest also has SIP disabled, so the Translocation check does not prove that
a stock Mac needs no Gatekeeper allow step. An absence check counts only a clean
"not there" answer (`test` exit 1, launchctl "Could not find service"); a failed
`tart exec`, a timeout or any other status is reported UNREAD and fails (what
`tart exec` returns when the guest agent itself fails has not been measured: a
failure that exits 1 would read as "absent", any other code is UNREAD, which is
why the install steps assert presence first). The log records the git HEAD,
whether the worktree (untracked files included) was clean, whether `E2E_DMG`
overrode the default DMG, and whether the default DMG matches the stamp that
`task dmg:installer` wrote (`dist/Claimward-Installer.dmg.head`: the HEAD, whether
git reported a clean worktree when the stamp was written, and the SHA-256 of the
DMG). A missing, old, foreign, dirty or digest-mismatched stamp stops the run, as
does a worktree that cannot be read at build. `E2E_DMG` is held to the same check: its stamp
`<DMG>.head` is required, and the DMG is copied once into a private directory
under the log directory, which is the only copy hashed, mounted and sent to the
guest. "Clean" is sampled once, at the end of the
build. Untracked files are listed with no exclusion source (a `.gitignore`,
`.git/info/exclude` and `core.excludesFile` hide nothing), and any outside `bin/`,
`dist/` and `.task/` counts as dirty; the directory must be the top of its git
worktree (`core.worktree` is not followed and a subdirectory is refused).
Cleanliness is read by a pure-Go reader (`internal/worktree`) that never starts
`git` or any other process, so no repository configuration (`core.fsmonitor`, a
clean filter, a promisor remote's `uploadpack`, hooks) can make anything run or
answer for us; a test fails if `os/exec` or a process-starting call reappears in
the package. It reads `HEAD` (a loose ref, `packed-refs`, a detached id, or a
`gitdir:` file for a submodule or linked worktree), the commit and its tree
recursively, loose and packed objects (deltas included) and the version 2-4
index, and every object it reads is hashed and compared with the id it was asked
for, so a forged object database is an error. Replace refs, the commit-graph, the
untracked cache, fsmonitor and the index's cached stat data are never consulted,
and a missing object is an error, never a lazy fetch. These are errors too (an
unread tree is never a clean one): an `objects/info/alternates`, a SHA-256
repository, the reftable ref backend, a split index, a tree mode git does not
write, a tree entry named `.git` in any spelling, and an object or index over its
bound. The stage-0 index must list exactly HEAD's paths, modes and blob ids (a
staged, intent-to-add, unmerged or removed entry is dirty), and the raw content of
every tracked file is hashed as a git blob with no clean filter and no
`core.autocrlf` (a filtered or CRLF-converted file reads dirty) and compared with
HEAD's blob id (symlinks by their target text, the executable bit by the HEAD
mode, `core.fileMode` is not read; submodules by their checked-out commit, and
each submodule must itself be a clean worktree). The index is not written. A
tracked file marked `--skip-worktree` or `--assume-unchanged` counts as dirty, so
a sparse checkout stamps dirty. The worktree is also walked with `lstat` (no
symlink is followed): a FIFO, device or socket, and a `.git` entry anywhere below
the top, count as untracked. `dmgstamp` and `pinldflags` refuse a symlink as
`--out` / `--config-out`.

**Residual risk.** Without a code signature there is nothing to check the
installer itself against: an installer executable (or DMG) swapped **before** it
is launched carries its own pin and is not detectable. This is accepted for
internal use; distribute the DMG over a channel you trust. A Developer ID
signature would close it.

**App Translocation.** macOS may run a quarantined installer from a randomized
read-only copy of itself (`/AppTranslocation/`), where `Claimward.app` is not
beside it. This works: the installer asks the system which path that volume was
mounted from (`statfs`, `f_mntfromname`) and looks for `Claimward.app` beside
the original bundle. That lookup has **not been verified on a real translocated
launch** (only on a VM-less test with a stand-in); if it does not answer, the
installer says so and asks you to open the installer from the mounted DMG
(the installer's own message still says "right-click > Open"; on current macOS
use **Open Anyway** as described above). Copying `Claimward.app` to the chosen folder also works from a
translocated source.

**Uninstall leaves two things behind**: the approved-servers file
`/Library/Application Support/Claimward/helper.json` and the log
`/var/log/claimward-helper.log`. Remove them with `sudo rm` if you want them
gone (the next install keeps an existing `helper.json`).

**Uninstall** removes the helper, the daemon, the socket and its directory
`/var/db/claimward-helper` (with a plain `rmdir`: a directory that is not empty,
or is a symbolic link, is left in place, never removed recursively). For the
`/Applications` destination it also removes `/Applications/Claimward.app`; for
an app installed in a folder of your own it removes only that folder's
`Claimward.app` and never touches `/Applications`, which may hold another
installation. `~/Applications` is offered only if it already exists.

## Tenants

A person may belong to several tenants (claimward-vpn-server matches them on
email domain, groups and institution). The detail panel's Tenant pop-up lists
the tenants once the server has offered them; **Refresh** asks again. The
choice holds for the session; a new sign-in forgets it. A Connect from the
menu bar that the server refuses for want of a choice opens the window.

## Security

- **The helper enrolls only with the servers it trusts**: the ones named at
  install (`/Library/Application Support/Claimward/helper.json`, root's, writable
  by root alone) and the ones **approved** since. It runs as root, and anything
  that can reach its socket could otherwise point it at a server of its own,
  answering with routes for every packet of the machine. Approving asks macOS for
  an administrator's authorization (Authorization Services right
  `com.claimward.helper.approve-server`; the app's `macauth.Obtain` token buys one
  approval and the helper verifies and destroys it), and the approvals are kept in
  `/var/db/claimward/approved-servers.json` with a digest of the server's
  identity: a server that changes its identity must be approved again. It takes
  no tunnel configuration from a request.
- **Its socket, `/var/db/claimward-helper/helper.sock`, is `0660`, `root:admin`**
  (claimward-vpn-client v0.17.0: `pkg/helper` `Listen` chowns it to root and the
  `admin` group, then `chmod 0660`). Before v0.1.0 it was `0666`, so any local
  process could drive it. It sits in a directory the helper creates itself,
  `root:wheel 0755`: it refuses one that is a symbolic link, not owned by root or
  writable by group or others. The socket used to be in `/var/run`, which on a
  stock Mac is `root:daemon 0775`, where a member of group `daemon` could swap
  the directory and steal the app's bearer token.
- There is no local HTTP server and no handoff token any more (before v0.7.0 the
  UI was a webview talking to a loopback API guarded by a per-launch token): the
  window and the logic share one process. The settings form cannot change the
  helper socket (claimward-vpn-client v0.4.0).
- A route watch carries the bearer token, and runs over TLS (claimward-vpn-client).
- The tunnel's MTU is clamped to the path MTU to the server minus 60 (IPv4) or
  80 (IPv6) (claimward-vpn-client v0.6.0, `pkg/pathmtu`), so large packets are
  not lost on links with a smaller MTU.
- Session tokens and the device key live in the login Keychain, sealed through
  `pkg/tokenstore` (claimward-vpn-client v0.5.0); a `0600` file from an older
  version is moved into it on first start. There is no plaintext fallback: if
  the Keychain is locked or unavailable, sign-in fails and says so. Not done yet: installing the helper with SMJobBless
  (it is installed by `scripts/install-helper.sh`), and applying the server's DNS
  push (`pkg/wgtun` carries it but does not set it on macOS).

## Release & CI

`.github/workflows/ci.yml` runs gofmt, vet, build, the tests (`internal/ui` held
at 100% coverage) and the race detector on Apple silicon and Intel; the
go-widgets MVVM gate (`mvvmlint`) and the hand-drawn-UI gate (`bricolint`, with
its negative control); and a launch lane that builds `Claimward.app`, starts it
and reads the accessibility tree for the status item and the window (the native
fields on the Settings page are asserted by the `internal/ui` tests). The Node/Vite toolchain is gone from CI and from the
release build.

`.github/workflows/release.yml` runs on `v*` tags:

- **`dmg`** (GitHub-hosted `macos-26`): builds both DMGs (`task dmg` and
  `task dmg:installer`) and, when signing secrets are set, signs them with a
  Developer ID identity and notarizes + staples them; then `cmd/stampcheck`
  refuses the release unless `Claimward-Installer.dmg.head` names the tagged
  commit, a clean worktree and the DMG's own SHA-256. It uploads
  `Claimward.dmg`, `Claimward-Installer.dmg`, `Claimward-Installer.dmg.sha256`
  and `Claimward-Installer.dmg.head` to the release. Without secrets it falls
  back to an ad-hoc signature (fine for local/VM use, but Gatekeeper blocks a
  *downloaded* unsigned DMG). The build is not reproducible across machines: a
  DMG built locally pins a different helper digest than the release's, so
  verify a downloaded DMG against the release's SHA-256, never against a local
  build.
- **`deploy-test`** (self-hosted Apple Silicon): runs the Tart VM deploy test
  against the built DMG. GitHub-hosted macOS runners can't nest virtualization,
  so this needs a self-hosted runner with Tart and the repo variable
  `RUN_TART_DEPLOY_TEST=true`.

Signing/notarization secrets (optional):

| Secret | Meaning |
|--------|---------|
| `MACOS_CERT_P12` | base64 of the Developer ID Application cert (`.p12`) |
| `MACOS_CERT_PASSWORD` | password for that `.p12` |
| `MACOS_SIGN_IDENTITY` | e.g. `Developer ID Application: Acme (TEAMID)` |
| `AC_APPLE_ID` / `AC_TEAM_ID` / `AC_PASSWORD` | Apple ID + team + app-specific password for `notarytool` |

## License

BSD 3-Clause — see [LICENSE](LICENSE).
