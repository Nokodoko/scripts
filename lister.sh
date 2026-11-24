#!/usr/bin/env bash
# lister.sh — unified "lister of listers" launcher for dwm.
#
# Entry point behavior:
#   - If invoked with no args (the dwm keybinding path) we relaunch ourselves
#     inside a kitty window using the "kitty-lister" class so dwm's Rule
#     can float + center + size us.
#   - Inside the kitty child we set INSIDE=1 and run the Functions screen.
#
# Two kinds of screen:
#   live list  (Functions, wifi, blue, mount) — one screen that stays open:
#              the cursor sits on a row, a key acts on that row in place, and
#              the list refreshes itself every 2 s. Nothing is re-picked
#              between two actions (the same shape as audio-menu).
#                j / k  ↓ / ↑   move        g / G   first / last
#                enter  l  →     act on the row (connect, mount, open …)
#                r               rescan (wifi, blue)
#                q  h  ←  esc   back
#              On Functions a letter jumps straight in: r x p w b m.
#   tv picker  (run, killer, pass) — long lists where typing to filter is the
#              fast path; these are unchanged and close after one pick.
#
# Colors per lister:
#   run     -> green   (#00FF00)
#   killer  -> red     (#FF3030)
#   pass    -> magenta (#FF00FF)
#   wifi    -> yellow  (#FFD700)
#   blue    -> cyan    (#00FFFF)
#   mount   -> orange  (#FFA500)

set -u

KITTY_CLASS="kitty-lister"

# --- outer launch ------------------------------------------------------------
if [ "${INSIDE:-0}" != "1" ]; then
    export INSIDE=1
    exec kitty --class "$KITTY_CLASS" -- "$0" "$@"
fi

# --- inner (runs inside the kitty-lister window) ---------------------------

# Reset any inherited gum theming before each picker configures its own.
unset_gum() {
    unset GUM_CHOOSE_CURSOR_FOREGROUND GUM_CHOOSE_CURSOR_BACKGROUND \
          GUM_CHOOSE_SELECTED_FOREGROUND GUM_CHOOSE_HEADER_FOREGROUND \
          GUM_CHOOSE_ITEM_FOREGROUND GUM_CHOOSE_CURSOR \
          GUM_FILTER_INDICATOR_FOREGROUND GUM_FILTER_MATCH_FOREGROUND \
          GUM_FILTER_PROMPT_FOREGROUND GUM_FILTER_TEXT_FOREGROUND
}

apply_scheme() {
    # $1 = hex color (e.g. "#00FF00")
    local c="$1"
    export GUM_CHOOSE_CURSOR_FOREGROUND="#000000"
    export GUM_CHOOSE_CURSOR_BACKGROUND="$c"
    export GUM_CHOOSE_SELECTED_FOREGROUND="$c"
    export GUM_CHOOSE_HEADER_FOREGROUND="$c"
    export GUM_CHOOSE_ITEM_FOREGROUND="#F8F8F2"
    export GUM_CHOOSE_CURSOR="> "
    export GUM_FILTER_INDICATOR_FOREGROUND="$c"
    export GUM_FILTER_MATCH_FOREGROUND="$c"
    export GUM_FILTER_PROMPT_FOREGROUND="$c"
    export GUM_FILTER_TEXT_FOREGROUND="#F8F8F2"
}

# dbase-style title box + "Choose" subtitle, colored per lister.
# $1 = title text, $2 = hex color, $3 = subtitle noun (e.g. "command"),
# $4 = optional icon glyph.
lister_header() {
    local title="$1" color="$2" noun="$3" icon="${4:-}"
    local display="$title"
    [ -n "$icon" ] && display="$icon  $title"
    gum style --border double --padding "1" --foreground "$color" --italic "$display"
    echo "Choose $(gum style --foreground "$color" --italic "$noun")"
    echo "Choose:"
    echo
}

# ANSI helpers: column 1 rendered italic + truecolor; column 2 white.
# Hex -> R;G;B for 24-bit ANSI fg escape.
hex_to_rgb() {
    local h="${1#\#}"
    printf '%d;%d;%d' "0x${h:0:2}" "0x${h:2:2}" "0x${h:4:2}"
}

