package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"syscall"
	"time"
)

// entry is one ledger row: a project root's port assignment. Theme and
// ParkedAt are additive — a row written before they existed simply lacks
// them, and older readers ignore the fields.
type entry struct {
	Port       int        `json:"port"`
	AssignedAt time.Time  `json:"assigned_at"`
	Source     string     `json:"source,omitempty"` // "icky" or "import"
	Theme      string     `json:"theme,omitempty"`
	ParkedAt   *time.Time `json:"parked_at,omitempty"`
}

// ledger maps absolute, symlink-resolved project roots to ports.
type ledger struct {
	Version  int              `json:"version"`
	Projects map[string]entry `json:"projects"`
}

func newLedger() *ledger {
	return &ledger{Version: 1, Projects: map[string]entry{}}
}

// lockLedger takes an exclusive flock on the ledger's lock file for the
// whole read-modify-write. The returned func releases it.
func lockLedger(p paths) (func(), error) {
	if err := os.MkdirAll(p.stateDir, 0o755); err != nil {
		return nil, fmt.Errorf("create %s: %w", p.stateDir, err)
	}
	f, err := os.OpenFile(p.lock, os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", p.lock, err)
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("lock %s: %w", p.lock, err)
	}
	return func() {
		_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
		_ = f.Close()
	}, nil
}

// loadLedger reads the ledger; exists is false when the file is absent.
func loadLedger(path string) (led *ledger, exists bool, err error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return newLedger(), false, nil
	}
	if err != nil {
		return nil, false, fmt.Errorf("read %s: %w", path, err)
	}
	led = newLedger()
	if err := json.Unmarshal(data, led); err != nil {
		return nil, false, fmt.Errorf("parse %s: %w", path, err)
	}
	if led.Projects == nil {
		led.Projects = map[string]entry{}
	}
	return led, true, nil
}

// save writes the ledger atomically (temp file in the same dir + rename).
func (l *ledger) save(path string) error {
	data, err := json.MarshalIndent(l, "", "  ")
	if err != nil {
		return fmt.Errorf("encode ledger: %w", err)
	}
	data = append(data, '\n')
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("create %s: %w", dir, err)
	}
	tmp, err := os.CreateTemp(dir, ".ports-*.json")
	if err != nil {
		return fmt.Errorf("temp file in %s: %w", dir, err)
	}
	name := tmp.Name()
	fail := func(err error) error {
		_ = tmp.Close()
		_ = os.Remove(name)
		return fmt.Errorf("write %s: %w", path, err)
	}
	if _, err := tmp.Write(data); err != nil {
		return fail(err)
	}
	if err := tmp.Sync(); err != nil {
		return fail(err)
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(name)
		return fmt.Errorf("write %s: %w", path, err)
	}
	if err := os.Chmod(name, 0o644); err != nil {
		_ = os.Remove(name)
		return fmt.Errorf("chmod %s: %w", name, err)
	}
	if err := os.Rename(name, path); err != nil {
		_ = os.Remove(name)
		return fmt.Errorf("rename to %s: %w", path, err)
	}
	return nil
}

// assign records root -> port and reports whether the ledger changed. A
// remap keeps the project's theme and parked_at: the palette identifies the
// project, not the port, and parking is a property of the project.
func (l *ledger) assign(root string, port int) bool {
	prev, had := l.Projects[root]
	if had && prev.Port == port {
		return false
	}
	l.Projects[root] = entry{Port: port, AssignedAt: time.Now().UTC(), Source: "icky", Theme: prev.Theme, ParkedAt: prev.ParkedAt}
	return true
}

// clearParked removes root's parked_at stamp and reports whether one was
// removed. A root with no row, or a row that is not parked, is a no-op.
func (l *ledger) clearParked(root string) bool {
	e, ok := l.Projects[root]
	if !ok || e.ParkedAt == nil {
		return false
	}
	e.ParkedAt = nil
	l.Projects[root] = e
	return true
}

// setTheme records root's theme and reports whether the ledger changed. A
// root with no row yet is ignored; assign runs first.
func (l *ledger) setTheme(root, theme string) bool {
	e, ok := l.Projects[root]
	if !ok || theme == "" || e.Theme == theme {
		return false
	}
	e.Theme = theme
	l.Projects[root] = e
	return true
}

// importDropIns bootstraps a missing ledger from existing systemd drop-ins
// whose WorkingDirectory exists on disk; stale ones are warned about and
// skipped. Returns the number imported.
func (l *ledger) importDropIns(dropins map[int]dropIn, warn io.Writer) int {
	n := 0
	for _, port := range sortedPorts(dropins) {
		d := dropins[port]
		st, err := os.Stat(d.Dir)
		if err != nil || !st.IsDir() {
			fmt.Fprintf(warn, "icky: warning: skipping %s: WorkingDirectory=%s does not exist\n", d.File, d.Dir)
			continue
		}
		if _, dup := l.Projects[d.Dir]; dup {
			continue
		}
		l.Projects[d.Dir] = entry{Port: port, AssignedAt: time.Now().UTC(), Source: "import"}
		n++
	}
	return n
}

