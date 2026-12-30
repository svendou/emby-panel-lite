#!/bin/sh
set -eu

REPO="${REPO:-svendou/emby-panel-lite}"
APP_NAME="relay-desk"
INSTALL_DIR="${INSTALL_DIR:-/opt/emby-panel-lite}"
DATA_DIR="${DATA_DIR:-$INSTALL_DIR/data}"
CONFIG_DIR="${CONFIG_DIR:-/etc/relay-desk}"
ENV_FILE="$CONFIG_DIR/relay-desk.env"
BINARY="$INSTALL_DIR/$APP_NAME"
PREVIOUS="$INSTALL_DIR/$APP_NAME.previous"
SERVICE_FILE="/etc/systemd/system/$APP_NAME.service"
PANEL_PORT_DEFAULT="58442"
PROXY_PORT_DEFAULT="58443"

say() { printf '%s\n' "[relay-desk] $*"; }
die() { printf '%s\n' "[relay-desk] error: $*" >&2; exit 1; }
require_root() { [ "$(id -u)" -eq 0 ] || die "请使用 root 运行"; }
require_command() { command -v "$1" >/dev/null 2>&1 || die "缺少命令: $1"; }
load_config() { [ -f "$ENV_FILE" ] && . "$ENV_FILE" || true; PANEL_PORT="${PANEL_PORT:-$PANEL_PORT_DEFAULT}"; PROXY_PORT="${PROXY_PORT:-$PROXY_PORT_DEFAULT}"; PUBLIC_HOST="${PUBLIC_HOST:-$(hostname -I 2>/dev/null | awk '{print $1}') }"; PUBLIC_HOST="$(printf '%s' "$PUBLIC_HOST" | awk '{print $1}')"; PUBLIC_HOST="${PUBLIC_HOST:-127.0.0.1}"; PUBLIC_BASE_URL="${PUBLIC_BASE_URL:-http://$PUBLIC_HOST:$PROXY_PORT}"; PANEL_USER="${PANEL_USER:-admin}"; }
release_base() { printf 'https://github.com/%s/releases/latest/download' "$REPO"; }

write_config() {
  mkdir -p "$CONFIG_DIR"
  if [ -f "$ENV_FILE" ]; then load_config; else
    PANEL_USER="${PANEL_USER:-admin}"
    PANEL_PASSWORD="${PANEL_PASSWORD:-$(od -An -N18 -tx1 /dev/urandom | tr -d ' \n')}"
    PUBLIC_HOST="${PUBLIC_HOST:-$(hostname -I 2>/dev/null | awk '{print $1}') }"; PUBLIC_HOST="$(printf '%s' "$PUBLIC_HOST" | awk '{print $1}')"; PUBLIC_HOST="${PUBLIC_HOST:-127.0.0.1}"
    PANEL_PORT="${PANEL_PORT:-$PANEL_PORT_DEFAULT}"; PROXY_PORT="${PROXY_PORT:-$PROXY_PORT_DEFAULT}"
    PUBLIC_BASE_URL="${PUBLIC_BASE_URL:-http://$PUBLIC_HOST:$PROXY_PORT}"
    umask 077
    cat > "$ENV_FILE" <<EOF
PANEL_USER=$PANEL_USER
PANEL_PASSWORD=$PANEL_PASSWORD
PANEL_PORT=$PANEL_PORT
PROXY_PORT=$PROXY_PORT
PUBLIC_HOST=$PUBLIC_HOST
PUBLIC_BASE_URL=$PUBLIC_BASE_URL
EOF
  fi
  chmod 0600 "$ENV_FILE"
  load_config
}

asset_name() {
  case "$(uname -m)" in
    x86_64|amd64) printf 'relay-desk-linux-amd64' ;;
    aarch64|arm64) printf 'relay-desk-linux-arm64' ;;
    *) die "不支持的 CPU 架构: $(uname -m)" ;;
  esac
}