# $1=hex  $2=icon+name (col1)  $3=metadata (col2)
# Emits an ANSI-styled row. Column 1: italic + colored. Column 2: white.
fmt_row() {
    local rgb
    rgb=$(hex_to_rgb "$1")
    if [ -n "${3:-}" ]; then
        printf '\033[3;38;2;%sm%s\033[0m  \033[0;37m%s\033[0m\n' "$rgb" "$2" "$3"
    else
        printf '\033[3;38;2;%sm%s\033[0m\n' "$rgb" "$2"
    fi
}

# Back sentinel prepended to every filter list; if picked, signals return.
# Only the plain form is used — every menu prints "← Back" and applies styling
# at its own printf site, so no pre-styled variant is needed here.
BACK_PLAIN="← Back"

notify() { notify-send "$@" 2>/dev/null || true; }

# --- individual listers ------------------------------------------------------

run_dmenu() {
    # tv fuzzy picker over PATH executables. No pagination.
    local src pick name
    # NOTE: tv detects $SHELL and spawns source-commands under it. Under zsh,
    # `for d in $PATH` does NOT split on ':' (no sh_word_split by default),
    # so the loop iterates once over the whole PATH string and yields nothing.
    # Force bash to restore POSIX word-splitting semantics.
    src=$'bash -c \'{ printf "%s\\n" "\xe2\x86\x90 Back"; IFS=:; for d in $PATH; do [ -d "$d" ] || continue; find "$d" -maxdepth 1 -executable \\! -type d -printf "%f\\n" 2>/dev/null; done | sort -u; }\''
    pick=$(tv --source-command "$src" --input-header "Run Commands" --no-sort --no-preview) || return 0
    [ -n "$pick" ] || return 0
    name=$(printf '%s' "$pick" | sed -E 's/\x1b\[[0-9;]*m//g')
    case "$name" in *"$BACK_PLAIN"*|"← Back") return 0 ;; esac
    name=${name%% *}
    [ -n "$name" ] || return 0
    setsid -f "$name" >/dev/null 2>&1 </dev/null
    sleep 0.15
    exit 0
}

run_killer() {
    # tv fuzzy picker over user-owned processes.
    # Format: "<pid>  <comm>" — first column is pid for extraction.
    local src pick plain pid
    src='{ printf "%s\n" "← Back"; ps -u "'"$USER"'" -o pid=,comm= --sort=-pcpu | awk "{printf \"%-7s %s\n\",\$1,\$2}"; }'
    pick=$(tv --source-command "$src" --input-header "Kill Processes" --no-sort --no-preview) || return 0
    [ -n "$pick" ] || return 0
    plain=$(printf '%s' "$pick" | sed -E 's/\x1b\[[0-9;]*m//g')
    case "$plain" in *"$BACK_PLAIN"*|"← Back") return 0 ;; esac
    pid=$(printf '%s' "$plain" | awk '{print $1}')
    [[ "$pid" =~ ^[0-9]+$ ]] || return 0
    kill -9 "$pid" 2>/dev/null \
        && notify -a killer "killer" "kill -9 $plain" \
        || notify -a killer -u critical "killer" "failed to kill $pid"
    exit 0
}

run_pass() {
    local file="${PASS:-}"
    if [ -z "$file" ] || [ ! -f "$file" ]; then
        notify -u critical "pass" "PASS env var not set or file missing"
        return 1
    fi
    # Parse pass.md: entries are lines ending with "\_"; password is the
    # next non-empty line after the entry marker.
    local entries_raw src pick plain password
    entries_raw=$(grep -E '\\_$' "$file" | sed -E 's/\\_$//')
    if [ -z "$entries_raw" ]; then
        notify -u critical "pass" "no entries in $file"
        return 1
    fi
    # tv fuzzy picker.
    src='{ printf "%s\n" "← Back"; printf "%s\n" "'"$(printf '%s' "$entries_raw" | sed 's/\x27/\x27\\\x27\x27/g')"'"; }'
    pick=$(tv --source-command "$src" --input-header "Passwords" --no-sort --no-preview) || return 0
    [ -n "$pick" ] || return 0
    plain=$(printf '%s' "$pick" | sed -E 's/\x1b\[[0-9;]*m//g')
    case "$plain" in *"$BACK_PLAIN"*|"← Back") return 0 ;; esac
    pick="$plain"
    # Locate the entry then grab the following non-empty line.
    password=$(awk -v key="${pick}\\\\_" '
        $0 == key { found=1; next }
        found && NF { print; exit }
    ' "$file")
    if [ -z "$password" ]; then
        notify -u critical "pass" "no password found for $pick"
        return 1
    fi
    # wl-copy forks to become the Wayland selection owner; when this script
    # exits, kitty-lister closes and SIGHUPs the process group, killing the
    # selection owner before any consumer can paste (no clipboard manager
    # is running to persist it). setsid -f detaches wl-copy into its own
    # session so it survives the terminal teardown.
    #
    # Do NOT use --paste-once: clipboard probes from other clients can
    # consume it before the user actually pastes. The 45s explicit clear
    # below is the lifetime control.
    printf '%s' "$password" | setsid -f wl-copy >/dev/null 2>&1
    notify "pass" "copied ${pick}; clears in 45s"
    ( sleep 45 && setsid -f wl-copy --clear >/dev/null 2>&1 ) >/dev/null 2>&1 &
    disown 2>/dev/null || true
    exit 0
}

