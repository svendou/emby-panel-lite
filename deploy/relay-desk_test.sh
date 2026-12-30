#!/usr/bin/env bash
# Exercise both the command line and interactive installer without systemd,
# network access, root privileges or any writes outside a temporary directory.
set -eu
root=$(mktemp -d)
trap 'rm -rf -- "$root"' EXIT
export INSTALL_DIR="$root/app" CONFIG_DIR="$root/config"
export PATH="$root/bin:$PATH"
mkdir -p "$root/bin" "$root/units"
sed -e "s|/etc/systemd/system|$root/units|g" "$(dirname "$0")/relay-desk.sh" > "$root/run"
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
printf '6' | bash "$root/run" > "$root/empty"
! grep -Eq '管理面板:|影视入口:|入口地址:' "$root/empty" || exit 1
bash "$root/run" install </dev/null > "$root/install-log"
echo original > "$INSTALL_DIR/data/emby-panel.db"
echo original > "$INSTALL_DIR/data/access-local"
echo original > "$root/units/custom"
before=$(sha256sum "$CONFIG_DIR/relay-desk.env" "$root"/units/* "$INSTALL_DIR"/data/*)
sed -i 's/vOld/vNew/' "$INSTALL_DIR/release"
bash "$root/run" install </dev/null
[[ $("$INSTALL_DIR/relay-desk" --version) == vOld ]]
bash "$root/run" update </dev/null
[[ $("$INSTALL_DIR/relay-desk" --version) == vNew ]]
sed -i 's/vNew/vNext/' "$INSTALL_DIR/release"
touch "$INSTALL_DIR/fail"
if bash "$root/run" update </dev/null; then exit 1; fi
[[ $("$INSTALL_DIR/relay-desk" --version) == vNew ]]
printf '12\n86' | timeout 8 bash "$root/run" > "$root/menu"
grep -q '1) 安装$' "$root/menu"
grep -q '2) 更新$' "$root/menu"
[[ $("$INSTALL_DIR/relay-desk" --version) == vNext ]]
! grep -Eq '部署入口|管理面板域名|初始登录密码' "$root/menu" || exit 1
! grep -q unexpected "$INSTALL_DIR/events" || exit 1
[[ $before == "$(sha256sum "$CONFIG_DIR/relay-desk.env" "$root"/units/* "$INSTALL_DIR"/data/*)" ]]
rm "$INSTALL_DIR/data/access-local"
: > "$INSTALL_DIR/checks"
printf '\033[B\033[A6' | timeout 8 bash "$root/run" > "$root/home"
[[ $(wc -l < "$INSTALL_DIR/checks") == 1 ]]
[[ $(grep -c '^管理面板: https://panel.example.com$' "$root/home") == 3 ]]
! grep -Eq '公共代理:|影视入口:' "$root/home" || exit 1
printf '6' | MODE=nodes bash "$root/run" > "$root/nodes"
grep -q '蘑菇  https://mogu.example.com' "$root/nodes"
grep -q '墨云阁  https://media.example.com/nabcdefg' "$root/nodes"
! grep -q '其他 ' "$root/nodes" || exit 1
printf '1' | MODE=nodes bash "$root/run" access > "$root/all"
grep -q '其他  https://other.example.com' "$root/all"
printf '6' | MODE=local bash "$root/run" > "$root/local"
grep -q '仅本机' "$root/local"
printf '6' | MODE=failed bash "$root/run" > "$root/failed"
grep -q '暂时无法读取' "$root/failed"
! grep -Eq 'https?://' "$root/local" "$root/failed" || exit 1
printf 'PANEL_PORT=59001\nPROXY_PORT=59002\n' >> "$CONFIG_DIR/relay-desk.env"
printf '6' | MODE=direct bash "$root/run" > "$root/direct"
grep -q '^管理面板: http://203.0.113.17:59001$' "$root/direct"
! grep -q '影视入口:' "$root/direct" || exit 1
mkdir -p "$INSTALL_DIR/data/managed-tls"
echo enabled > "$INSTALL_DIR/data/managed-tls/shared"
printf '6' | MODE=direct bash "$root/run" > "$root/tls"
grep -q '^管理面板: https://203.0.113.17:59001$' "$root/tls"
! grep -q '影视入口:' "$root/tls" || exit 1
echo "Installer tests passed"
