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

## Project root
Nearest ancestor with `.icarus/`, else `AGENTS.md`/`agents.md`, else `git rev-parse
--show-toplevel`, else cwd. The walk never reaches `$HOME` (it has a stray `.git` and
`.icarus`); `$HOME` as root is refused unless `--force`.

## Ledger and port scheme
`${XDG_STATE_HOME:-~/.local/state}/icky/ports.json` maps project root → port (flock on
`ports.json.lock`, atomic temp+rename). Same project → same port; new project → max(known)+1,
base 7654, skipping ports that already listen. A missing ledger is bootstrapped from existing
`icarus-serve@<PORT>.service.d/*.conf` drop-ins whose WorkingDirectory exists (stale: warn+skip).

## Files written
`${XDG_CONFIG_HOME:-~/.config}/systemd/user/icarus-serve@.service` (template) and
`icarus-serve@<PORT>.service.d/override.conf` (`WorkingDirectory=<root>`; legacy `overide.conf` is
renamed first). Existing-but-different: template → warn and keep, drop-in → error; `--force` overwrites.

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
