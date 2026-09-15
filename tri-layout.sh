#!/bin/bash
# tri-layout.sh — Apply the docked 3-monitor layout (eDP-1 + side + strip)
# and swap dwm to the 'singletag' variant (config.tri.h).
#
# Geometry mirrors the arandr-saved ~/.screenlayout/3monitors.sh:
#   eDP-1  2560x1600 @ 1920x0     primary, top right
#   side   1920x1200 @ 0x400      left   (was DP-1 when saved)
#   strip  2560x720  @ 1920x1600  below eDP-1 (was DP-2 when saved)
#
# Connector names are NOT hardcoded: DP-N numbering changes after a dock
# replug (see xenon-monitor-connector). The strip is whichever connected
# external lists a 2560x720 mode; the side monitor is the other one.
#
# Set DWM_HOTSWAP_NOSWAP=1 to apply geometry only (dwm-hotswap.sh does this
# when it is the caller, so the two never deadlock on each other's lock).

set -euo pipefail

log() { echo "[tri-layout] $*" >&2; }

WALLPAPER="$HOME/Pictures/archCraft.png"
HOTSWAP="/home/n0ko/scripts/dwm-hotswap.sh"
EDPOUTPUT="eDP-1"
EDPMODE="2560x1600"
STRIPMODE="2560x720"
SIDEMODE="1920x1200"

XR=$(xrandr --query 2>/dev/null)

# Free CRTCs held by stale disconnected outputs from a previous dock session.
while IFS= read -r stale; do
    log "Freeing stale CRTC on $stale"
    xrandr --output "$stale" --off 2>/dev/null || true
done < <(printf '%s\n' "$XR" | grep -E '^(DP|HDMI)-[0-9]+ disconnected [0-9]' | awk '{print $1}')

mapfile -t EXTS < <(printf '%s\n' "$XR" | grep -E '^(DP|HDMI)-[0-9]+ connected' | awk '{print $1}')

if [[ "${#EXTS[@]}" -lt 2 ]]; then
    log "ERROR: need 2 connected externals, found ${#EXTS[@]} (${EXTS[*]:-none})"
    notify-send "tri-layout" "Need 2 external monitors, found ${#EXTS[@]}" --urgency=critical
    exit 1
fi

# Does output $1 list mode $2?
has_mode() {
    printf '%s\n' "$XR" | awk -v out="$1" '/^[^ ]/{f=($1==out)} f && /^ /{print $1}' | grep -qx "$2"
}

STRIP="" SIDE=""
for o in "${EXTS[@]}"; do
    if [[ -z "$STRIP" ]] && has_mode "$o" "$STRIPMODE"; then
        STRIP="$o"
    else
        SIDE="${SIDE:-$o}"
    fi
done

if [[ -z "$STRIP" || -z "$SIDE" ]]; then
    log "WARNING: could not identify strip ($STRIPMODE) vs side; falling back to ${EXTS[0]}=side ${EXTS[1]}=strip"
    SIDE="${EXTS[0]}"
    STRIP="${EXTS[1]}"
fi

if has_mode "$SIDE" "$SIDEMODE"; then
    SIDE_MODE_ARGS=(--mode "$SIDEMODE")
else
    log "WARNING: $SIDE has no $SIDEMODE mode, using --preferred"
    SIDE_MODE_ARGS=(--preferred)
fi
if has_mode "$STRIP" "$STRIPMODE"; then
    STRIP_MODE_ARGS=(--mode "$STRIPMODE")
else
    STRIP_MODE_ARGS=(--preferred)
fi

log "eDP-1 primary, side=$SIDE (left), strip=$STRIP (below)"

# Power off anything else that still holds a CRTC.
OTHER_ACTIVE=$(printf '%s\n' "$XR" \
    | grep -E '^[A-Za-z0-9-]+ connected (primary )?[0-9]+x[0-9]+\+[0-9]+\+[0-9]+' \
    | awk '{print $1}' | grep -vx -e "$EDPOUTPUT" -e "$SIDE" -e "$STRIP" || true)

XRANDR_ARGS=(
    --output "$EDPOUTPUT" --primary --mode "$EDPMODE" --pos 1920x0 --rotate normal
    --output "$SIDE"  "${SIDE_MODE_ARGS[@]}"  --pos 0x400     --rotate normal
    --output "$STRIP" "${STRIP_MODE_ARGS[@]}" --pos 1920x1600 --rotate normal
)
for out in $OTHER_ACTIVE; do
    log "Powering off stale active output: $out"
    XRANDR_ARGS+=(--output "$out" --off)
done

if ! xrandr "${XRANDR_ARGS[@]}"; then
    log "ERROR: xrandr failed applying 3-monitor layout"
    notify-send "tri-layout" "xrandr failed applying eDP-1+$SIDE+$STRIP layout" --urgency=critical
    exit 1
fi

feh --bg-fill "$WALLPAPER" --bg-fill "$WALLPAPER" --bg-fill "$WALLPAPER" 2>/dev/null || true
log "Applied: $EDPOUTPUT ${EDPMODE}+1920+0 (primary), $SIDE at 0x400, $STRIP at 1920x1600"

if [[ "${DWM_HOTSWAP_NOSWAP:-0}" == "1" ]]; then
    log "DWM_HOTSWAP_NOSWAP set, not touching dwm"
    exit 0
fi

"$HOTSWAP" singletag
