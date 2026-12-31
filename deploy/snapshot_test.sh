#!/usr/bin/env bash
# Unit test. Load only backup functions, with no systemd or installed binary.
set -eu
INSTALL_DIR=$(mktemp -d)
DATA_DIR=$INSTALL_DIR/data
APP_NAME=fixture
mkdir "$DATA_DIR"
BINARY=fake_binary
fixture="$DATA_DIR/emby-panel.db"
source <(sed -n '/^snapshot_supported()/,/^uninstall_service()/p' "$(dirname "$0")/emby-panel-lite.sh" | sed '$d')
timeout() { shift; "$@"; }
require_root() { true; }
say() { echo "$*"; }
stop_service() { true; }
start_service() { [[ $fail == no ]] || grep -q replacement "$fixture"; }
systemctl() { [[ $1 == is-active ]]; }
fake_binary() {
  if [[ $1 == --version ]]; then echo v0.10.0; return; fi
  [[ $1 == --snapshot ]] || return 1
  cat "$DATA_DIR/emby-panel.db" > "$2"
}
echo original > "$fixture"
echo ignored > "$DATA_DIR/other-file"
backup_data
archives=("$INSTALL_DIR"/backups/*.tar.gz)
archive=${archives[0]}
[[ $(tar -tzf "$archive") == data/emby-panel.db ]]
[[ $(stat -c %a "$archive") == 600 ]]
echo replacement > "$fixture"
fail=yes
if restore_data "$archive"; then exit 1; fi
grep -q replacement "$fixture"
fail=no
restore_data "$archive"
grep -q original "$fixture"
[[ -z $(find "$DATA_DIR" -mindepth 1 -name '.*') ]]
cleanup_snapshot "$INSTALL_DIR/backups"
cleanup_snapshot "$INSTALL_DIR"
echo 'Restore tests passed'