// knownPorts merges drop-in instances and ledger rows into port -> root;
// the ledger wins on conflict.
func knownPorts(l *ledger, dropins map[int]dropIn) map[int]string {
	known := make(map[int]string, len(dropins)+len(l.Projects))
	for port, d := range dropins {
		known[port] = d.Dir
	}
	for root, e := range l.Projects {
		known[e.Port] = root
	}
	return known
}

// allocation is the outcome of assigning a port to one project. New reports
// whether the project did NOT already hold this port — the gate for the
// one-shot side-effects (a fresh instance needs Vimium-C exclusion rules; a
// re-run of an already-registered project does not).
type allocation struct {
	Port   int
	Reason string
	New    bool
}

// allocate picks the port for root. Same project reuses its port; an
// explicit --port must not belong to another project or be listening; a
// new project gets max(known)+1 (min basePort), skipping listening ports.
// bind is the address live instances actually use (effectiveBind) — the
// listening probes below check THAT address, not a hardcoded loopback, so a
// port already held by a WireGuard-bound instance is never handed out twice.
func allocate(l *ledger, dropins map[int]dropIn, root string, explicit int, force bool, bind string) (allocation, error) {
	known := knownPorts(l, dropins)
	cur, has := l.Projects[root]
	fail := func(err error) (allocation, error) { return allocation{}, err }

	if explicit != 0 {
		if owner, ok := known[explicit]; ok && owner != root {
			return fail(fmt.Errorf("port %d is already mapped to %s", explicit, owner))
		}
		if has && cur.Port == explicit {
			return allocation{Port: explicit, Reason: "explicit --port, matches ledger"}, nil
		}
		if has && !force {
			return fail(fmt.Errorf("project is already mapped to port %d; pass --force to remap to %d", cur.Port, explicit))
		}
		lst, err := listening(bind, explicit)
		if err != nil {
			return fail(err)
		}
		if lst {
			return fail(fmt.Errorf("port %d is already listening", explicit))
		}
		if has {
			return allocation{Port: explicit, New: true, Reason: fmt.Sprintf(
				"explicit --port, remapped from %d; disable the old instance with: systemctl --user disable --now icarus-serve@%d.service",
				cur.Port, cur.Port)}, nil
		}
		return allocation{Port: explicit, Reason: "explicit --port", New: true}, nil
	}

	if has {
		return allocation{Port: cur.Port, Reason: "reused from ledger"}, nil
	}
	for _, port := range sortedKeys(known) {
		if known[port] == root {
			return allocation{Port: port, Reason: "reused from existing drop-in"}, nil
		}
	}

	next := basePort
	for port := range known {
		if port >= next {
			next = port + 1
		}
	}
	for tries := 0; tries < 512 && next <= 65535; tries++ {
		if _, taken := known[next]; !taken {
			lst, err := listening(bind, next)
			if err != nil {
				return fail(err)
			}
			if !lst {
				return allocation{Port: next, Reason: "allocated", New: true}, nil
			}
		}
		next++
	}
	return fail(fmt.Errorf("no free port found above %d", basePort))
}

// listening reports whether bind:port already has a listener, by
// attempting a bind and releasing it. Only EADDRINUSE means "listening";
// any other bind failure (EACCES, ENFILE, ...) is returned as an error so
// callers surface it instead of misreporting or walking the port space.
// bind is the address live instances actually use (effectiveBind): probing
// loopback for a unit bound to a WireGuard address always misreports it as
// down, and vice versa.
func listening(bind string, port int) (bool, error) {
	l, err := net.Listen("tcp", net.JoinHostPort(bind, strconv.Itoa(port)))
	if err != nil {
		if errors.Is(err, syscall.EADDRINUSE) {
			return true, nil
		}
		return false, fmt.Errorf("probe %s: %w", net.JoinHostPort(bind, strconv.Itoa(port)), err)
	}
	_ = l.Close()
	return false, nil
}

// listeningCell renders listening() for the --list table.
func listeningCell(bind string, port int) string {
	lst, err := listening(bind, port)
	if err != nil {
		return "error"
	}
	return strconv.FormatBool(lst)
}

// sortedRoots returns the ledger's project roots in ledger order — by port
// ascending, ties broken by root — the canonical iteration order every
// consumer (--list, the Projects/ view, the theme round-robin) shares.
func sortedRoots(l *ledger) []string {
	roots := make([]string, 0, len(l.Projects))
	for root := range l.Projects {
		roots = append(roots, root)
	}
	sort.Slice(roots, func(i, j int) bool {
		if l.Projects[roots[i]].Port != l.Projects[roots[j]].Port {
			return l.Projects[roots[i]].Port < l.Projects[roots[j]].Port
		}
		return roots[i] < roots[j]
	})
	return roots
}

func sortedPorts(m map[int]dropIn) []int {
	ports := make([]int, 0, len(m))
	for p := range m {
		ports = append(ports, p)
	}
	sort.Ints(ports)
	return ports
}

func sortedKeys(m map[int]string) []int {
	ports := make([]int, 0, len(m))
	for p := range m {
		ports = append(ports, p)
	}
	sort.Ints(ports)
	return ports
}
