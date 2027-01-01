#!/usr/bin/env bash
set -eu

REPO="${REPO:-svendou/emby-panel-lite}"
APP_NAME="emby-panel-lite"
INSTALL_DIR="${INSTALL_DIR:-/opt/emby-panel-lite}"
DATA_DIR="${DATA_DIR:-$INSTALL_DIR/data}"
CONFIG_DIR="${CONFIG_DIR:-/etc/emby-panel-lite}"
ENV_FILE="$CONFIG_DIR/emby-panel-lite.env"
BINARY="$INSTALL_DIR/$APP_NAME"
PREVIOUS="$INSTALL_DIR/$APP_NAME.previous"
SERVICE_FILE="/etc/systemd/system/$APP_NAME.service"
GATEWAY=emby-panel-lite-gateway
UNIT_DIR=/etc/systemd/system
PANEL_PORT_DEFAULT="58442"
PROXY_PORT_DEFAULT="58443"

say() { printf '%s\n' "[Emby Panel Lite] $*"; }
die() { printf '%s\n' "[Emby Panel Lite] error: $*" >&2; exit 1; }
require_root() { [ "$(id -u)" -eq 0 ] || die "请使用 root 运行"; }
require_command() { command -v "$1" >/dev/null 2>&1 || die "缺少命令: $1"; }
load_config() {
  if [ -f "$ENV_FILE" ]; then . "$ENV_FILE" || return 1; fi
  PANEL_USER="${PANEL_USER:-admin}"
  PANEL_PORT="${PANEL_PORT:-$PANEL_PORT_DEFAULT}"
  PROXY_PORT="${PROXY_PORT:-$PROXY_PORT_DEFAULT}"
  PUBLIC_HOST="${PUBLIC_HOST:-$(hostname -I 2>/dev/null | awk '{print $1}')}"
  PUBLIC_HOST="${PUBLIC_HOST:-127.0.0.1}"
  PUBLIC_BASE_URL="${PUBLIC_BASE_URL:-http://$PUBLIC_HOST:$PROXY_PORT}"
}
release_base() { printf 'https://github.com/%s/releases/latest/download' "$REPO"; }

write_config() {
  mkdir -p "$CONFIG_DIR"
  load_config || return 1
  if [ ! -f "$ENV_FILE" ]; then
    PANEL_PASSWORD="${PANEL_PASSWORD:-12345}"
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
    x86_64|amd64) printf 'emby-panel-lite-linux-amd64' ;;
    aarch64|arm64) printf 'emby-panel-lite-linux-arm64' ;;
    *) die "不支持的 CPU 架构: $(uname -m)" ;;
  esac
}

download_binary() {
  require_command curl; require_command mktemp; require_command sha256sum
  mkdir -p "$INSTALL_DIR"
  asset="$(asset_name)"; tmp="$(mktemp "$INSTALL_DIR/.emby-panel-lite.XXXXXX")"; sum="$(mktemp)"
  trap 'rm -f "$tmp" "$sum"' EXIT INT TERM
  say "下载 Release 二进制: $asset"
  curl -fL --retry 3 --connect-timeout 15 "$(release_base)/$asset" -o "$tmp" || die "下载二进制失败"
  curl -fL --retry 3 --connect-timeout 15 "$(release_base)/$asset.sha256" -o "$sum" || die "下载校验文件失败"
  expected="$(awk '{print $1}' "$sum")"; actual="$(sha256sum "$tmp" | awk '{print $1}')"
  [ -n "$expected" ] && [ "$expected" = "$actual" ] || die "SHA256 校验失败"
  chmod 0755 "$tmp"
  if [ -f "$BINARY" ]; then cp -p "$BINARY" "$PREVIOUS" || die "无法保存旧版本"; fi
  mv "$tmp" "$BINARY" || die "安装二进制失败"
  trap - EXIT INT TERM; rm -f "$sum"
}

