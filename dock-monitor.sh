#!/bin/bash
# dock-monitor.sh — Event-driven dock display handler
# Listens for DRM hotplug events via udevadm monitor (blocks, no polling).
# On hotplug: debounces, frees stale CRTCs, waits for CRTC readiness, applies layout.

set -euo pipefail

# DISPLAY is resolved per event from the X server that owns the active VT
# (lewis has run :0 on tty1 and :1 on tty4 at the same time; talking to the
# wrong one silently no-ops, see ~/bling/dwm/lessons/idle-panel-blanking.md).
export DISPLAY="${DISPLAY:-:0}"
export XAUTHORITY=/home/n0ko/.Xauthority

active_display() {
    local vt line
    vt=$(cat /sys/class/tty/tty0/active)
    vt="vt${vt#tty}"
    while read -r line; do
        [[ "$line" == *" $vt "* ]] || continue
        [[ "$line" =~ \ (:[0-9]+)\  ]] && { echo "${BASH_REMATCH[1]}"; return 0; }
    done < <(pgrep -a -x Xorg)
    return 1
}
export DBUS_SESSION_BUS_ADDRESS="unix:path=/run/user/$(id -u)/bus"

LOCKFILE="/tmp/dock-monitor-action.lock"
DEBOUNCE_SECONDS=5
LAST_ACTION_FILE="/tmp/dock-monitor-last"

log() { echo "[dock-monitor] $(date '+%H:%M:%S') $*"; }

# ── Topology gate ─────────────────────────────────────────────────────────────
# `xset dpms force off` emits a DRM `change` uevent of its own. Without this
# gate, idle-suspend blanking the panels wakes this handler, which runs
# wait_for_crtcs -> `xrandr --output DP-x --off`, and that modeset resets the X
# idle counter to ~0 AND re-lights the panels. idle-suspend then sees idle <
# DPMS_SEC, forces DPMS on, the counter climbs back to DPMS_SEC, and the cycle
# repeats every ~30 s: the panels strobe for as long as the desk stays idle.
# (Verified 2026-09-24: idle 290830ms -> 1088ms across that one --off.)
#
# So: act only when the connected-output set has really changed. It is NOT
# enough to compare the fingerprint at the instant the uevent arrives. Powering
# a DisplayPort/HDMI panel down makes it drop its hotplug detect line, so the
# connected set blinks for ~1-15 s and then comes back by itself. Observed on
# lewis: `DP-1,DP-2,eDP-1,HDMI-1` -> `DP-1,DP-2,eDP-1` -> back, at +5 s in one
# run and +14.5 s in another, with the panels never touched by a human.
# A real dock/undock does not blink: the new set is stable.
#
# Hence the gate requires the change to PERSIST. On an event that differs from
# the last acted topology, re-read after TOPOLOGY_CONFIRM_SEC and act only if
# it still differs. Cost: a genuine dock is applied TOPOLOGY_CONFIRM_SEC later
# than before. Benefit: a DPMS cycle never re-modesets, so the panels stay dark.
#
# Deliberately the connected SET only, not modes or positions: those are what
# this script itself rewrites, and including them would make our own action
# look like a fresh hotplug.
#
# State lives in a FILE, not a shell variable: handle_hotplug is invoked as
# `handle_hotplug &`, so a parent-shell variable would never be updated.
TOPOLOGY_FILE="/tmp/dock-monitor-topology"
TOPOLOGY_CONFIRM_SEC="${TOPOLOGY_CONFIRM_SEC:-20}"

topology_fingerprint() {
    xrandr --query 2>/dev/null | awk '/ connected /{print $1}' | sort | paste -sd, -
}

# ── NIC switching ──────────────────────────────────────────────────────────────
# On dock: bring up eth0 with DHCP, disable wlan0
# On undock: bring wlan0 back via iwd, drop eth0

switch_to_ethernet() {
    if ! ip link show eth0 &>/dev/null; then
        log "eth0 not present, skipping NIC switch"
        return
    fi

    log "Switching to ethernet (eth0)"
    sudo ip link set eth0 up 2>/dev/null || true
    sleep 2  # Wait for link to come up

    # The system dhcpcd daemon ignores eth0 on hotplug. Use dhcpcd -T to
    # probe for a lease, then apply it manually with ip addr/route.
    log "Probing DHCP on eth0..."
    local lease_info
    lease_info=$(sudo dhcpcd -T eth0 2>&1 | grep 'leased' || true)

    if [[ -n "$lease_info" ]]; then
        local ip
        ip=$(echo "$lease_info" | grep -oP 'leased \K[0-9.]+')
        if [[ -n "$ip" ]]; then
            log "DHCP offered $ip, applying manually"
            sudo ip addr add "$ip/24" dev eth0 2>/dev/null || true
            sudo ip route add default via 192.168.50.1 dev eth0 metric 100 2>/dev/null || true
        fi
    else
        log "DHCP probe failed, no lease"
    fi

    # Wait briefly for IP to appear
    sleep 2

    # Verify actual connectivity through eth0 before killing wlan0
    if ip addr show eth0 | grep -q 'inet ' && ping -c1 -W2 -I eth0 192.168.50.1 &>/dev/null; then
        log "eth0 verified (IP + gateway reachable), disabling wlan0"
        sudo ip link set wlan0 down
        # Rebind eth0 non-disruptively so DNS resolvers update (does NOT tear wg0)
        log "Rebinding eth0 for DNS (dhcpcd -n, preserves wg0)"
        sudo dhcpcd -n eth0 2>/dev/null || true
        sleep 2
        log "Restarting wg-quick@wg0 to re-resolve peer endpoint"
        sudo systemctl restart wg-quick@wg0 2>/dev/null || true
    else
        log "WARNING: eth0 not ready, keeping wlan0 active"
    fi
}

