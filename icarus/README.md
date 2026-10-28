# icky — per-project `icarus serve` bootstrapper

`cd` into a project, run `icky`: it gets its own `icarus serve` systemd **user** unit on a stable
loopback port (spec: `~/icarus_server.md`). Go stdlib; `go build -o icky .`; binary git-ignored.

## Usage
    icky                # resolve root, allocate port, write units, enable --now, verify
                        # a parked project is un-parked: parked_at is cleared and the unit starts again
    icky --dry-run      # print every file/command; writes nothing (read-only probes only)
    icky --no-enable    # write files + ledger; skip systemctl and HTTP checks
    icky --port N       # pin a port (error if mapped to another project or listening)
    icky --dir PATH     # act on another project without cd
    icky --list         # print the ledger table
    icky --force        # overwrite differing unit files, remap a port, allow $HOME as root
    icky --bind ADDR    # render the template's --addr as ADDR:%i instead of the derived default
    icky --bind ADDR --gen-bind-dropin
                        # write a template-level drop-in binding EVERY existing instance to ADDR
    icky --meta-root DIR  # repo whose Projects/ receives this project's symlink
    icky --theme NAME     # pin this instance's UI theme
    icky --no-symlink / --no-vimium / --no-theme / --no-skills-note
                        # opt out of an individual init side-effect
    icky --skills-note  # ONLY seed the builtin-skills note into the resolved root, then exit
    icky --remote-host HOST
                        # provision this project's icarus-serve on HOST instead of locally:
                        # rsync the project tree across (first time only), then run icky there over ssh
    icky                # with $ICKY_REMOTE_HOST set (e.g. monty), remote mode with NO flags at all
    icky --local        # force local mode even if $ICKY_REMOTE_HOST is set
    icky --remote-host HOST --sync
                        # the remote project tree already exists: push local files again (rsync --update,
                        # never --delete)
    icky --remote-host HOST --sync --delete
                        # mirror the remote project tree onto local exactly (rsync --delete)

## Project root
Nearest ancestor with `.icarus/`, else `AGENTS.md`/`agents.md`, else `git rev-parse
--show-toplevel`, else cwd. The walk never reaches `$HOME` (it has a stray `.git` and
`.icarus`); `$HOME` as root is refused unless `--force`.

## Ledger and port scheme
`${XDG_STATE_HOME:-~/.local/state}/icky/ports.json` maps project root → port (and theme; flock on
`ports.json.lock`, atomic temp+rename). Same project → same port; new project → max(known)+1,
base 7654, skipping ports that already listen (probed at the address the live template actually
binds — see "Bind address" below — never a hardcoded loopback). A missing ledger is bootstrapped
from existing `icarus-serve@<PORT>.service.d/*.conf` drop-ins whose WorkingDirectory exists (stale:
warn+skip).