# --- live list engine ----------------------------------------------------------
#
# A screen is a build function that fills the row table with live_add, and an
# act function that runs on the row under the cursor. live_list owns the
# cursor, the redraw and the keys. Its ll_* locals are read by the build / act
# / key functions it calls (bash dynamic scope): ll_cur is the cursor row.

L_ID=()
L_STATE=()
L_HOT=()
L_TEXT=()
L_AUX=()
L_COL=()
L_NOTE=''
L_MSG=''

LL_RESET=$'\e[0m'
LL_BOLD=$'\e[1m'
LL_EOL=$'\e[K'
LL_DIM=$'\e[38;2;'$(hex_to_rgb "#4a5357")m

trap 'printf "\e[?25h\e[0m"' EXIT

# live_add <id> <state> <hot 0|1> <text> [aux] [hex colour]
#   id     what the cursor is restored by after a refresh
#   state  short tag shown as [state]; empty for none
#   hot    1 paints the row in the screen's colour (connected, mounted)
#   aux    free slot for the act function (a device name, …)
#   colour overrides the row colour (the Functions screen uses it)
live_add() {
    L_ID+=("$1")
    L_STATE+=("$2")
    L_HOT+=("$3")
    L_TEXT+=("$4")
    L_AUX+=("${5:-}")
    L_COL+=("${6:-}")
}

