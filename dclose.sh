#!/bin/bash

dunstctl close-all
command -v icarus >/dev/null 2>&1 && icarus notify clear &
