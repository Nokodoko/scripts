# icky — per-project `icarus serve` bootstrapper

`cd` into a project, run `icky`: it gets its own `icarus serve` systemd **user** unit on a stable
loopback port (spec: `~/icarus_server.md`). Go stdlib; `go build -o icky .`; binary git-ignored.

## Usage
    icky                # resolve root, allocate port, write units, enable --now, verify
    icky --dry-run      # print every file/command; writes nothing (read-only probes only)
    icky --no-enable    # write files + ledger; skip systemctl and HTTP checks
    icky --port N       # pin a port (error if mapped to another project or listening)
    icky --dir PATH     # act on another project without cd
    icky --list         # print the ledger table
    icky --force        # overwrite differing unit files, remap a port, allow $HOME as root
    icky --bind ADDR    # render the template's --addr as ADDR:%i instead of 127.0.0.1:%i
    icky --bind ADDR --gen-bind-dropin
                        # write a template-level drop-in binding EVERY existing instance to ADDR
    icky --meta-root DIR  # repo whose Projects/ receives this project's symlink
    icky --theme NAME     # pin this instance's UI theme
    icky --no-symlink / --no-vimium / --no-theme
                        # opt out of an individual init side-effect

## Project root
Nearest ancestor with `.icarus/`, else `AGENTS.md`/`agents.md`, else `git rev-parse
--show-toplevel`, else cwd. The walk never reaches `$HOME` (it has a stray `.git` and
`.icarus`); `$HOME` as root is refused unless `--force`.

## Ledger and port scheme
`${XDG_STATE_HOME:-~/.local/state}/icky/ports.json` maps project root → port (and theme; flock on
`ports.json.lock`, atomic temp+rename). Same project → same port; new project → max(known)+1,
base 7654, skipping ports that already listen. A missing ledger is bootstrapped from existing
`icarus-serve@<PORT>.service.d/*.conf` drop-ins whose WorkingDirectory exists (stale: warn+skip).

## Files written
`${XDG_CONFIG_HOME:-~/.config}/systemd/user/icarus-serve@.service` (template) and
`icarus-serve@<PORT>.service.d/override.conf` (`WorkingDirectory=<root>`, plus
`Environment=ICARUS_UI_THEME=<name>` unless `--no-theme`; legacy `overide.conf` is renamed first).
Existing-but-different: template → warn and keep, drop-in → error; `--force` overwrites.
Also `<meta-root>/Projects/<name>` (a symlink; see Init side-effects).

## Init side-effects
After the port is assigned and the instance activated, `icky` runs three side-effects. Each is
narrated on stdout and each has an opt-out. None of them can fail an init whose unit and ledger
work already succeeded: a side-effect that cannot complete — an unwritable meta root, a browser
that is not running, an instance that will not answer — prints a notice and the run still exits 0.
The one exception is a *usage* error: an unusable `--meta-root` (missing, or not a directory) is
validated up front and aborts before anything at all is written. `--dry-run` narrates all three and
writes nothing (read-only probes only).

### 1. `Projects/` symlink (`--meta-root`, `--no-symlink`)
`<meta-root>/Projects/<basename(root)>` is created as a symlink to the real project root, giving
the icarus repo a human-facing index of every registered project (the icarus meta tier reads the
ledger, not these links — `Projects/` is a mirror, gitignored, per-host).

- The meta root is `--meta-root` if given, else the ledger row whose base name is `icarus`, else
  the row on port 7654. If neither resolves, `icky` prints a notice and skips. An explicit
  `--meta-root` that does not exist (or is not a directory) is a usage error, checked before any
  file is written.
- **Only a symlink already pointing at THIS root is ever replaced** (and only with `--force`).
  A real file or directory in the way is refused with a notice — remove it yourself.
- Base-name collision with a link owned by another project → the link is named `<base>-<port>`.
- Idempotent: a link already pointing here is left alone.

### 2. Vimium-C exclusion rules (`--no-vimium`)
A new instance needs Vimium-C disabled on both loopback spellings of its port, or every icarus
keybind fights the extension. `icky` installs two rules with empty `passKeys` (fully disabled):
`:http://localhost:<PORT>/` and `:http://127.0.0.1:<PORT>/` (the leading `:` is Vimium-C's literal
URL-prefix match, not a regex). **Only on a NEW allocation** — re-running `icky` in an
already-registered project touches nothing and says so in one line.

Both rules and the options page (`chrome-extension://hfjbmagddngcpeloejdejnfgbamkjaeg/pages/options.html`)
are always printed, so the rules can be pasted by hand whatever happens. Two mechanisms are then
tried in order:

- **(a) CDP** — `GET 127.0.0.1:9222/json/list` picks Vimium-C's `service_worker` target; a
  stdlib-only RFC 6455 client carries one `Runtime.evaluate` that appends the missing patterns to
  `chrome.storage.local`'s `exclusionRules`. Idempotent: existing patterns are never duplicated and
  rules you added are never touched. The MV3 worker registers no `storage.onChanged` listener, so
  when something was added `icky` fires `chrome.runtime.reload()` and lets the socket drop — that
  is the success path.
