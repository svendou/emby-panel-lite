#!/usr/bin/env bash
set -eu
exec bash "$(dirname "$0")/emby-panel-lite.sh" install "$@"