switch_to_wifi() {
    log "Switching to wifi (wlan0)"
    sudo ip link set eth0 down 2>/dev/null || true
    sudo ip addr flush dev eth0 2>/dev/null || true
    sudo ip link set wlan0 up
    # iwd should auto-reconnect to known networks
    sleep 3
    # Rebind wlan0 non-disruptively (does NOT tear wg0)
    log "Rebinding wlan0 for DHCP + DNS (dhcpcd -n, preserves wg0)"
    sudo dhcpcd -n wlan0 2>/dev/null || true
    if ! ip addr show wlan0 | grep -q 'inet '; then
        log "wlan0 still has no IP after rebind, requesting DHCP in background"
        sudo dhcpcd -b wlan0 2>/dev/null || true
    fi
    sleep 2
    log "Restarting wg-quick@wg0 to re-resolve peer endpoint"
    sudo systemctl restart wg-quick@wg0 2>/dev/null || true
    log "wlan0 active"
}

# Count connected EXTERNAL outputs (DP *and* HDMI).
# This MUST include HDMI: the lewis desk drives one of its panels over HDMI-1,
# so a DP-only count read 1 when 2 externals were plugged, which sent the desk
# down the "Single external -> mobile layout" branch and hotswapped dwm to the
# pertag/mobile build (verified: /tmp/dwm-monitor-state showed version=mobile
# with all four panels connected). The old grep was `^DP-[0-9]+ connected`.
count_external() {
    # grep -c prints the count but EXITS 1 on zero matches; the old
    # `|| echo 0` then appended a SECOND "0", yielding "0\n0" and
    # downstream `[[ -ge ]]` arithmetic-syntax errors. Capture + default.
    local n
    n=$(xrandr --query 2>/dev/null | grep -cE '^(DP|HDMI)-[0-9]+ connected') || true
    printf '%s\n' "${n:-0}"
}

# True when any connected external lists a 3840x2160 mode (the old 4K desk).
has_4k_external() {
    xrandr --query 2>/dev/null | awk '
        /^[^ ]/ { f = ($1 != "eDP-1" && $2 == "connected") }
        f && /^ / && $1 == "3840x2160" { found = 1; exit }
        END { exit !found }'
}

# Turn off any DP output that is disconnected but still holds a mode/CRTC — a
# "phantom" monitor. Xinerama keeps reporting it, so dwm sees an extra screen
# (and an extra tag set) until the CRTC is freed. Used on undock and before
# CRTC allocation on dock.
free_stale_crtcs() {
    while IFS= read -r stale; do
        log "Freeing stale CRTC on $stale"
        xrandr --output "$stale" --off 2>/dev/null || true
    done < <(xrandr --query 2>/dev/null | grep -E '^DP-[0-9]+ disconnected [0-9]' | awk '{print $1}')
}

# Wait until xrandr can allocate CRTCs for all connected DP outputs.
# Frees stale disconnected outputs first, then tries enabling one at a time.
wait_for_crtcs() {
    local max_attempts=10
    for attempt in $(seq 1 $max_attempts); do
        # Free stale CRTCs
        free_stale_crtcs

        # Check if we can enable a DP output
        local test_dp
        test_dp=$(xrandr --query 2>/dev/null | grep -E '^DP-[0-9]+ connected' | head -1 | awk '{print $1}')
        if [[ -n "$test_dp" ]]; then
            if xrandr --output "$test_dp" --preferred --pos 0x1600 2>/dev/null; then
                xrandr --output "$test_dp" --off 2>/dev/null || true
                log "CRTCs ready (attempt $attempt)"
                return 0
            fi
        fi
        log "CRTCs not ready, waiting (attempt $attempt/$max_attempts)..."
        sleep 2
    done
    log "CRTCs never became ready"
    return 1
}