write_gateway_units() {
  cat > "$UNIT_DIR/$GATEWAY.socket" <<EOF
[Unit]
Description=Emby Panel Lite local gateway control

[Socket]
ListenStream=/run/$GATEWAY.sock
SocketMode=0600
Accept=yes
RemoveOnStop=yes

[Install]
WantedBy=sockets.target
EOF
  cat > "$UNIT_DIR/$GATEWAY@.service" <<EOF
[Unit]
Description=Emby Panel Lite gateway request

[Service]
Environment=PANEL_PORT=$PANEL_PORT
Environment=PROXY_PORT=$PROXY_PORT
ExecStart=$BINARY --gateway-helper
StandardInput=socket
StandardOutput=socket
StandardError=journal
RuntimeMaxSec=12min
PrivateTmp=true
EOF
  cat > "$UNIT_DIR/$GATEWAY-renew.service" <<EOF
[Unit]
Description=Renew Emby Panel Lite domain certificate
After=network-online.target

[Service]
Type=oneshot
ExecStart=$BINARY --gateway-renew
TimeoutStartSec=10min
Restart=on-failure
RestartSec=1h
PrivateTmp=true
EOF
  cat > "$UNIT_DIR/$GATEWAY-renew.timer" <<EOF
[Unit]
Description=Check Emby Panel Lite domain certificates twice daily

[Timer]
OnCalendar=*-*-* 00,12:00:00
RandomizedDelaySec=30m
Persistent=true

[Install]
WantedBy=timers.target
EOF
}

write_service() {
  load_config; mkdir -p "$DATA_DIR" "$INSTALL_DIR"
  cat > "$SERVICE_FILE" <<EOF
[Unit]
Description=Emby Panel Lite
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
  write_gateway_units
  chmod 0644 "$SERVICE_FILE" "$UNIT_DIR/$GATEWAY.socket" "$UNIT_DIR/$GATEWAY@.service" "$UNIT_DIR/$GATEWAY-renew.service" "$UNIT_DIR/$GATEWAY-renew.timer"
  systemctl daemon-reload
  systemctl enable --now "$GATEWAY.socket" "$GATEWAY-renew.timer" || die "托管助手或续期定时器启动失败"
}

account_was_initialized() {
  [ -f "$DATA_DIR/emby-panel.db" ] || return 1
  [ -x "$BINARY" ] || return 1
  command -v timeout >/dev/null 2>&1 || return 1
  status="$(DATA_DIR="$DATA_DIR" timeout 5s "$BINARY" --account-status 2>/dev/null || true)"
  printf '%s' "$status" | grep -q '^密码: 已设置'
}

choose_install_access() {
  ACCESS_CHOICE=keep
  INSTALL_PACKAGES=no
  if [ "${1:-}" = domain ]; then
    choose_menu '配置域名入口' '域名托管 · Nginx + HTTPS' '自定义反代 · 已有 HTTPS' '取消'
    case "$MENU_RESULT" in 0|1) MENU_RESULT=$((MENU_RESULT+1)) ;; *) return 1 ;; esac
  elif [ -f "$DATA_DIR/emby-panel.db" ]; then
    choose_menu '恢复安装' '沿用已有配置' '域名托管 · Nginx + HTTPS' '自定义反代 · 已有 HTTPS' '取消'
  else
    choose_menu '部署入口' 'IP 直连 · 独立端口' '域名托管 · Nginx + HTTPS' '自定义反代 · 已有 HTTPS' '取消'
  fi
  case "$MENU_RESULT" in
    0) return 0 ;;
    1) ACCESS_CHOICE=managed ;;
    2) ACCESS_CHOICE=custom ;;
    *) return 1 ;;
  esac
  say "后台只监听 127.0.0.1，无需放行 $PANEL_PORT、$PROXY_PORT。"
  printf '管理面板域名（例如 panel.example.com）: '; read -r PANEL_DOMAIN || return 1
  if [ "$ACCESS_CHOICE" = managed ]; then
    printf 'VPS 公网 IPv4 [%s]: ' "$PUBLIC_HOST"; read -r input_ip || return 1
    PUBLIC_HOST="${input_ip:-$PUBLIC_HOST}"
    [[ "$PUBLIC_HOST" =~ ^[0-9]{1,3}(\.[0-9]{1,3}){3}$ ]] || { say "请输入有效的 IPv4 地址"; return 1; }
    say "请确认面板域名的 A 记录指向 $PUBLIC_HOST，公网 TCP 80、443 可达。使用 HTTP/3 时还需放行 UDP 443。"
    printf '允许缺少依赖时安装 Nginx 和 Certbot？[y/N] '; read -r ans || return 1
    case "$ans" in y|Y|yes) INSTALL_PACKAGES=yes ;; esac
    say "启用托管将启动 Nginx、创建独立站点，并在需要时申请及续期证书。"
    say "请阅读 Let's Encrypt 服务条款 https://letsencrypt.org/repository/"
    printf '确认管理此面板域名并同意条款和上述操作？[y/N] '; read -r ans || return 1
    case "$ans" in y|Y|yes) ;; *) return 1 ;; esac
  else
    say "请先将面板域名通过 HTTPS 反代到本机 HTTP 端口 $PANEL_PORT，并转发 Host、X-Forwarded-Proto 和 X-Real-IP。"
    printf '已完成反代配置？[y/N] '; read -r ans || return 1
    case "$ans" in y|Y|yes) ;; *) return 1 ;; esac
  fi
}