# Rebuild the table and put the cursor back on the row it was on (by id), so a
# row appearing or vanishing never moves it onto a different one.
live_rebuild() {
    local i
    L_ID=()
    L_STATE=()
    L_HOT=()
    L_TEXT=()
    L_AUX=()
    L_COL=()
    L_NOTE=''
    "$ll_build"
    for i in "${!L_ID[@]}"; do
        if [ "${L_ID[$i]}" = "$ll_id" ]; then
            ll_cur=$i
            break
        fi
    done
    [ "$ll_cur" -lt "${#L_ID[@]}" ] || ll_cur=$((${#L_ID[@]} - 1))
    [ "$ll_cur" -ge 0 ] || ll_cur=0
}

live_draw() {
    local rows='' cols='' n=${#L_ID[@]} i w=0 tag line fg view end out pos=''
    read -r rows cols < <(stty size 2>/dev/null) || true
    rows=${rows:-24}
    cols=${cols:-80}
    view=$((rows - 6))
    [ "$view" -ge 1 ] || view=1
    [ "$ll_cur" -ge "$ll_top" ] || ll_top=$ll_cur
    [ "$ll_cur" -lt $((ll_top + view)) ] || ll_top=$((ll_cur - view + 1))
    end=$((ll_top + view))
    [ "$end" -le "$n" ] || end=$n

    for i in "${!L_STATE[@]}"; do
        [ "${#L_STATE[$i]}" -le "$w" ] || w=${#L_STATE[$i]}
    done

    out=$'\e[H'"  ${LL_BOLD}${ll_fg}${ll_title}${LL_RESET}  ${LL_DIM}${L_NOTE}${LL_RESET}${LL_EOL}"$'\n'"${LL_EOL}"$'\n'
    if [ "$n" -eq 0 ]; then
        out+="    ${LL_DIM}${ll_empty}${LL_RESET}${LL_EOL}"$'\n'
    fi
    for ((i = ll_top; i < end; i++)); do
        tag=''
        if [ "$w" -gt 0 ]; then
            if [ -n "${L_STATE[$i]}" ]; then
                printf -v tag '%-*s ' $((w + 2)) "[${L_STATE[$i]}]"
            else
                printf -v tag '%*s ' $((w + 2)) ''
            fi
        fi
        line="${tag}${L_TEXT[$i]}"
        if [ "${#line}" -gt $((cols - 6)) ]; then
            line="${line:0:$((cols - 7))}…"
        fi
        fg=''
        if [ -n "${L_COL[$i]}" ]; then
            fg=$'\e[38;2;'$(hex_to_rgb "${L_COL[$i]}")m
        elif [ "${L_HOT[$i]}" = "1" ]; then
            fg=$ll_fg
        fi
        if [ "$i" = "$ll_cur" ]; then
            out+="  ${LL_BOLD}${fg}▸ ${line}${LL_RESET}${LL_EOL}"$'\n'
        else
            out+="  ${fg}  ${line}${LL_RESET}${LL_EOL}"$'\n'
        fi
    done
    if [ "$n" -gt "$view" ]; then
        pos="   $((ll_cur + 1))/$n"
    fi
    out+="${LL_EOL}"$'\n'"  ${LL_DIM}${ll_hint}${pos}${LL_RESET}${LL_EOL}"$'\n'
    out+="  ${ll_fg}${L_MSG}${LL_RESET}${LL_EOL}"$'\n\e[J'
    printf '%s' "$out"
}

# live_say <text> — put a progress line on screen before a slow call.
live_say() {
    L_MSG=$1
    live_draw
}

# live_list <title> <hex colour> <build fn> <act fn> <hint> [key fn] [empty text]
#   key fn  gets every key the engine does not own; returns 0 when it handled
#           the key (the list is then rebuilt), 1 to let it fall through.
live_list() {
    local ll_title=$1 ll_colour=$2 ll_build=$3 ll_act=$4 ll_hint=$5
    local ll_keyfn=${6:-} ll_empty=${7:-nothing here}
    local ll_cur=0 ll_top=0 ll_id='' ll_fg key rest rc n
    ll_fg=$'\e[38;2;'$(hex_to_rgb "$ll_colour")m
    L_MSG=''
    live_rebuild
    printf '\e[?25l\e[2J'
    while :; do
        live_draw
        # A nested screen overwrites the row table, so the id to restore is
        # taken here, while the table is still this screen's own.
        ll_id=${L_ID[$ll_cur]:-}
        n=${#L_ID[@]}
        # The 2 s timeout refreshes without a key: a device that connects, a
        # drive plugged in or a finished scan shows up on its own.
        IFS= read -rsn1 -t 2 key
        rc=$?
        if [ "$rc" -gt 128 ]; then
            live_rebuild
            continue
        fi
        # Any other failure is end of input (the terminal went away).
        [ "$rc" -eq 0 ] || break
        if [ "$key" = $'\e' ]; then
            rest=''
            IFS= read -rsn2 -t 0.05 rest || true
            case "$rest" in
            '[A' | 'OA') key=k ;;
            '[B' | 'OB') key=j ;;
            '[C' | 'OC') key=l ;;
            '[D' | 'OD') key=h ;;
            '') key=q ;;
            *)
                # An unmapped CSI sequence (PgUp is `[5~`): swallow up to its
                # final byte so the tail is not read as a key.
                case "$rest" in
                '['[0-9\;])
                    while IFS= read -rsn1 -t 0.05 rest; do
                        case "$rest" in
                        [0-9\;]) ;;
                        *) break ;;
                        esac
                    done
                    ;;
                esac
                continue
                ;;
            esac
        fi
        case "$key" in
        q | h) break ;;
        j) [ "$n" -eq 0 ] || ll_cur=$(((ll_cur + 1) % n)); continue ;;
        k) [ "$n" -eq 0 ] || ll_cur=$(((ll_cur - 1 + n) % n)); continue ;;
        g) ll_cur=0; continue ;;
        G) [ "$n" -eq 0 ] || ll_cur=$((n - 1)); continue ;;
        esac
        if [ -n "$ll_keyfn" ] && "$ll_keyfn" "$key"; then
            live_rebuild
            continue
        fi
        case "$key" in
        '' | l | ' ')
            [ "$n" -eq 0 ] || "$ll_act"
            live_rebuild
            ;;
        esac
    done
    printf '\e[2J\e[H'
}