handle_hotplug() {
    local d
    if d=$(active_display) && [[ "$d" != "$DISPLAY" ]]; then
        log "Active X server is $d (was $DISPLAY), switching"
        export DISPLAY="$d"
    fi
    # Debounce: skip if we acted within DEBOUNCE_SECONDS
    if [[ -f "$LAST_ACTION_FILE" ]]; then
        local last now diff
        last=$(cat "$LAST_ACTION_FILE")
        now=$(date +%s)
        diff=$((now - last))
        if [[ $diff -lt $DEBOUNCE_SECONDS ]]; then
            log "Debounce: skipping (${diff}s since last action)"
            return
        fi
    fi

    # Single-instance lock for the action phase
    (
        flock -n 200 || { log "Another action in progress, skipping"; return; }

        # Topology gate: act only on a change that PERSISTS (see the gate
        # header -- powering a panel down blinks the connected set for up to
        # ~15 s). An empty fingerprint means xrandr could not be read (X
        # restarting, wrong DISPLAY); treat that as unknown and fall through to
        # the normal path rather than silently swallowing a real dock event.
        local topo prev
        topo=$(topology_fingerprint)
        prev=$(cat "$TOPOLOGY_FILE" 2>/dev/null || true)
        if [[ -n "$topo" && "$topo" == "$prev" ]]; then
            log "No topology change ($topo), ignoring event (DPMS-induced uevent?)"
            return
        fi

        # Differs now -- but is it the power-down blink, or a real dock?
        log "Topology differs ('$prev' -> '$topo'); confirming over ${TOPOLOGY_CONFIRM_SEC}s"
        sleep "$TOPOLOGY_CONFIRM_SEC"
        local settled
        settled=$(topology_fingerprint)
        if [[ -n "$settled" && "$settled" == "$prev" ]]; then
            log "Topology settled back to '$settled' -- transient (DPMS power blink), ignoring"
            return
        fi
        log "Topology change confirmed: '${prev:-<unknown>}' -> '${settled:-$topo}'"
        printf '%s\n' "${settled:-$topo}" > "$TOPOLOGY_FILE"

        date +%s > "$LAST_ACTION_FILE"

        sleep 3  # Let MST hub settle after hotplug event

        local dp_count
        dp_count=$(count_external)
        log "Hotplug event: $dp_count external (DP+HDMI) outputs detected"

        if [[ "$dp_count" -ge 2 ]]; then
            switch_to_ethernet
            if wait_for_crtcs; then
                if has_4k_external; then
                    # Old 4K desk: two 3840x2160 panels -> pertag-multi.
                    log "Dock detected (4K externals), switching to lewis 3-monitor layout"
                    /home/n0ko/scripts/lewis-layout.sh 2>&1 | while read -r line; do log "$line"; done
                else
                    # eDP-1 + 1920x1200 side + 2560x720 strip -> singletag.
                    # tri-layout.sh applies ~/.screenlayout/3monitors.sh geometry
                    # (outputs detected dynamically) then hotswaps dwm itself.
                    log "Dock detected, switching to tri layout (singletag)"
                    /home/n0ko/scripts/tri-layout.sh 2>&1 | while read -r line; do log "$line"; done
                fi
            else
                log "ERROR: Could not get CRTCs ready, staying on eDP-1"
            fi
        elif [[ "$dp_count" -eq 1 ]]; then
            log "Single external, switching to mobile layout (eDP-1 + external strip)"
            switch_to_ethernet
            # mobile-layout.sh detects the connected external dynamically (no
            # hardcoded output name) and applies the vertical eDP-1+ext xrandr
            # geometry. Then swap dwm to the 'mobile' variant whose tagmonmap
            # {1,1,0,...} actually splits tags across the 2 monitors.
            /home/n0ko/scripts/mobile-layout.sh 2>&1 | while read -r line; do log "$line"; done
            free_stale_crtcs
            /home/n0ko/scripts/dwm-hotswap.sh mobile 2>&1 | while read -r line; do log "$line"; done
        else
            log "No externals, switching to single-monitor pertag"
            switch_to_wifi
            # Drop any phantom DP CRTC left enabled after undock so the dwm
            # restart below sees exactly one Xinerama screen (one tag set).
            free_stale_crtcs
            /home/n0ko/scripts/dwm-hotswap.sh pertag 2>&1 | while read -r line; do log "$line"; done
        fi
    ) 200>"$LOCKFILE"
}

log "Starting dock monitor (event-driven, no polling)"

# Seed the topology gate so the first DPMS-induced uevent after start is seen
# as "nothing changed". If X is not up yet the fingerprint is empty and we
# write nothing: an unknown baseline must fall through to the real path rather
# than swallow a genuine dock event.
SEED=$(topology_fingerprint)
if [[ -n "$SEED" ]]; then
    printf '%s\n' "$SEED" > "$TOPOLOGY_FILE"
    log "Baseline topology: $SEED"
else
    log "Baseline topology unknown (X not readable yet); first event will act"
fi

# Block on udevadm monitor — zero CPU when idle.
# Filter to DRM subsystem change events (hotplug).
udevadm monitor --subsystem-match=drm --udev 2>/dev/null | while read -r line; do
    if [[ "$line" == *"change"* && "$line" == *"drm"* ]]; then
        handle_hotplug &
    fi
done