**The two-ledger trap.** `ports.json`'s path follows `$XDG_STATE_HOME`/`$HOME` at invocation time,
not the systemd unit's own `HOME=` (a per-instance or template-level drop-in can give the *serve
process* a different `HOME` than whatever interactive shell ran `icky`). Running `icky`/`icky
--list` under two different effective `$HOME`s produces two separate ledger files, each seeing
only the rows it wrote — the symptom is `--list` showing far fewer rows than there are live
`icarus-serve@<PORT>` units, with no indication why. `icky --list` now always folds every live
drop-in whose project is missing from the loaded ledger into the table it prints (not only when
the ledger file is entirely absent), so every row backed by a real unit shows up regardless of
which ledger file happened to load — with a notice naming how many it found and that they are not
persisted. Running any non-`--list` `icky` invocation under the SAME `$XDG_STATE_HOME` the serves
use is still what persists them; `--list` only fixes what you can *see*. Point `--list` and any
real run at the serve's own state directory with `XDG_STATE_HOME=<serve's state dir> icky --list`.

**Local derivation (2026-10-28).** When `$XDG_STATE_HOME` is unset, `icky` no longer falls straight
to `~/.local/state`: it first asks the host's own `icarus-gateway.service` for the `XDG_STATE_HOME`
it runs under (`systemctl --user show icarus-gateway.service -p Environment --value`) and uses
that — the same derivation remote dispatch already did over ssh, now applied to a plain local run.
This is what makes a bare `icky` in a project directory on monty (shell `HOME=/home/n0ko`, serves
under `HOME=/data/icarus/home`) land in the ledger the gateway's `Ctrl-K Shift-I` picker reads.
The run narrates it (`icky: derived XDG_STATE_HOME=… from icarus-gateway.service's own
environment`). An explicit `$XDG_STATE_HOME` still wins; a host with no `icarus-gateway.service`
keeps the login default. Only the ledger moves — the unit directory still follows the login
`$XDG_CONFIG_HOME`, because that is where `systemctl --user` loads units from.

A row may also carry `parked_at` (RFC 3339), written by `icarus project stop` to mark the project
as stood down: the unit is disabled, but the row, the `Projects/` symlink, the instance drop-in,
and the theme all stay. Re-running `icky` in the project (or `icarus project start`) clears the
stamp and brings the instance back on its original port.

## Files written
`${XDG_CONFIG_HOME:-~/.config}/systemd/user/icarus-serve@.service` (template) and
`icarus-serve@<PORT>.service.d/override.conf` (`WorkingDirectory=<root>`, plus
`Environment=ICARUS_UI_THEME=<name>` unless `--no-theme`; legacy `overide.conf` is renamed first).
Existing-but-different: template → warn and keep, drop-in → error; `--force` overwrites.
Also `<meta-root>/Projects/<name>` (a symlink; see Init side-effects).

## Init side-effects
After the port is assigned and the instance activated, `icky` runs four side-effects. Each is
narrated on stdout and each has an opt-out. None of them can fail an init whose unit and ledger
work already succeeded: a side-effect that cannot complete — an unwritable meta root, a browser
that is not running, an instance that will not answer — prints a notice and the run still exits 0.
The one exception is a *usage* error: an unusable `--meta-root` (missing, or not a directory) is
validated up front and aborts before anything at all is written. `--dry-run` narrates all four and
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

### 4. Builtin skills note (`--no-skills-note`, `--skills-note`)
The icarus binary ships skills (currently `/em` and `/browse`), so every project serve already
*offers* them — but what a project knows comes from its `rules.md`, so `icky` seeds a short note
naming them into `<root>/.icarus/memory/rules.md`.

- A missing `rules.md` is created as `## RULES` + the note. An existing one gets the note appended
  **at the tail**: memory files are append-only and `icky` never rewrites bytes it did not write.
  Because icarus budgets context from the head of the file, a very long `rules.md` may push the
  note past the fold.
- **Idempotent on the marker** `<!-- icky:builtin-skills v1 -->` on a line of its own: a file
  already carrying it is left byte-identical and the run says `skills note already in <path>`. A
  file that merely quotes the marker inside other text is not considered seeded and still gets it.
- Like the other side-effects it cannot fail an init — any error is `notice: skills note skipped`.
- `--skills-note` is a standalone mode: it resolves the project root, seeds the note, and exits
  before the ledger, the unit files and any `systemctl` (it never resolves the XDG paths at all),
  so one project's memory can be refreshed on its own. Combining it with `--remote-host` /
  `$ICKY_REMOTE_HOST`, or with `--no-skills-note`, is a usage error.

## Bind address (`--bind`, `--gen-bind-dropin`)
On a host with no template yet, icky renders `ExecStart=/usr/local/bin/icarus serve --addr
127.0.0.1:%i` — loopback-only. This is the **default-loopback guarantee**: a fresh install with no
`--bind` renders byte-for-byte what icky always rendered (locked by a golden test,
`TestRenderTemplateUnit`, in `systemd_test.go`).

On a host that already HAS a template (every instance there, since the template is shared by every
`%i`), no-`--bind` instead matches what is already live: icky reads the existing
`icarus-serve@.service`'s own `--addr HOST:%i` and uses `HOST` as the default (`effectiveBind` in
`systemd.go`). This is derived from the file on disk, never a hardcoded per-host table — a host
whose template already binds `10.0.0.1` keeps binding `10.0.0.1` without anyone having to remember
to pass `--bind` on every subsequent project's first run. Every probe that asks "is this port
already serving" — `--list`'s LISTENING/STATE columns, the port allocator, the post-activation HTTP
check — asks at this SAME derived address, not loopback, so a unit bound to a WireGuard address is
never misreported as down.