prepare_access() {
  [ "$ACCESS_CHOICE" != keep ] || return 0
  DATA_DIR="$DATA_DIR" PUBLIC_HOST="$PUBLIC_HOST" "$BINARY" --init-domain "$ACCESS_CHOICE" "$PANEL_DOMAIN" "$PUBLIC_HOST" "$INSTALL_PACKAGES"
}

wait_access() {
  if [ "$ACCESS_CHOICE" != keep ] && [ -f "$DATA_DIR/access-local" ]; then
    say "正在配置入口，原有安全组不变。等待 HTTPS 校验，最长 13 分钟…"
    previous_status=""
    attempts=0
    while [ "$attempts" -lt 390 ]; do
      status="$(cat "$DATA_DIR/access-result" 2>/dev/null || true)"
      if [ "$previous_status" != "$status" ]; then say "$status"; previous_status="$status"; fi
      case "$status" in
        完成*) break ;;
        失败*) break ;;
      esac
      systemctl is-active --quiet "$APP_NAME.service" || break
      sleep 2
      attempts=$((attempts+1))
      if [ $((attempts%10)) -eq 0 ]; then say "仍在等待 HTTPS 验证，已等待 $((attempts*2)) 秒"; fi
    done
  fi
  if [ -f "$DATA_DIR/access-local" ]; then
    say "可重试入口配置，或使用 SSH 隧道连接本机面板："
    say "ssh -N -L 127.0.0.1:$PANEL_PORT:127.0.0.1:$PANEL_PORT root@$PUBLIC_HOST"
    say "浏览器打开 http://127.0.0.1:$PANEL_PORT"
  fi
}

install_service() {
  require_root; require_command systemctl;
  if [ -x "$BINARY" ] && [ -f "$SERVICE_FILE" ]; then
    say "已安装。请使用「更新」，更换域名请到「入口管理」。"
    return 0
  fi
  ACCESS_CHOICE=keep
  if [ "${1:-}" = interactive ]; then choose_install_access || return 0; fi
  selected_ip="$PUBLIC_HOST"
  account_initialized=0; account_was_initialized && account_initialized=1 || true
  write_config; initial_panel_user="${PANEL_USER:-}"; initial_panel_password=""
  [ "$account_initialized" -eq 0 ] && initial_panel_password="${PANEL_PASSWORD:-}"
  if [ "$initial_panel_password" = 12345 ]; then
    say "警告：默认密码公开，能访问面板的人可能抢先登录。请立即修改密码。"
  fi
  download_binary || return 1
  PUBLIC_HOST="$selected_ip"
  prepare_access || return 1
  write_service || return 1
  systemctl enable "$APP_NAME.service" >/dev/null
  if ! systemctl restart "$APP_NAME.service" 2>/dev/null; then
    if [ "$ACCESS_CHOICE" = keep ] && [ ! -f "$DATA_DIR/access-local" ] && [ -f "$PREVIOUS" ]; then
      cp -p "$PREVIOUS" "$BINARY" && systemctl restart "$APP_NAME.service" || true
    else die "启动失败，未自动恢复公网监听，请检查日志"; fi
  fi
  sleep 1
  systemctl is-active --quiet "$APP_NAME.service" || { systemctl status "$APP_NAME.service" --no-pager; die "服务启动失败，旧版本已尝试回滚"; }
  sed -i '/^PANEL_USER=/d;/^PANEL_PASSWORD=/d' "$ENV_FILE"
  if [ -n "$initial_panel_password" ]; then
    say "管理账号已保存到 SQLite"
    say "初始登录账号: $initial_panel_user"
    say "初始登录密码: $initial_panel_password"
    if [ "$initial_panel_password" = 12345 ]; then
      say "默认密码可重复使用，跳过修改后每次登录都会提醒。请尽快改密。"
    else
      say "登录后可在网页的账号管理中修改账号和密码"
    fi
  fi
  say "服务已运行"
  wait_access
  show_urls
}