download_binary() {
  require_command curl; require_command mktemp; require_command sha256sum
  asset="$(asset_name)"; tmp="$(mktemp)"; sum="$(mktemp)"
  trap 'rm -f "$tmp" "$sum"' EXIT INT TERM
  say "下载 Release 二进制: $asset"
  curl -fL --retry 3 --connect-timeout 15 "$(release_base)/$asset" -o "$tmp"
  curl -fL --retry 3 --connect-timeout 15 "$(release_base)/$asset.sha256" -o "$sum"
  expected="$(awk '{print $1}' "$sum")"; actual="$(sha256sum "$tmp" | awk '{print $1}')"
  [ -n "$expected" ] && [ "$expected" = "$actual" ] || die "SHA256 校验失败"
  chmod 0755 "$tmp"; mkdir -p "$INSTALL_DIR"
  [ -f "$BINARY" ] && cp -p "$BINARY" "$PREVIOUS" || true
  mv "$tmp" "$BINARY"
  trap - EXIT INT TERM; rm -f "$sum"
}

write_service() {
  load_config; mkdir -p "$DATA_DIR" "$INSTALL_DIR"
  cat > "$SERVICE_FILE" <<EOF
[Unit]
Description=Emby Panel Lite Emby node panel
After=network.target

[Service]
Type=simple
WorkingDirectory=$INSTALL_DIR
EnvironmentFile=$ENV_FILE
Environment=DATA_DIR=$DATA_DIR
Environment=LISTEN_ADDR=0.0.0.0:$PANEL_PORT
Environment=PROXY_ADDR=0.0.0.0:$PROXY_PORT
Environment=PUBLIC_BASE_URL=$PUBLIC_BASE_URL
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
  chmod 0644 "$SERVICE_FILE"; systemctl daemon-reload
}

install_or_update() {
  require_root; require_command systemctl; write_config; initial_panel_user="${PANEL_USER:-}"; initial_panel_password="${PANEL_PASSWORD:-}"; download_binary; write_service
  systemctl enable "$APP_NAME.service" >/dev/null
  if ! systemctl restart "$APP_NAME.service" 2>/dev/null; then
    [ -f "$PREVIOUS" ] && cp -p "$PREVIOUS" "$BINARY" && systemctl restart "$APP_NAME.service" || true
  fi
  sleep 1
  systemctl is-active --quiet "$APP_NAME.service" || { systemctl status "$APP_NAME.service" --no-pager; die "服务启动失败，旧版本已尝试回滚"; }
  if [ -n "$initial_panel_password" ]; then
    sed -i '/^PANEL_USER=/d;/^PANEL_PASSWORD=/d' "$ENV_FILE"
    say "管理账号已保存到 SQLite"
    say "初始登录账号: $initial_panel_user"
    say "初始登录密码: $initial_panel_password"
    say "登录后可在面板设置中修改账号和密码"
  fi
  say "服务已运行"
  say "管理面板: http://$PUBLIC_HOST:$PANEL_PORT"
  say "公共代理: $PUBLIC_BASE_URL"
  say "账号和密码保存在 SQLite，面板设置中可以修改"
}

start_service() { require_root; systemctl start "$APP_NAME.service"; say "已启动"; }
stop_service() { require_root; systemctl stop "$APP_NAME.service"; say "已停止"; }
restart_service() { require_root; systemctl restart "$APP_NAME.service"; say "已重启"; }
status_service() { systemctl status "$APP_NAME.service" --no-pager; }
logs_service() { journalctl -u "$APP_NAME.service" -n "${LINES:-100}" -f; }
reset_account() {
  require_root; require_command systemctl
  new_user="${1:-${PANEL_USER:-admin}}"
  new_password="${2:-$(od -An -N18 -tx1 /dev/urandom | tr -d ' \n')}"
  dropin_dir="/run/systemd/system/$APP_NAME.service.d"
  mkdir -p "$dropin_dir"
  cat > "$dropin_dir/reset-account.conf" <<EOF
[Service]
Environment=PANEL_RESET_USER=$new_user
Environment=PANEL_RESET_PASSWORD=$new_password
EOF
  chmod 0600 "$dropin_dir/reset-account.conf"
  systemctl daemon-reload
  systemctl restart "$APP_NAME.service"
  rm -f "$dropin_dir/reset-account.conf"
  systemctl daemon-reload
  systemctl restart "$APP_NAME.service"
  systemctl is-active --quiet "$APP_NAME.service" || die "服务重启失败"
  say "管理账号已重置"
  say "账号: $new_user"
  say "密码: $new_password"
}

