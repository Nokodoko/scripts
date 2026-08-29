#!/bin/zsh

ns=notify-send
$ns "Wallpaper"

 # Directory containing images
 DIR="~/Pictures/"

 # Function to preview images using kitty's icat kitten
 preview() {
   local file="$1"
   kitten icat "$file"
 }

 # Use fzf to select an image with preview
 # selected_file=$(fd . -e png ~/Pictures | fzf --preview 'kitten icat {}')
 # leader_wall launches this in a real kitty window, so use kitty's native graphics
 # protocol for a pixel-accurate preview. ${FZF_PREVIEW_*} are expanded by fzf's
 # own preview shell (keep them single-quoted). If ever run without kitty graphics
 # (e.g. inside zellij/tmux, which drop the protocol), fall back to chafa symbols.
 if [[ "$TERM" == *kitty* && -z "$ZELLIJ" && -z "$TMUX" ]]; then
   preview='kitten icat --clear --transfer-mode=memory --stdin=no --place=${FZF_PREVIEW_COLUMNS}x${FZF_PREVIEW_LINES}@0x0 {}'
 else
   preview='chafa -f symbols -c full --size ${FZF_PREVIEW_COLUMNS}x${FZF_PREVIEW_LINES} {}'
 fi
 selected_file=$(fd . -e png -e jpg -d1 ~/Pictures | fzf --preview "$preview")

 # Set the selected image as the background using feh
 if [[ -n "$selected_file" ]]; then
   feh --bg-fill "$selected_file"
 else
   echo "No file selected."
 fi