update_service() {
  require_root; require_command systemctl
  if [ ! -x "$BINARY" ] || [ ! -f "$SERVICE_FILE" ] || [ ! -s "$ENV_FILE" ] || [ ! -s "$DATA_DIR/emby-panel.db" ]; then
    say "未找到完整安装，未改动配置。新服务器请先选择「安装」。"
    return 1
  fi
  say "更新程序，沿用现有入口、端口、证书和 SQLite 数据。"
  # Only pre-domain versions need the new helper units. Keep installed
  # service overrides and never run the installation wizard during updates.
  if [ ! -f "$UNIT_DIR/$GATEWAY.socket" ] || [ ! -f "$UNIT_DIR/$GATEWAY@.service" ] ||
     [ ! -f "$UNIT_DIR/$GATEWAY-renew.service" ] || [ ! -f "$UNIT_DIR/$GATEWAY-renew.timer" ]; then
    write_gateway_units
    systemctl daemon-reload
    systemctl enable --now "$GATEWAY.socket" "$GATEWAY-renew.timer"
  fi
  download_binary
  if systemctl restart "$APP_NAME.service" && sleep 2 && systemctl is-active --quiet "$APP_NAME.service"; then
    if [ -s /var/lib/emby-panel-lite-gateway/owner.json ]; then
      "$BINARY" --gateway-http3 || { say "面板已更新，托管网关检查失败。请检查 Nginx 站点与 UDP 443。"; return 1; }
    fi
    say "更新成功，当前版本 $("$BINARY" --version)"
    show_urls
    return 0
  fi
  say "新版本启动失败，正在恢复旧版本。"
  mv -f "$PREVIOUS" "$BINARY" || die "恢复旧程序失败，请检查服务日志"
  systemctl restart "$APP_NAME.service" || die "旧版本启动失败，请检查服务日志"
  say "已恢复旧程序，请检查服务日志。"
  return 1
}

show_urls() {
  local version="${1:-}" urls address="" scheme=http detail="${2:-all}"
  # Older binaries start the web service when given an unknown flag.
  case "$version" in
    v0.[0-5].*|旧版本|已安装) ;;
    *)
      if ! urls="$(DATA_DIR="$DATA_DIR" LISTEN_ADDR="0.0.0.0:$PANEL_PORT" PROXY_ADDR="0.0.0.0:$PROXY_PORT" \
        PUBLIC_BASE_URL="$PUBLIC_BASE_URL" TLS_CERT_FILE="${TLS_CERT_FILE:-}" TLS_KEY_FILE="${TLS_KEY_FILE:-}" \
        timeout 2s "$BINARY" --access-status "$detail" 2>/dev/null)"; then
        printf '入口地址: 暂时无法读取\n'
        return
      fi
      if [ -n "$urls" ]; then
        # Old releases print the shared base without a node path. It cannot be used for login.
        printf '%s\n' "$urls" | sed '/^公共代理: /d'
        return
      fi ;;
  esac
  if [ -f "$DATA_DIR/access-local" ]; then
    printf '当前仅本机监听，请使用 SSH 隧道访问面板\n'
    return
  fi
  if [ -s "$DATA_DIR/managed-tls/active.pem" ] || [ -s "$DATA_DIR/managed-tls/shared" ] || { [ -n "${TLS_CERT_FILE:-}" ] && [ -n "${TLS_KEY_FILE:-}" ]; }; then scheme=https; fi
  case "$version" in
    v0.[0-4].*|旧版本|已安装) ;;
    *) address="$(DATA_DIR="$DATA_DIR" timeout 2s "$BINARY" --public-host 2>/dev/null || true)" ;;
  esac
  address="${address:-$PUBLIC_HOST}"
  printf '管理面板: %s://%s:%s\n' "$scheme" "$address" "$PANEL_PORT"
}

