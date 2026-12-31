#!/usr/bin/env bash
# Exercise both the command line and interactive installer without systemd,
# network access, root privileges or any writes outside a temporary directory.
set -eu
root=$(mktemp -d)
trap 'rm -rf -- "$root"' EXIT
export INSTALL_DIR="$root/app" CONFIG_DIR="$root/config"
export PATH="$root/bin:$PATH"
mkdir -p "$root/bin" "$root/units"
sed -e "s|/etc/systemd/system|$root/units|g" "$(dirname "$0")/emby-panel-lite.sh" > "$root/run"
printf '#!/bin/bash\necho 0\n' > "$root/bin/id"
printf '#!/bin/bash\nexit 0\n' > "$root/bin/sleep"
cat > "$root/bin/systemctl" <<'EOF'
#!/bin/bash
echo "$*" >> "$INSTALL_DIR/events"
if [[ $1 == restart && -f $INSTALL_DIR/fail ]]; then
  rm "$INSTALL_DIR/fail"
  exit 1
fi
EOF
cat > "$root/bin/curl" <<'EOF'
#!/bin/bash
set -eu
dest="${!#}"
if [[ " $* " == *".sha256 "* ]]; then
  sha256sum "$INSTALL_DIR/release" > "$dest"
else
  cp "$INSTALL_DIR/release" "$dest"