- `icky --bind ADDR` validates `ADDR` as an IP literal (`net.ParseIP`) and renders the template's
  `--addr` as `ADDR:%i`, overriding the derived default. This only affects the template file icky
  (re-)writes — a brand-new install, or an existing template overwritten with `--force`. It does
  **not** touch instances whose template is already on disk and unchanged.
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

## Remote dispatch (`--remote-host`, or `$ICKY_REMOTE_HOST`)
`cd` into a project on one host and provision its `icarus-serve` instance on ANOTHER host — the
icarus_gateway shape, where a developer's workstation (e.g. lewis) drives the primary serve host
(e.g. monty) over the mesh. Local mode is completely unchanged by this: every flag below is
additive and the local ledger/unit/symlink/Vimium-C path never runs for a remote-dispatched
invocation.

**Default remote host.** `--remote-host` wins if given; otherwise, unless `--local` is passed,
icky reads `$ICKY_REMOTE_HOST` as the default. This is what lets lewis's shell init export
`ICKY_REMOTE_HOST=monty` once (see `exports.zsh`) and have a plain `icky` with no flags provision
on monty — the workflow this tool exists for. `--local` forces local mode even when the variable
is set.

    icky --remote-host monty
                           # rsync this project to <remote-dir>/<basename> ONLY if it does not
                           # already exist there, then run icky over ssh every time
    icky                   # same, reading $ICKY_REMOTE_HOST for the host
    icky --local           # force local mode even if $ICKY_REMOTE_HOST is set
    icky --remote-host monty --remote-dir /data/icarus/projects
                           # (default shown) the remote parent directory project trees sync under
    icky --remote-host monty --remote-icky /data/icarus/home/.local/bin/icky
                           # remote icky binary to invoke (default: "icky" on the remote $PATH)
    icky --remote-host monty --remote-env XDG_STATE_HOME=/data/icarus/home/.local/state
                           # KEY=VALUE exported before the remote icky runs (repeatable); derived
                           # automatically over ssh when not given — see "Ledger state dir" below
    icky --remote-host monty --remote-meta-root /home/n0ko/Programs/ai/icarus
                           # --meta-root to pass the remote icky (a REMOTE path; local --meta-root
                           # is never sent across, since it names a local filesystem location).
                           # Usually unnecessary: the remote icky's own resolveMetaRoot already
                           # finds the right meta root from whichever ledger it loads.
    icky --remote-host monty --remote-bind 10.0.0.1
                           # --bind to pass the remote icky; omit it (the default) and the remote
                           # icky derives its own bind from ITS OWN existing template — this host
                           # never has to know or guess another host's bind address
    icky --remote-host monty --rsync-exclude '*.log'
                           # additional rsync --exclude (repeatable; node_modules, __pycache__,
                           # .venv are always excluded, matching the gateway cutover's own sync)

### Copy safety: rsync runs once, not on every invocation
The FIRST time `<remote-dir>/<name>` is seen on the remote host, icky does a full
`rsync -a --delete <excludes> <root> <remote-host>:<remote-dir>/` (source without a trailing
slash, so the directory itself lands under `<remote-dir>`, not just its contents; the destination
is always HOST-QUALIFIED — never a bare local path, which would silently copy onto the host running
icky instead of reaching the remote one). On every LATER run against that same project, icky does
**not** rsync at all — it only ssh's over to make sure the unit is enabled and the ledger row
exists, exactly like a local re-run is a no-op once a project is registered.

    icky --remote-host monty --sync            # push local files again: rsync --update, no --delete
    icky --remote-host monty --sync --delete    # mirror local onto remote exactly: rsync --delete