access_menu() {
  require_root
  [ -x "$BINARY" ] && [ -f "$UNIT_DIR/$GATEWAY.socket" ] || { say "请先到「服务管理」选择「安装」或「更新」"; return 1; }
  choose_menu '入口管理' '查看当前入口' '配置域名入口' '恢复 IP 直连' '仅保留本机访问（SSH 恢复）' '检查域名证书续期' '返回上一级'
  case "$MENU_RESULT" in
    0) show_urls "${app_version:-}" ;;
    4)
      [ -s /var/lib/emby-panel-lite-gateway/owner.json ] || { say '当前没有托管站点'; return 0; }
      systemctl list-timers "$GATEWAY-renew.timer" --no-pager
      systemctl start "$GATEWAY-renew.service" || { journalctl -u "$GATEWAY-renew.service" -n 8 --no-pager; return 1; }
      say "已检查托管证书，仅在需要时续期。复用的外部证书由原有任务续期。" ;;
    1)
      choose_install_access domain || return 0
      [ "$ACCESS_CHOICE" != keep ] || return 0
      prepare_access || return 1
      systemctl restart "$APP_NAME.service" || return 1
      wait_access
      show_urls ;;
    2|3)
      action=--local-only
      if [ "$MENU_RESULT" = 2 ]; then
        action=--direct
        say "恢复直连会重新监听面板、影视和原独立端口，未配置证书时使用 HTTP。"
      fi
      printf '将移除本项目托管的 Nginx 站点并重启服务，输入 YES 确认: '; read -r answer
      [ "$answer" = YES ] || return 0
      systemctl stop "$APP_NAME.service" || return 1
      if ! "$BINARY" --gateway-remove || ! DATA_DIR="$DATA_DIR" "$BINARY" "$action"; then
        systemctl start "$APP_NAME.service"; return 1
      fi
      systemctl start "$APP_NAME.service" || return 1
      show_urls ;;
  esac
}

start_service() { require_root; systemctl start "$APP_NAME.service" || return 1; say "已启动"; }
stop_service() { require_root; systemctl stop "$APP_NAME.service" || return 1; say "已停止"; }
restart_service() { require_root; systemctl restart "$APP_NAME.service" || return 1; say "已重启"; }
status_service() { systemctl status "$APP_NAME.service" --no-pager; }
logs_service() { journalctl -u "$APP_NAME.service" -n "${LINES:-100}" -f; }
reset_account() {
  require_root; require_command systemctl; require_command timeout
  local new_user="${1:-admin}" new_password version
  [ -x "$BINARY" ] && [ -s "$DATA_DIR/emby-panel.db" ] || { say '服务尚未安装'; return 1; }
  version="$(timeout 2s "$BINARY" --version 2>/dev/null)" || return 1
  case "$version" in
    v0.[0-8].*|v0.9.0|v0.9.1) say '请先在服务管理中更新到支持登录恢复的版本'; return 1 ;;
    v[0-9]*.*.*) ;;
    *) say '无法确认版本，请先更新'; return 1 ;;
  esac
  printf '将重置管理员账号为 %s，生成随机密码并重启服务。输入 RESET 确认: ' "$new_user"
  read -r reset_confirm || return 1
  [ "$reset_confirm" = RESET ] || { say '已取消'; return 0; }
  # Keep the new secret out of command arguments, unit files and the journal.
  if ! new_password="$(DATA_DIR="$DATA_DIR" timeout 10s "$BINARY" --reset-account "$new_user")" || [ -z "$new_password" ]; then
    say "重置失败"; return 1
  fi
  say "账号: $new_user"
  say "新密码: $new_password"
  systemctl restart "$APP_NAME.service" || { say "已重置，但服务重启失败"; return 1; }
  systemctl is-active --quiet "$APP_NAME.service" || { say "请检查服务状态"; return 1; }
  say "管理账号已重置，原有会话已退出"
}

snapshot_supported() {
  local version
  version="$(timeout 3s "$BINARY" --version)" || return 1
  case "$version" in
    v0.[0-9].*) say '请先更新至 v0.10.0 或以上再备份和恢复'; return 1 ;;
    v[0-9]*.*.*|dev) return 0 ;;
    *) say '无法检测数据库快照功能'; return 1 ;;
  esac
}