# --- wifi ----------------------------------------------------------------------

WIFI_IFACE=''

# Rows from `iwctl get-networks`. iwctl draws the unlit part of the signal
# meter as grey stars; they are turned into dashes before the ANSI is
# stripped, so `***-` reads as three of four.
wifi_build() {
    local conn ssid sec sig text
    L_NOTE="iface $WIFI_IFACE"
    while IFS=$'\x1f' read -r conn ssid sec sig; do
        [ -n "$ssid" ] || continue
        printf -v text '%-34s %-8s %s' "$ssid" "$sec" "$sig"
        if [ "$conn" = "1" ]; then
            live_add "$ssid" connected 1 "$text"
        else
            live_add "$ssid" '' 0 "$text"
        fi
    done < <(sudo -n iwctl station "$WIFI_IFACE" get-networks 2>/dev/null |
        awk -v S=$'\x1f' '
            {
                while (match($0, /\033\[1;90m\*+/)) {
                    g = substr($0, RSTART, RLENGTH)
                    gsub(/\*/, "-", g)
                    $0 = substr($0, 1, RSTART - 1) g substr($0, RSTART + RLENGTH)
                }
                gsub(/\033\[[0-9;]*m/, "")
            }
            /Available networks/ { inblk = 1; next }
            inblk && /^-+$/ { dash++; next }
            inblk && dash >= 2 && NF >= 3 {
                conn = ($0 ~ /^[[:space:]]*>/) ? 1 : 0
                sub(/^[[:space:]]*>?[[:space:]]*/, "")
                ssid = $1
                for (i = 2; i <= NF - 2; i++) ssid = ssid " " $i
                print conn S ssid S $(NF - 1) S $NF
            }')
}

# Connect to the row's network. iwctl is given the terminal: a known network
# connects silently, a new one prompts for its passphrase right here.
wifi_act() {
    local ssid=${L_ID[$ll_cur]}
    printf '\e[?25h\e[2J\e[H'
    echo "Connecting to $ssid …"
    if sudo -n iwctl station "$WIFI_IFACE" connect "$ssid"; then
        L_MSG="connected: $ssid"
    else
        L_MSG="failed: $ssid"
        sleep 1.5
    fi
    printf '\e[?25l\e[2J'
}

wifi_key() {
    case "$1" in
    r)
        sudo -n iwctl station "$WIFI_IFACE" scan >/dev/null 2>&1 || true
        L_MSG='scanning …'
        return 0
        ;;
    esac
    return 1
}

run_wifi() {
    # Wi-Fi via iwd (iwctl). Requires passwordless sudo for iwctl (iwd's dbus
    # ACL restricts non-root); `sudo -n iwctl` is used throughout.
    WIFI_IFACE=$(sudo -n iwctl station list 2>/dev/null |
        sed -E 's/\x1b\[[0-9;]*m//g' |
        awk '/^-+$/{dash++; next} dash>=2 && NF>=1 && $1!="Name"{print $1; exit}')
    if [ -z "$WIFI_IFACE" ]; then
        gum style --border double --padding "1" --foreground "#FFD700" \
            "Wi-Fi unavailable — no iwd station" 2>/dev/null || true
        sleep 2
        return 1
    fi

    # Best-effort rescan. iwd serves its cached scan at once, so the list is
    # on screen immediately and the fresh results arrive with the next refresh.
    sudo -n iwctl station "$WIFI_IFACE" scan >/dev/null 2>&1 || true

    live_list $'\xf3\xb0\x96\xa9  Wi-Fi' "#FFD700" wifi_build wifi_act \
        "j/k move   enter connect   r rescan   q back" wifi_key \
        "no networks yet — scanning …"
}

# --- bluetooth -----------------------------------------------------------------

BLUE_SCAN_PID=''

blue_scanning() {
    [ -n "$BLUE_SCAN_PID" ] && kill -0 "$BLUE_SCAN_PID" 2>/dev/null
}

# Discovery runs in the background for 12 s so newly advertised devices
# accumulate while the list is open; the list never waits on it.
blue_scan_start() {
    [ -z "$BLUE_SCAN_PID" ] || kill "$BLUE_SCAN_PID" 2>/dev/null || true
    (exec bluetoothctl --timeout 12 scan on >/dev/null 2>&1) &
    BLUE_SCAN_PID=$!
}

blue_scan_stop() {
    [ -z "$BLUE_SCAN_PID" ] || kill "$BLUE_SCAN_PID" 2>/dev/null || true
    BLUE_SCAN_PID=''
    bluetoothctl --timeout 1 scan off >/dev/null 2>&1 &
    disown 2>/dev/null || true
}

# Connected first, then paired, then new (unpaired) devices.
blue_build() {
    local connected paired state mac name hot
    if blue_scanning; then
        L_NOTE='scanning for new devices …'
    else
        L_NOTE='r to scan for new devices'
    fi
    connected=$(bluetoothctl devices Connected 2>/dev/null | awk '/^Device /{print $2}')
    paired=$(bluetoothctl devices Paired 2>/dev/null | awk '/^Device /{print $2}')
    while IFS=$'\x1f' read -r state mac name; do
        [ -n "$mac" ] || continue
        hot=0
        [ "$state" != "connected" ] || hot=1
        live_add "$mac" "$state" "$hot" "$mac  $name" "$name"
    done < <(bluetoothctl devices 2>/dev/null |
        awk -v S=$'\x1f' -v cm="$connected" -v pm="$paired" '
            BEGIN {
                nc = split(cm, a, "\n"); for (i = 1; i <= nc; i++) c[a[i]] = 1
                np = split(pm, b, "\n"); for (i = 1; i <= np; i++) p[b[i]] = 1
            }
            /^Device / {
                mac = $2
                name = $0
                sub(/^Device [^ ]+ ?/, "", name)
                if (c[mac]) print 0 S "connected" S mac S name
                else if (p[mac]) print 1 S "paired" S mac S name
                else print 2 S "new" S mac S name
            }' | sort -s -t $'\x1f' -k1,1n | cut -d $'\x1f' -f2-)
}

blue_connected() {
    bluetoothctl info "$1" 2>/dev/null | grep -q "Connected: yes"
}

# connected -> disconnect, paired -> connect, new -> trust + pair + connect.
# bluetoothctl return codes are unreliable, so the outcome is read back from
# `bluetoothctl info`.
blue_act() {
    local mac=${L_ID[$ll_cur]} state=${L_STATE[$ll_cur]} name=${L_AUX[$ll_cur]}
    case "$state" in
    connected)
        live_say "Disconnecting $name …"
        timeout 20 bluetoothctl disconnect "$mac" >/dev/null 2>&1
        if blue_connected "$mac"; then
            L_MSG="disconnect failed: $name"
        else
            L_MSG="disconnected: $name"
        fi
        ;;
    paired)
        live_say "Connecting $name …"
        timeout 25 bluetoothctl connect "$mac" >/dev/null 2>&1
        if blue_connected "$mac"; then
            L_MSG="connected: $name"
        else
            L_MSG="connect failed: $name"
        fi
        ;;
    new)
        # Each one-shot `bluetoothctl <cmd>` returns only when its D-Bus
        # operation resolves, so pairing fully completes before connect runs.
        # Discovery must be running until pairing is done, or BlueZ evicts
        # the not-yet-paired device from its cache.
        blue_scanning || blue_scan_start
        bluetoothctl trust "$mac" >/dev/null 2>&1
        live_say "Pairing $name …"
        timeout 40 bluetoothctl pair "$mac" >/dev/null 2>&1
        sleep 0.5
        live_say "Connecting $name …"
        timeout 25 bluetoothctl connect "$mac" >/dev/null 2>&1
        if blue_connected "$mac"; then
            L_MSG="paired + connected: $name"
        else
            L_MSG="pair / connect failed: $name"
        fi
        ;;
    esac
}

