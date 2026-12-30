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
  --access-status) echo https://panel.example.com ;;
  --init-domain) echo unexpected >> "$INSTALL_DIR/events"; exit 1 ;;
esac
EOF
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
echo "Installer tests passed"