fi
EOF
chmod +x "$root"/bin/*
if bash "$root/run" update </dev/null; then exit 1; fi
mkdir -p "$INSTALL_DIR"
cat > "$INSTALL_DIR/release" <<'EOF'
#!/bin/bash
case "$1" in
  --version) echo vOld ;;
  --reset-account) echo "reset $2" >> "$INSTALL_DIR/events"; echo test-random ;;
  --access-status)
    echo check >> "$INSTALL_DIR/checks"
    case "${MODE:-domain}" in
      domain) printf '管理面板: https://panel.example.com\n公共代理: https://media.example.com:8443\n' ;;
      nodes)
        printf '管理面板: https://panel.example.com\n节点地址\n  蘑菇  https://mogu.example.com\n  墨云阁  https://media.example.com/nabcdefg\n'
        if [[ $2 == all ]]; then echo '  其他  https://other.example.com'; fi ;;
      local) echo '当前仅本机监听，请使用 SSH 隧道或在脚本中重试域名配置' ;;
      failed) exit 1 ;;
    esac ;;
  --public-host) echo 203.0.113.17 ;;
  --init-domain) echo unexpected >> "$INSTALL_DIR/events"; exit 1 ;;
esac
EOF
# Exercise the actual menu inputs and the bootstrap argument order.
(
  source <(sed '/^load_config$/,$d' "$root/run")
  load_config
  BINARY=check_bootstrap
  check_bootstrap() {
    [[ $# == 5 && $1 == --init-domain && $2 == "$ACCESS_CHOICE" &&
      $3 == de.panel.example.com && $4 == 203.0.113.17 && $5 == "$INSTALL_PACKAGES" ]]
  }
  choose_install_access <<< $'2de.panel.example.com\n203.0.113.17\ny\ny' > "$root/managed"
  [[ $ACCESS_CHOICE == managed && $INSTALL_PACKAGES == yes ]]
  prepare_access
  choose_install_access <<< $'3de.panel.example.com\ny' > "$root/custom"
  [[ $ACCESS_CHOICE == custom && $INSTALL_PACKAGES == no ]]
  prepare_access
  [[ $(asset_name) == emby-panel-lite-linux-* ]]
  [[ $(say ready) == "[Emby Panel Lite] ready" ]]
)
printf '5' | bash "$root/run" > "$root/empty"
! grep -Eq '管理面板:|影视入口:|入口地址:' "$root/empty" || exit 1
bash "$root/run" install </dev/null > "$root/install-log"
grep -q '初始登录账号: admin$' "$root/install-log"
grep -q '初始登录密码: 12345$' "$root/install-log"
grep -q '默认密码公开' "$root/install-log"
! grep -q '^PANEL_PASSWORD=' "$CONFIG_DIR/emby-panel-lite.env" || exit 1
echo original > "$INSTALL_DIR/data/emby-panel.db"
echo original > "$INSTALL_DIR/data/access-local"
echo original > "$root/units/custom"
before=$(sha256sum "$CONFIG_DIR/emby-panel-lite.env" "$root"/units/* "$INSTALL_DIR"/data/*)
sed -i 's/vOld/vNew/' "$INSTALL_DIR/release"
bash "$root/run" install </dev/null
[[ $("$INSTALL_DIR/emby-panel-lite" --version) == vOld ]]
bash "$root/run" update </dev/null
[[ $("$INSTALL_DIR/emby-panel-lite" --version) == vNew ]]
sed -i 's/vNew/vNext/' "$INSTALL_DIR/release"
touch "$INSTALL_DIR/fail"
if bash "$root/run" update </dev/null; then exit 1; fi
[[ $("$INSTALL_DIR/emby-panel-lite" --version) == vNew ]]
printf '12\n95' | timeout 8 bash "$root/run" > "$root/menu"
grep -q '1) 安装$' "$root/menu"
grep -q '2) 更新$' "$root/menu"
! grep -q ') 账号管理$' "$root/menu" || exit 1
printf '18395' | timeout 8 bash "$root/run" > "$root/recovery"
grep -q '8) 恢复管理登录$' "$root/recovery"
grep -q '1) 重置管理员账号并生成随机密码$' "$root/recovery"
grep -q '2) 清除白名单和两步验证$' "$root/recovery"
[[ $("$INSTALL_DIR/emby-panel-lite" --version) == vNext ]]
! grep -Eq '部署入口|管理面板域名|初始登录密码' "$root/menu" || exit 1
! grep -q unexpected "$INSTALL_DIR/events" || exit 1
[[ $before == "$(sha256sum "$CONFIG_DIR/emby-panel-lite.env" "$root"/units/* "$INSTALL_DIR"/data/*)" ]]
rm "$INSTALL_DIR/data/access-local"
: > "$INSTALL_DIR/checks"
printf '\033[B\033[A5' | timeout 8 bash "$root/run" > "$root/home"
[[ $(wc -l < "$INSTALL_DIR/checks") == 1 ]]
[[ $(grep -c '^管理面板: https://panel.example.com$' "$root/home") == 3 ]]
! grep -Eq '公共代理:|影视入口:' "$root/home" || exit 1
printf '5' | MODE=nodes bash "$root/run" > "$root/nodes"
grep -q '蘑菇  https://mogu.example.com' "$root/nodes"
grep -q '墨云阁  https://media.example.com/nabcdefg' "$root/nodes"
! grep -q '其他 ' "$root/nodes" || exit 1
printf '1' | MODE=nodes bash "$root/run" access > "$root/all"
grep -q '其他  https://other.example.com' "$root/all"
printf '5' | MODE=local bash "$root/run" > "$root/local"
grep -q '仅本机' "$root/local"
printf '5' | MODE=failed bash "$root/run" > "$root/failed"
grep -q '暂时无法读取' "$root/failed"
! grep -Eq 'https?://' "$root/local" "$root/failed" || exit 1
printf 'PANEL_PORT=59001\nPROXY_PORT=59002\n' >> "$CONFIG_DIR/emby-panel-lite.env"
printf '5' | MODE=direct bash "$root/run" > "$root/direct"
grep -q '^管理面板: http://203.0.113.17:59001$' "$root/direct"
! grep -q '影视入口:' "$root/direct" || exit 1
mkdir -p "$INSTALL_DIR/data/managed-tls"
echo enabled > "$INSTALL_DIR/data/managed-tls/shared"
printf '5' | MODE=direct bash "$root/run" > "$root/tls"
grep -q '^管理面板: https://203.0.113.17:59001$' "$root/tls"
! grep -q '影视入口:' "$root/tls" || exit 1
sed -i 's/vNext/v0.9.2/' "$INSTALL_DIR/emby-panel-lite"
printf 'NO\n' | bash "$root/run" reset-account > "$root/cancel"
! grep -q '^reset ' "$INSTALL_DIR/events" || exit 1
printf '181RESET\n\n395' | timeout 8 bash "$root/run" > "$root/recovered"
grep -q '^reset admin$' "$INSTALL_DIR/events"
grep -q '新密码: test-random' "$root/recovered"
echo "Installer tests passed"