blue_key() {
    case "$1" in
    r)
        blue_scan_start
        L_MSG=''
        return 0
        ;;
    esac
    return 1
}

run_blue() {
    # Service + rfkill preflight.
    if ! systemctl is-active --quiet bluetooth 2>/dev/null; then
        gum style --border double --padding "1" --foreground "#00FFFF" \
            "Bluetooth service is not running" 2>/dev/null || true
        sleep 2
        return 1
    fi
    if rfkill list bluetooth 2>/dev/null | grep -qi 'blocked: yes'; then
        gum style --border double --padding "1" --foreground "#00FFFF" \
            "Bluetooth blocked (rfkill)" 2>/dev/null || true
        sleep 2
        return 1
    fi

    bluetoothctl show 2>/dev/null | grep -q "Powered: yes" ||
        bluetoothctl power on >/dev/null 2>&1 || true

    blue_scan_start
    live_list "Bluetooth" "#00FFFF" blue_build blue_act \
        "j/k move   enter connect / disconnect / pair   r rescan   q back" blue_key \
        "no devices yet — scanning …"
    blue_scan_stop
}

# --- mount ---------------------------------------------------------------------

# Removable filesystems only: hotplug / USB / RM=1 block devices that carry a
# filesystem. Internal system partitions are excluded so a stray key can never
# unmount the root fs.
#
# lsblk -P emits stable KEY="value" pairs so parsing never depends on column
# position. A device counts as removable if it OR its parent disk is
# usb/hotplug/RM — USB SSD enclosures report RM=0 on the partition, so the
# parent disk's TRAN=usb is the reliable signal (PKNAME links the two).
mount_build() {
    local state dev size fst where text hot
    while IFS=$'\x1f' read -r state dev size fst where; do
        [ -n "$dev" ] || continue
        printf -v text '%-14s %-9s %-7s %s' "$dev" "$size" "$fst" "$where"
        hot=0
        [ "$state" != "mounted" ] || hot=1
        live_add "$dev" "$state" "$hot" "$text"
    done < <(lsblk -P -o NAME,PKNAME,SIZE,FSTYPE,LABEL,MOUNTPOINT,TYPE,HOTPLUG,TRAN,RM 2>/dev/null |
        awk -v S=$'\x1f' '
            {
                delete f
                s=$0
                while (match(s, /[A-Z]+="[^"]*"/)) {
                    kv=substr(s, RSTART, RLENGTH)
                    eq=index(kv,"=")
                    f[substr(kv,1,eq-1)]=substr(kv,eq+2,length(kv)-eq-2)
                    s=substr(s, RSTART+RLENGTH)
                }
                NAME[NR]=f["NAME"]; PK[NR]=f["PKNAME"]; SIZE[NR]=f["SIZE"]
                FST[NR]=f["FSTYPE"]; LAB[NR]=f["LABEL"]; MNT[NR]=f["MOUNTPOINT"]
                HP[NR]=f["HOTPLUG"]; TR[NR]=f["TRAN"]; RMV[NR]=f["RM"]
                if (f["TYPE"]=="disk" && (f["TRAN"]=="usb"||f["HOTPLUG"]=="1"||f["RM"]=="1"))
                    diskrm[f["NAME"]]=1
                n=NR
            }
            END {
                for (i=1;i<=n;i++) {
                    if (FST[i]=="") continue   # no filesystem -> nothing to mount
                    rem = (TR[i]=="usb"||HP[i]=="1"||RMV[i]=="1"||diskrm[PK[i]])
                    if (!rem) continue         # internal device -> skip
                    dev="/dev/" NAME[i]
                    if (MNT[i]=="")
                        print "unmounted" S dev S SIZE[i] S FST[i] S (LAB[i]=="" ? "-" : LAB[i])
                    else
                        print "mounted" S dev S SIZE[i] S FST[i] S MNT[i]
                }
            }')
}

# Toggle the row's device.
#   mount:   udisksctl first (no sudo, auto-creates /run/media/$USER/<label>;
#            udisksd is D-Bus-activated even when the unit reads "inactive"),
#            then `sudo -n mount` into an auto-made mountpoint.
#   unmount: every mountpoint of the device, holders stopped first.
mount_act() {
    local dev=${L_ID[$ll_cur]} state=${L_STATE[$ll_cur]}
    case "$state" in
    unmounted)
        local out mp label
        live_say "Mounting $dev …"
        if out=$(udisksctl mount -b "$dev" 2>&1); then
            L_MSG=${out:-mounted $dev}
        else
            label=$(lsblk -rno LABEL "$dev" 2>/dev/null)
            [ -n "$label" ] || label=$(basename "$dev")
            mp="/run/media/$USER/$label"
            if sudo -n mkdir -p "$mp" 2>/dev/null && sudo -n mount "$dev" "$mp" 2>/dev/null; then
                L_MSG="mounted $dev -> $mp"
            else
                L_MSG="mount failed: $dev"
            fi
        fi
        ;;
    mounted)
        # One device (e.g. a btrfs /dev/sda1) can carry MANY mountpoints
        # (subvols). Unmount ALL of them, not just by-device, and stop known
        # holders first so umount isn't EBUSY.
        local -a targets
        local t still note=''
        live_say "Unmounting $dev …"
        mapfile -t targets < <(findmnt -rno TARGET "$dev" 2>/dev/null)
        [ "${#targets[@]}" -gt 0 ] || targets=("$dev")

        # ollama anchors HOME/OLLAMA_MODELS/cwd at /mnt/ollama-models and
        # pins that subvol — stop it before unmounting.
        for t in "${targets[@]}"; do
            if [ "$t" = "/mnt/ollama-models" ] && systemctl is-active --quiet ollama 2>/dev/null; then
                sudo -n systemctl stop ollama 2>/dev/null && note=' (stopped ollama)'
                break
            fi
        done

        if [ "${#targets[@]}" -eq 1 ] && udisksctl unmount -b "$dev" >/dev/null 2>&1; then
            L_MSG="unmounted $dev$note"
        else
            for t in "${targets[@]}"; do
                sudo -n umount "$t" 2>/dev/null || true
            done
            still=$(findmnt -rno TARGET "$dev" 2>/dev/null | paste -sd' ')
            if [ -z "$still" ]; then
                L_MSG="unmounted $dev (${#targets[@]} mount(s))$note"
            else
                L_MSG="still busy: $still"
            fi
        fi
        ;;
    esac
}

