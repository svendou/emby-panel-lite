#!/bin/sh
set -eu

REPO="${REPO:-svendou/emby-panel-lite}"
APP_NAME="relay-desk"
INSTALL_DIR="${INSTALL_DIR:-/opt/emby-panel-lite}"
DATA_DIR="${DATA_DIR:-$INSTALL_DIR/data}"
BINARY="$INSTALL_DIR/$APP_NAME"
SERVICE_FILE="/etc/systemd/system/$APP_NAME.service"
ASSET="relay-desk-linux-amd64"
PANEL_PORT="${PANEL_PORT:-58442}"
PROXY_PORT="${PROXY_PORT:-58443}"
PUBLIC_HOST="${PUBLIC_HOST:-}"
PUBLIC_BASE_URL="${PUBLIC_BASE_URL:-}"

say() { printf '%s\n' "[relay-desk] $*"; }
die() { printf '%s\n' "[relay-desk] error: $*" >&2; exit 1; }
require_root() { [ "$(id -u)" -eq 0 ] || die "请使用 root 运行"; }
require_command() { command -v "$1" >/dev/null 2>&1 || die "缺少命令: $1"; }

resolve_public_url() {
  if [ -n "$PUBLIC_BASE_URL" ]; then printf '%s' "$PUBLIC_BASE_URL"; return; fi
  if [ -z "$PUBLIC_HOST" ]; then PUBLIC_HOST="$(hostname -I 2>/dev/null | awk '{print $1}')"; fi
  [ -n "$PUBLIC_HOST" ] || PUBLIC_HOST="127.0.0.1"
  printf 'http://%s:%s' "$PUBLIC_HOST" "$PROXY_PORT"
}

release_url() { printf 'https://github.com/%s/releases/latest/download/%s' "$REPO" "$ASSET"; }

download_binary() {
  require_command curl
  require_command mktemp
  tmp="$(mktemp)"
  trap 'rm -f "$tmp"' EXIT INT TERM
  say "下载最新二进制: $(release_url)"
  curl -fL --retry 3 --connect-timeout 15 "$(release_url)" -o "$tmp" || die "下载失败，请确认 GitHub Release 已发布"
  [ -s "$tmp" ] || die "下载文件为空"
  chmod 0755 "$tmp"
  mkdir -p "$INSTALL_DIR"
  mv "$tmp" "$BINARY"
  trap - EXIT INT TERM
}

write_service() {
  mkdir -p "$DATA_DIR"
  cat > "$SERVICE_FILE" <<EOF
[Unit]
Description=Relay Desk Emby node panel
After=network.target

[Service]
Type=simple
WorkingDirectory=$INSTALL_DIR
Environment=DATA_DIR=$DATA_DIR
Environment=LISTEN_ADDR=0.0.0.0:$PANEL_PORT
Environment=PROXY_ADDR=0.0.0.0:$PROXY_PORT
Environment=PUBLIC_BASE_URL=$(resolve_public_url)
ExecStart=$BINARY
Restart=on-failure
RestartSec=3
NoNewPrivileges=true
PrivateTmp=true
ProtectSystem=strict
ProtectHome=true
ReadWritePaths=$DATA_DIR

[Install]
WantedBy=multi-user.target
EOF
  chmod 0644 "$SERVICE_FILE"
  systemctl daemon-reload
}

install_or_update() {
  require_root
  require_command systemctl
  download_binary
  write_service
  systemctl enable "$APP_NAME.service" >/dev/null
  systemctl restart "$APP_NAME.service" 2>/dev/null || systemctl start "$APP_NAME.service"
  sleep 1
  systemctl is-active --quiet "$APP_NAME.service" || { systemctl status "$APP_NAME.service" --no-pager; die "服务启动失败"; }
  say "服务已运行"
  say "管理面板: http://$(resolve_public_url | sed "s/:$PROXY_PORT$/:$PANEL_PORT/")"
  say "公共代理: $(resolve_public_url)"
}

start_service() { require_root; systemctl start "$APP_NAME.service"; say "已启动"; }
stop_service() { require_root; systemctl stop "$APP_NAME.service"; say "已停止"; }
restart_service() { require_root; systemctl restart "$APP_NAME.service"; say "已重启"; }
status_service() { systemctl status "$APP_NAME.service" --no-pager; }
logs_service() { journalctl -u "$APP_NAME.service" -n "${LINES:-100}" -f; }

backup_data() {
  require_root
  mkdir -p "$INSTALL_DIR/backups"
  stamp="$(date +%Y%m%d-%H%M%S)"
  out="$INSTALL_DIR/backups/relay-desk-$stamp.tar.gz"
  tar -czf "$out" -C "$INSTALL_DIR" data
  say "备份已创建: $out"
}

uninstall_service() {
  require_root
  purge=0
  [ "${1:-}" = "--purge" ] && purge=1
  if [ "$purge" -eq 1 ]; then
    printf '这会删除服务、程序和 SQLite 数据。输入 DELETE 确认: '
    read answer
    [ "$answer" = "DELETE" ] || die "已取消"
  fi
  systemctl disable --now "$APP_NAME.service" 2>/dev/null || true
  rm -f "$SERVICE_FILE"
  systemctl daemon-reload
  if [ "$purge" -eq 1 ]; then rm -rf "$INSTALL_DIR"; else rm -f "$BINARY"; fi
  say "已卸载服务和程序"
  [ "$purge" -eq 0 ] && say "SQLite 数据仍保留在 $DATA_DIR，可使用 uninstall --purge 一并删除"
}

usage() {
  cat <<EOF
用法: $0 <命令>

命令:
  install             下载最新 Release 二进制并安装/更新服务
  update              下载最新 Release 二进制并重启服务
  start               启动服务
  stop                停止服务
  restart             重启服务
  status              查看服务状态
  logs                查看最近日志并持续跟踪
  backup              备份 SQLite 数据
  uninstall           卸载服务和程序，保留数据
  uninstall --purge   卸载并删除程序、配置和 SQLite 数据

可选环境变量:
  PUBLIC_HOST=117.72.32.123 PANEL_PORT=58442 PROXY_PORT=58443 $0 install
  PUBLIC_BASE_URL=http://example:58443 $0 install
EOF
}

command_name="${1:-help}"
case "$command_name" in
  install|update) install_or_update ;;
  start) start_service ;;
  stop) stop_service ;;
  restart) restart_service ;;
  status) status_service ;;
  logs) logs_service ;;
  backup) backup_data ;;
  uninstall) uninstall_service "${2:-}" ;;
  help|-h|--help) usage ;;
  *) die "未知命令: $command_name" ;;
esac

