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

## Deviations from the spec (deliberate)
- `Restart=always` + `RestartSec=3` instead of `on-failure`: the Ctrl-K Shift-R restart tail
  relies on restart after a clean exit.
- `EnvironmentFile=-%h/.config/icarus/serve.env`: optional user-readable provider keys; the
  user manager cannot read root-only `/etc/icarus/serve.env`.

## Notes
- Port listening but user unit inactive (e.g. the SYSTEM unit `icarus-serve.service` on 7654):
  icky prints a notice and skips activation; hand over with `sudo systemctl disable --now icarus-serve && icky`.
- Without linger, user units stop at logout: `loginctl enable-linger $USER` (advised, not run).
