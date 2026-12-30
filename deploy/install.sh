#!/usr/bin/env bash
set -eu
exec bash "$(dirname "$0")/relay-desk.sh" install "$@"