`--delete` requires `--sync` (there is nothing to mirror or push on a tree icky has decided not to
touch). Plain `--sync` never removes a file that only exists remotely — `--update` means a newer
file on the remote side is left alone, so nothing already on monty is silently clobbered by an
older lewis checkout. A plain `--dry-run` against a project that already exists remotely, with no
`--sync`, still runs a read-only `rsync --dry-run --itemize-changes` and prints whatever differs,
so you can see what `--sync` *would* change without ever running it.

### Ledger state dir (the two-ledger trap, derived automatically)
A project registered on the remote host must land in the SAME `ports.json` the gateway's
`GET /config/instances` (the web UI's `instance -> new project` picker) reads — not whatever
`$XDG_STATE_HOME`/`$HOME` happens to be in the ssh session's ordinary login environment. Unless
`--remote-env XDG_STATE_HOME=...` is given explicitly, icky asks the remote host, over ssh, for its
own `icarus-gateway.service`'s `XDG_STATE_HOME` (`systemctl --user show icarus-gateway.service -p
Environment --value`) and exports that before running the remote icky. A host with no
`icarus-gateway.service` (or unreachable) is not an error — there's just nothing to derive, and the
remote icky falls back to its own ordinary default.

What happens, in order:
1. The project root is resolved locally, exactly as in local mode.
2. icky probes, over ssh, whether `<remote-dir>/<name>` already exists, and derives
   `XDG_STATE_HOME` as above — both read-only, and both run even under `--dry-run`, since the rsync
   decision and the ledger path ARE the things `--dry-run` exists to narrate accurately, not guess.
3. rsync runs per "Copy safety" above (once, or on `--sync`).
4. `ssh <remote-host> -- sh -c 'PATH="$HOME/.local/bin:$PATH" <env...> <remote-icky> --dir
   <remote-dir>/<name> ...'` runs icky there with the translated flags (`--port`, `--theme`,
   `--no-theme`, `--force`, `--no-enable`, `--no-symlink`, `--dry-run` pass straight through;
   `--no-vimium` is always added, since Vimium-C lives in a browser on THIS host, never the remote
   one). The `PATH="$HOME/.local/bin:$PATH"` prefix is load-bearing, not cosmetic: `ssh host --
   cmd` runs `cmd` through a non-interactive, non-login shell that sources NO profile at all — not
   `.bashrc`, not `.zshrc`, not `.profile` — so a remote icky installed under the ordinary
   `$HOME/.local/bin` (where this project's own install step puts it) is invisible to a bare `icky`
   lookup even though an interactive login to the same host finds it immediately. Without this
   prefix, the whole remote dispatch silently did nothing: ssh itself exits 0 (it only reports
   failures of the SSH session, not of a command that was never found inside it), so there was no
   error, no ledger row, and no unit — just a dry-run that narrated correctly and a real run that
   looked identical but changed nothing on the remote side.
5. The REMOTE icky does everything local mode does there: ledger, units, activation, Projects/
   symlink, theme. This host's `--dry-run` narrates the rsync/ssh commands and runs neither —
   remote dispatch obeys the same dry-run contract as every other side-effect.

Vimium-C exclusion rules are not applied automatically in remote mode (there is no local port to
match against a remote bind address yet); add them by hand if your browser reaches the remote
instance directly. `--list` is always local — check a remote host's ledger with
`ssh <remote-host> icky --list` (or the right `XDG_STATE_HOME`, see "The two-ledger trap" above).

## Deviations from the spec (deliberate)
- `Restart=always` + `RestartSec=3` instead of `on-failure`: the Ctrl-K Shift-R restart tail
  relies on restart after a clean exit.
- `EnvironmentFile=-%h/.config/icarus/serve.env`: optional user-readable provider keys; the
  user manager cannot read root-only `/etc/icarus/serve.env`.

## Notes
- Port listening but user unit inactive (e.g. the SYSTEM unit `icarus-serve.service` on 7654):
  icky prints a notice and skips activation; hand over with `sudo systemctl disable --now icarus-serve && icky`.
- Without linger, user units stop at logout: `loginctl enable-linger $USER` (advised, not run).
- icky never reads or writes `settings.json` (the icarus harness's own config, including
  `web.serve.trusted_peer_cidrs`) on any host, local or remote — that stays a host-wide setting
  the harness owns, never a per-project bootstrapper concern.