- **(b) print + notify** — the fallback when Vivaldi is closed or exposes no Vimium-C worker: a
  dunst notification (icarus icon) points at the options page. A missing `notify-send` is skipped
  silently.

New mechanisms plug in at the `vimiumApplier` seam; `applyVimium` tries each in order and falls
through on error.

### 3. Distinct UI theme (`--theme`, `--no-theme`)
Every instance gets its own palette, so a browser tab identifies the project. Roster order:
`tokyonight, gruvbox, dracula, catppuccin-mocha, nord, rose-pine, kanagawa, solarized-dark`.

- A theme counts as taken if it is in the **union** of (a) the `theme` recorded in any other ledger
  row and (b) what any listening instance reports right now (`GET /config` → `ui.theme`, probed
  concurrently, 1s ceiling). Variants fold onto their roster entry (`tokyonight-storm` →
  `tokyonight`); names outside the roster are ignored.
  The union is load-bearing. A recorded row is an *assignment*; a live answer is what is *on
  screen*, and the two disagree for every instance still running a binary that does not read
  `ICARUS_UI_THEME`. Counting only the live answers made all such instances report the same
  default, so registering three projects back-to-back handed all three the same "first unused"
  theme and silently discarded what the previous runs had just recorded.
- The first roster theme nobody has claimed wins; once all eight are taken the pick round-robins by
  ledger order. A project whose ledger row already has a theme keeps it — re-runs are idempotent —
  unless `--theme` is passed; its own row is excluded from (a) for exactly that reason.
- The choice is recorded in the ledger (`"theme"`, additive — older ledgers without it still load)
  and written into the per-instance drop-in as `Environment=ICARUS_UI_THEME=<name>`, which icarus
  honours over `[ui].theme`. The **template** unit is untouched.
- A drop-in of `icky`'s own shape is refreshed in place when the theme changes; one you extended by
  hand is left alone. `--no-theme` keeps whatever the drop-in already sets.

## Bind address (`--bind`, `--gen-bind-dropin`)
By default icky renders `ExecStart=/usr/local/bin/icarus serve --addr 127.0.0.1:%i` — every
instance is loopback-only. This is the **default-loopback guarantee**: run icky with no `--bind`
and the rendered template is byte-for-byte what it always was (locked by a golden test,
`TestRenderTemplateUnit`, in `systemd_test.go`).

- `icky --bind ADDR` validates `ADDR` as an IP literal (`net.ParseIP`) and renders the template's
  `--addr` as `ADDR:%i`. This only affects the template file icky (re-)writes — a brand-new
  install, or an existing template overwritten with `--force`. It does **not** touch instances
  whose template is already on disk and unchanged.
- `icky --bind ADDR --gen-bind-dropin` is the generator for **existing** instances: it writes a
  TEMPLATE-level drop-in at `icarus-serve@.service.d/wg-bind.conf` (note: no port digits in the
  dir name — this applies to every `%i`, unlike an instance-level
  `icarus-serve@<PORT>.service.d/`) containing:
  ```
  [Service]
  ExecStart=
  ExecStart=/usr/local/bin/icarus serve --addr ADDR:%i
  ```
  The blank `ExecStart=` resets the directive before re-issuing it, per systemd drop-in
  semantics. Existing-but-different content is an error unless `--force`.
  - If any instance already has its own `icarus-serve@<PORT>.service.d/*.conf` that also resets
    `ExecStart=` (instance-level drop-ins win over template-level ones for that one instance),
    icky **warns** and prints the file to remove — it never deletes it for you.
  - icky runs `systemctl --user daemon-reload` itself (that only refreshes systemd's view of unit
    files on disk; no running unit is touched) and then **prints** the restart command for every
    port in the ledger. icky never starts, stops, restarts, or reloads an `icarus-serve` unit —
    run the printed commands yourself, e.g.:
    ```
    systemctl --user restart icarus-serve@7654.service
    systemctl --user restart icarus-serve@7655.service
    ```
  - `%h` is never emitted by icky's own generated content (the drop-in's `ExecStart=` line uses
    the literal `/usr/local/bin/icarus`, not a home-relative path) — `%h` is unsupported in this
    drop-in context on this host.

## Deviations from the spec (deliberate)
- `Restart=always` + `RestartSec=3` instead of `on-failure`: the Ctrl-K Shift-R restart tail
  relies on restart after a clean exit.
- `EnvironmentFile=-%h/.config/icarus/serve.env`: optional user-readable provider keys; the
  user manager cannot read root-only `/etc/icarus/serve.env`.

## Notes
- Port listening but user unit inactive (e.g. the SYSTEM unit `icarus-serve.service` on 7654):
  icky prints a notice and skips activation; hand over with `sudo systemctl disable --now icarus-serve && icky`.
- Without linger, user units stop at logout: `loginctl enable-linger $USER` (advised, not run).
