#!/usr/bin/env bash
set -euo pipefail
PROJECT_DIR=${PROJECT_DIR:-/opt/emby-panel-lite}
if [ ! -x relay-desk ]; then
  echo "找不到 relay-desk 二进制，请先在构建机执行 go build。" >&2
  exit 1
fi
install -d -m 0755 "$PROJECT_DIR" "$PROJECT_DIR/data"
install -m 0755 relay-desk "$PROJECT_DIR/relay-desk"
install -m 0644 deploy/relay-desk.service /etc/systemd/system/relay-desk.service
systemctl daemon-reload
systemctl enable --now relay-desk.service
systemctl --no-pager --full status relay-desk.service