archive_snapshot() {
  local dir=$1 out
  mkdir -p "$INSTALL_DIR/backups" || return 1
  out=$(mktemp "$INSTALL_DIR/backups/emby-panel-lite-$(date +%Y%m%d-%H%M%S)-XXXXXX.tar.gz") || return 1
  if ! tar -czf "$out" -C "$dir" data/emby-panel.db; then
    unlink "$out"
    return 1
  fi
  say "备份已创建: $out"
  say "仅含 SQLite。跨机恢复请单独保管 $DATA_DIR/node-credentials.key 并重新配置 HTTPS 证书。"
}

cleanup_snapshot() {
  local dir="$1" file
  for file in "$dir"/* "$dir"/input/* "$dir"/data/*; do
    if [ -f "$file" ]; then unlink "$file"; fi
  done
  rmdir "$dir/input" "$dir/data" "$dir" 2>/dev/null || true
}

save_sidecars() {
  local suffix file
  for suffix in wal shm; do
    file="$DATA_DIR/emby-panel.db-$suffix"
    if [ -f "$file" ]; then mv -f -- "$file" "$1/" || return 1; fi
  done
}

backup_data() (
  require_root
  umask 077
  snapshot_supported || return 1
  local tmp
  tmp=$(mktemp -d "$DATA_DIR/.backup.XXXXXXXX") || return 1
  trap "$(printf 'cleanup_snapshot %q' "$tmp")" EXIT
  mkdir "$tmp/data" || return 1
  DATA_DIR="$DATA_DIR" "$BINARY" --snapshot "$tmp/data/emby-panel.db" || return 1
  archive_snapshot "$tmp" || return 1
)

restore_data() (
  require_root
  umask 077
  local archive="${1:-}" tmp db=emby-panel.db unit="$APP_NAME.service"
  [ -f "$archive" ] || die "用法: restore /path/to/backup.tar.gz"
  snapshot_supported || return 1
  tmp=$(mktemp -d "$DATA_DIR/.restore.XXXXXXXX") || return 1
  trap "$(printf 'cleanup_snapshot %q' "$tmp")" EXIT
  mkdir "$tmp/input" "$tmp/data" || return 1
  tar -tzf "$archive" > "$tmp/list" || return 1
  tar -xOzf "$archive" "data/$db" > "$tmp/input/$db" || return 1
  if grep -Fxq "data/$db-wal" "$tmp/list"; then
    tar -xOzf "$archive" "data/$db-wal" > "$tmp/input/$db-wal" || return 1
  fi
  DATA_DIR="$tmp/input" "$BINARY" --snapshot "$tmp/new" || return 1
  stop_service || return 1
  if ! DATA_DIR="$DATA_DIR" "$BINARY" --snapshot "$tmp/data/$db" || ! archive_snapshot "$tmp"; then
    start_service || say '请检查原服务状态'
    return 1
  fi
  if save_sidecars "$tmp" && mv -f -- "$tmp/new" "$DATA_DIR/$db" &&
     start_service && sleep 2 && systemctl is-active --quiet "$unit"; then
    say "数据已恢复"
    return 0
  fi
  say '恢复失败，正在回滚'
  if ! stop_service || ! save_sidecars "$tmp" ||
     ! mv -f -- "$tmp/data/$db" "$DATA_DIR/$db" || ! start_service || ! systemctl is-active --quiet "$unit"; then
    say '自动回滚异常，请使用刚生成的备份检查原库和服务'
  fi
  return 1
)

uninstall_service() {
  require_root; purge=0; [ "${1:-}" = "--purge" ] && purge=1
  if [ "$purge" -eq 1 ]; then printf '这会删除服务、程序、配置和 SQLite 数据。输入 DELETE 确认: '; read answer; [ "$answer" = "DELETE" ] || die "已取消"; fi
  if [ -s /var/lib/emby-panel-lite-gateway/owner.json ] && [ -x "$BINARY" ]; then
    "$BINARY" --gateway-remove || die "清理托管入口失败，请检查 Nginx 专用配置。未卸载服务"
    if [ "$purge" -eq 0 ]; then
      DATA_DIR="$DATA_DIR" "$BINARY" --local-only || die "无法保存本机恢复模式"
      say "已移除本项目托管站点。重装时请重新选择域名托管。"
    fi
  fi
  systemctl disable --now "$GATEWAY.socket" "$GATEWAY-renew.timer" 2>/dev/null || true
  systemctl stop "$GATEWAY-renew.service" 2>/dev/null || true
  rm -f "$UNIT_DIR/$GATEWAY.socket" "$UNIT_DIR/$GATEWAY@.service" "$UNIT_DIR/$GATEWAY-renew.service" "$UNIT_DIR/$GATEWAY-renew.timer"
  systemctl disable --now "$APP_NAME.service" 2>/dev/null || true; rm -f "$SERVICE_FILE"; systemctl daemon-reload
  if [ "$purge" -eq 1 ]; then rm -rf /var/lib/emby-panel-lite-gateway; fi
  if [ "$purge" -eq 1 ]; then rm -rf "$INSTALL_DIR" "$CONFIG_DIR"; else rm -f "$BINARY" "$PREVIOUS"; say "SQLite 数据仍保留在 $DATA_DIR"; fi
  say "已卸载服务和程序"
}

usage() { cat <<EOF
用法: $0 <命令>
  install             安装，已安装时不修改现有配置
  update              直接更新并重启，保留入口和数据，启动失败回滚程序
  start|stop|restart  启停服务
  status              查看服务状态
  access              选择域名托管、已有反代、IP 直连或 SSH 恢复模式
  logs                查看并跟踪日志
  backup              备份 SQLite 数据
  restore <文件>      停服并恢复 SQLite 备份
  reset-account [账号] 重置管理账号并生成新密码
  uninstall           卸载服务和程序，保留数据
  uninstall --purge   删除服务、程序、配置和数据

安装可指定: PUBLIC_HOST=服务器公网IP PANEL_PORT=58442 PROXY_PORT=58443 $0 install
EOF
}

menu_key() {
  if [ -n "${BASH_VERSION:-}" ]; then
    key=''
    IFS= read -rsn1 key
    if [ "$key" = "$(printf '\033')" ]; then
      rest=''
      IFS= read -rsn2 rest
      key="$key$rest"
    fi
    case "$key" in
      $'\033[A') printf '%s' up ;;
      $'\033[B') printf '%s' down ;;
      '') printf '%s' enter ;;
      *) printf '%s' "$key" ;;
    esac
  else
    printf '请选择编号: '
    read key
    printf '%s' "$key"
  fi
}

choose_menu() {
  menu_title="$1"
  shift
  menu_items="$*"
  menu_index=0
  menu_count=$#
  while :; do
    printf '\033[2J\033[H'
    printf 'Emby Panel Lite / %s\n\n' "$menu_title"
    i=0
    for item in "$@"; do
      item_number=$((i + 1))
      if [ "$i" -eq "$menu_index" ]; then printf '▶ %s) %s\n' "$item_number" "$item"; else printf '  %s) %s\n' "$item_number" "$item"; fi
      i=$((i + 1))
    done
    printf '\n↑↓ 选择，Enter 确认，数字快捷选择，0 返回\n'
    key="$(menu_key)"
    case "$key" in
      up) menu_index=$((menu_index - 1)); [ "$menu_index" -lt 0 ] && menu_index=$((menu_count - 1)) ;;
      down) menu_index=$((menu_index + 1)); [ "$menu_index" -ge "$menu_count" ] && menu_index=0 ;;
      enter) MENU_RESULT=$menu_index; return 0 ;;
      0) MENU_RESULT=-1; return 0 ;;
      [1-9]) MENU_RESULT=$((key - 1)); return 0 ;;
    esac
  done
}

service_menu() {
  while :; do
    choose_menu '服务管理' '安装' '更新' '启动服务' '停止服务' '重启服务' '查看状态' '查看日志' '恢复管理登录' '返回上一级'
    case "$MENU_RESULT" in
      0|1)
        set +e
        (set -e; if [ "$MENU_RESULT" = 0 ]; then install_service interactive; else update_service; fi)
        result=$?
        set -e
        if [ "$result" -ne 0 ]; then say '操作未完成'; fi ;;
      2) start_service || say '操作失败' ;;
      3) stop_service || say '操作失败' ;;
      4) restart_service || say '操作失败' ;;
      5) status_service || say '操作失败' ;;
      6) logs_service || say '操作失败' ;;
      7) recovery_menu; continue ;;
      8|-1) return 0 ;;
    esac
    if [ "$MENU_RESULT" != 6 ]; then printf '\n按 Enter 返回菜单...'; read -r _; fi
  done
}

reset_security() {
  require_root
  [ -x "$BINARY" ] || die "请先安装服务"
  printf '将清除面板 IP 白名单和两步验证，重启会中断播放。输入 RESET 确认: '
  read security_confirm
  [ "$security_confirm" = RESET ] || return 0
  DATA_DIR="$DATA_DIR" timeout 8s "$BINARY" --reset-security || die "重置失败"
  systemctl restart "$APP_NAME.service"
  say "已恢复密码登录，请重新配置安全选项"
}

recovery_menu() {
  require_root
  if [ ! -x "$BINARY" ] || [ ! -s "$DATA_DIR/emby-panel.db" ]; then
    say "服务尚未安装"
    printf '\n按 Enter 返回菜单...'; read -r _
    return 0
  fi
  while :; do
    choose_menu '服务管理 / 恢复管理登录' '重置管理员账号并生成随机密码' '清除白名单和两步验证' '返回上一级'
    case "$MENU_RESULT" in
      0) reset_account admin || say '操作失败' ;;
      1) reset_security || say '操作失败' ;;
      2|-1) return 0 ;;
      *) continue ;;
    esac
    printf '\n按 Enter 返回菜单...'; read -r _
  done
}

data_menu() {
  while :; do
    choose_menu '数据管理' '备份 SQLite' '恢复 SQLite' '返回上一级'
    case "$MENU_RESULT" in
      0) backup_data || say '操作失败' ;;
      1) printf '备份文件路径: '; read archive; restore_data "$archive" || say '操作失败' ;;
      2|-1) return 0 ;;
    esac
    printf '\n按 Enter 返回菜单...'; read _
  done
}

uninstall_menu() {
  while :; do
    choose_menu '卸载管理' '卸载并保留数据' '卸载并删除全部数据' '返回上一级'
    case "$MENU_RESULT" in
      0) uninstall_service || say '操作失败' ;;
      1) uninstall_service --purge || say '操作失败' ;;
      2|-1) return 0 ;;
    esac
    printf '\n按 Enter 返回菜单...'; read _
  done
}

interactive_menu() {
  local title
  while :; do
    if command -v systemctl >/dev/null 2>&1; then service_state="$(systemctl is-active "$APP_NAME.service" 2>/dev/null || true)"; else service_state="未知"; fi
    [ -n "$service_state" ] || service_state="未安装"
    if [ -x "$BINARY" ] && command -v timeout >/dev/null 2>&1; then app_version="$(timeout 2s "$BINARY" --version 2>/dev/null || printf '旧版本')"; elif [ -x "$BINARY" ]; then app_version="已安装"; else app_version="未安装"; fi
    title="主菜单  |  状态: $service_state  |  版本: $app_version"
    # Resolve once per visit. Arrow-key redraws must not query SQLite again.
    if [ -x "$BINARY" ] && [ -s "$DATA_DIR/emby-panel.db" ]; then
      title+=$'\n'"$(show_urls "$app_version" summary)"
    fi
    choose_menu "$title" '服务管理' '数据管理' '入口管理' '卸载管理' '退出'
    case "$MENU_RESULT" in
      0) service_menu ;;
      1) data_menu ;;
      2) access_menu || say '入口操作失败'; printf '\n按 Enter 返回菜单...'; read -r _ ;;
      3) uninstall_menu ;;
      4|-1) return 0 ;;
    esac
  done
}

load_config
case "${1:-menu}" in
  install) if [ -t 0 ]; then install_service interactive; else install_service; fi ;;
  update) update_service ;;
  access) access_menu ;;
  start) start_service ;;
  stop) stop_service ;;
  restart) restart_service ;;
  status) status_service ;;
  logs) logs_service ;;
  backup) backup_data ;;
  restore) restore_data "${2:-}" ;;
  reset-account) reset_account "${2:-}" ;;
  uninstall) uninstall_service "${2:-}" ;;
  menu) interactive_menu ;;
  help|-h|--help) usage ;;
  *) die "未知命令: $1" ;;
esac