backup_data() { require_root; mkdir -p "$INSTALL_DIR/backups"; stamp="$(date +%Y%m%d-%H%M%S)"; out="$INSTALL_DIR/backups/relay-desk-$stamp.tar.gz"; tar -czf "$out" -C "$INSTALL_DIR" data; say "备份已创建: $out"; }
restore_data() { require_root; archive="${1:-}"; [ -f "$archive" ] || die "用法: restore /path/to/backup.tar.gz"; systemctl stop "$APP_NAME.service" 2>/dev/null || true; backup_data; tar -xzf "$archive" -C "$INSTALL_DIR"; systemctl start "$APP_NAME.service"; say "数据已恢复"; }

uninstall_service() {
  require_root; purge=0; [ "${1:-}" = "--purge" ] && purge=1
  if [ "$purge" -eq 1 ]; then printf '这会删除服务、程序、配置和 SQLite 数据。输入 DELETE 确认: '; read answer; [ "$answer" = "DELETE" ] || die "已取消"; fi
  systemctl disable --now "$APP_NAME.service" 2>/dev/null || true; rm -f "$SERVICE_FILE"; systemctl daemon-reload
  if [ "$purge" -eq 1 ]; then rm -rf "$INSTALL_DIR" "$CONFIG_DIR"; else rm -f "$BINARY" "$PREVIOUS"; say "SQLite 数据仍保留在 $DATA_DIR"; fi
  say "已卸载服务和程序"
}

usage() { cat <<EOF
用法: $0 <命令>
  install             下载校验后的 Release 二进制并安装/更新服务
  update              下载校验后的 Release 二进制并重启，失败自动回滚
  start|stop|restart  启停服务
  status              查看服务状态
  logs                查看并跟踪日志
  backup              备份 SQLite 数据
  restore <文件>      停服并恢复 SQLite 备份
  reset-account [账号] 重置管理账号并生成新密码
  uninstall           卸载服务和程序，保留数据
  uninstall --purge   删除服务、程序、配置和数据

首次安装可指定: PUBLIC_HOST=117.72.32.123 PANEL_PORT=58442 PROXY_PORT=58443 $0 install
EOF
}

interactive_menu() {
  while :; do
    printf '\nEmby Panel Lite 管理菜单\n'
    printf '1) 安装或更新\n'
    printf '2) 启动服务\n'
    printf '3) 停止服务\n'
    printf '4) 重启服务\n'
    printf '5) 查看状态\n'
    printf '6) 查看日志\n'
    printf '7) 备份 SQLite\n'
    printf '8) 恢复 SQLite\n'
    printf '9) 重置管理账号\n'
    printf '10) 卸载并保留数据\n'
    printf '11) 卸载并删除全部数据\n'
    printf '0) 退出\n'
    printf '请选择: '
    read choice
    case "$choice" in
      1) install_or_update || say '操作失败' ;;
      2) start_service || say '操作失败' ;;
      3) stop_service || say '操作失败' ;;
      4) restart_service || say '操作失败' ;;
      5) status_service || say '操作失败' ;;
      6) logs_service || say '操作失败' ;;
      7) backup_data || say '操作失败' ;;
      8) printf '备份文件路径: '; read archive; restore_data "$archive" || say '操作失败' ;;
      9) reset_account || say '操作失败' ;;
      10) uninstall_service || say '操作失败' ;;
      11) uninstall_service --purge || say '操作失败' ;;
      0) return 0 ;;
      *) say '无效选项' ;;
    esac
  done
}

load_config
case "${1:-menu}" in
  install|update) install_or_update ;;
  start) start_service ;;
  stop) stop_service ;;
  restart) restart_service ;;
  status) status_service ;;
  logs) logs_service ;;
  backup) backup_data ;;
  restore) restore_data "${2:-}" ;;
  reset-account) reset_account "${2:-}" "${3:-}" ;;
  uninstall) uninstall_service "${2:-}" ;;
  menu) interactive_menu ;;
  help|-h|--help) usage ;;
  *) die "未知命令: $1" ;;
esac