run_mount() {
    live_list $'\xf3\xb0\x8b\x8a  Mount' "#FFA500" mount_build mount_act \
        "j/k move   enter mount / unmount   q back" '' \
        "no removable devices — plug one in"
}

# --- Functions screen ------------------------------------------------------------

# open_lister <name> — run one lister. The tv pickers get the cursor back for
# their own prompt; every lister returns here on Back / Esc / q.
open_lister() {
    case "$1" in
    run | killer | pass)
        printf '\e[?25h'
        case "$1" in
        run) run_dmenu ;;
        killer) run_killer ;;
        pass) run_pass ;;
        esac
        ;;
    wifi) run_wifi ;;
    blue) run_blue ;;
    mount) run_mount ;;
    *) return 1 ;;
    esac
    printf '\e[?25l\e[2J'
}

top_build() {
    live_add run '' 0 "r   run      launch a program" '' "#00FF00"
    live_add killer '' 0 "x   killer   kill a process" '' "#FF3030"
    live_add pass '' 0 "p   pass     copy a password" '' "#FF00FF"
    live_add wifi '' 0 "w   wifi     join a network" '' "#FFD700"
    live_add blue '' 0 "b   blue     bluetooth devices" '' "#00FFFF"
    live_add mount '' 0 "m   mount    removable drives" '' "#FFA500"
}

top_act() {
    open_lister "${L_ID[$ll_cur]}" || true
    L_MSG=''
}

# A letter opens its lister without moving to it first.
top_key() {
    case "$1" in
    r) ll_cur=0 ;;
    x) ll_cur=1 ;;
    p) ll_cur=2 ;;
    w) ll_cur=3 ;;
    b) ll_cur=4 ;;
    m) ll_cur=5 ;;
    *) return 1 ;;
    esac
    ll_id=${L_ID[$ll_cur]}
    top_act
    return 0
}

# Direct mode: `lister.sh <function>` jumps straight to a single lister and
# exits when it is left, bypassing the Functions screen. Used by dedicated
# keybinds (e.g. $mod Shift+m -> mount) and by audio-menu (`lister.sh blue`).
if [ "${1:-}" != "" ]; then
    unset_gum
    open_lister "$1" || notify -u critical "lister" "unknown function: $1"
    exit 0
fi

unset_gum
live_list "Functions" "#0088AA" top_build top_act \
    "j/k move   enter open   r x p w b m jump   q quit" top_key
exit 0
