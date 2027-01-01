#!/usr/bin/env bash
set -euo pipefail

here=$(cd "$(dirname "$0")/.." && pwd -P)
work=$(mktemp -d /tmp/flk.XXXXXX)
trap 'rm -rf "$work"' EXIT
work=$(cd "$work" && pwd -P)

tools="$work/tools"
state="$work/state"
mkdir -p "$tools" "$state"

cat > "$tools/uname" <<'SH'
#!/bin/sh
case "$1" in
  -s) echo "${FAKE_OS:-Linux}" ;;
  -m) echo "x86_64" ;;
  *) exit 1 ;;
esac
SH

cat > "$tools/id" <<'SH'
#!/bin/sh
if [ "${1:-}" = "-u" ]; then
  echo "${FAKE_UID:-1000}"
else
  /usr/bin/id "$@"
fi
SH

cat > "$tools/systemctl" <<'SH'
#!/usr/bin/env bash
set -euo pipefail
state="${FAKE_STATE:?}"
if [[ "${1:-}" != "--user" ]]; then exit 1; fi
shift
if [[ -f "$state/no-systemd" ]]; then exit 1; fi
case "${1:-}" in
  show-environment) exit 0 ;;
  daemon-reload)
    echo "daemon-reload" >> "$state/log"
    [[ ! -f "$state/fail-reload" ]]
    ;;
  is-enabled)
    unit="${@: -1}"
    if [[ -f "$state/old-systemd" && ! -f "$XDG_CONFIG_HOME/systemd/user/flitkind.service" ]]; then exit 1; fi
    if [[ -f "$state/enabled-$unit" ]]; then echo enabled; else echo disabled; exit 1; fi
    ;;
  show)
    if [[ " $* " == *" LoadState "* ]]; then
      if [[ -f "$XDG_CONFIG_HOME/systemd/user/flitkind.service" ]]; then echo loaded; else echo not-found; fi
    elif [[ " $* " == *" ActiveState "* ]]; then
      if [[ -f "$state/active-flitkind" ]]; then echo active; else echo inactive; fi
    elif [[ " $* " == *" FragmentPath "* ]]; then
      if [[ -f "$state/foreign" ]]; then echo "/another/service"; exit 0; fi
      unit="$XDG_CONFIG_HOME/systemd/user/flitkind.service"
      if [[ -f "$unit" ]]; then echo "$unit"; fi
    elif [[ ! -f "$state/active-flitkind" ]]; then
      if [[ -f "$state/old-systemd" && ! -f "$XDG_CONFIG_HOME/systemd/user/flitkind.service" ]]; then exit 0; fi
      echo 0
    elif [[ -f "$state/main-pid" ]]; then
      cat "$state/main-pid"
    else
      echo 0
    fi
    ;;
  enable)
    unit="${@: -1}"
    echo "enable:$*" >> "$state/log"
    touch "$state/enabled-$unit"
    if [[ " $* " == *" --now "* ]]; then
      touch "$state/active-$unit"
      echo "${FAKE_NEXT_PID:-4242}" > "$state/main-pid"
      if [[ -f "$state/fail-on-start" ]]; then
        touch "$state/fail-status"
      fi
      if [[ -f "$state/pin-on-start" ]]; then
        cp "$state/pin-on-start" "$state/pin"
      elif [[ ! -f "$state/pin" ]]; then
        echo "pin-aaa111" > "$state/pin"
      fi
      if [[ -f "$state/socket-path" ]]; then
        sock=$(cat "$state/socket-path")
        mkdir -p "$(dirname "$sock")"
        python3 -c 'import os, socket, sys
p = sys.argv[1]
if os.path.exists(p): os.unlink(p)
s = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM)
s.bind(p)
s.close()' "$sock"
      fi
    fi
    ;;
  start)
    unit="${@: -1}"
    echo "start:$unit" >> "$state/log"
    [[ ! -f "$state/fail-restart" ]] || exit 1
    rm -f "$state/fail-status"
    echo "pin-aaa111" > "$state/pin"
    touch "$state/active-$unit"
    ;;
  stop)
    unit="${@: -1}"
    echo "stop:$unit" >> "$state/log"
    [[ ! -f "$state/fail-stop" ]] || exit 1
    [[ ! -f "$state/still-running" ]] || exit 0
    rm -f "$state/active-$unit"
    if [[ -f "$state/socket-path" && ! -f "$state/keep-socket" ]]; then
      rm -f "$(cat "$state/socket-path")"
    fi
    if [[ -f "$state/drop-manifest" ]]; then rm -f "$XDG_DATA_HOME/flitkin/install.env"; fi
    [[ ! -f "$state/stop-after-exit" ]]
    ;;
  disable)
    unit="${@: -1}"
    echo "disable:$*" >> "$state/log"
    [[ ! -f "$state/fail-disable" ]] || exit 1
    rm -f "$state/enabled-$unit"
    if [[ " $* " == *" --now "* ]]; then
      rm -f "$state/active-$unit"
      if [[ -f "$state/socket-path" ]]; then
        rm -f "$(cat "$state/socket-path")"
      fi
    fi
    ;;
  *) exit 1 ;;
esac
SH
printf '#!/bin/sh\nexit 0\n' > "$tools/sleep"
cat > "$tools/cp" <<'SH'
#!/bin/sh
if [ -f "$FAKE_STATE/fail-restore" ]; then
  case "$2" in */flitkin-install.*/flitkind) exit 1 ;; esac
fi
exec /bin/cp "$@"
SH
cat > "$tools/rm" <<'SH'
#!/bin/sh
if [ -f "$FAKE_STATE/fail-remove" ] && [ "$2" = "$XDG_DATA_HOME/applications/flitkin-desktop.desktop" ]; then
  exit 1
fi
exec /bin/rm "$@"
SH
chmod +x "$tools/sleep" "$tools/cp" "$tools/rm"
cat > "$tools/loginctl" <<'SH'
#!/bin/sh
echo "$*" >> "$FAKE_STATE/loginctl"
[ "$*" = 'show-user 1000 -p Linger --value' ] || exit 2
if [ ! -f "$FAKE_STATE/linger" ]; then
  echo 'private login diagnostic' >&2
  exit 1
fi
cat "$FAKE_STATE/linger"
SH
chmod +x "$tools/uname" "$tools/id" "$tools/systemctl" "$tools/loginctl"

make_pkg() {
  local dir=$1 variant=$2 ver=$3
  rm -rf "$dir"
  mkdir -p "$dir"
  cp "$here/linux/flitkind.service" "$here/linux/install.sh" "$here/linux/uninstall.sh" "$dir/"
  chmod +x "$dir/install.sh" "$dir/uninstall.sh"
  cat > "$dir/flitkin" <<SH
#!/usr/bin/env bash
set -euo pipefail
state="\${FAKE_STATE:?}"
if [[ -f "\$state/bad-arch" ]]; then exit 126; fi
case "\${1:-}" in
  version)
    echo '{"schema_version":1,"version":"$ver"}'
    ;;
  --service-check)
    [[ -f "\$state/active-flitkind" && ! -f "\$state/fail-status" ]] || exit 1
    [[ "\$3" == "\$(cat "\$state/daemon-pid" 2>/dev/null || cat "\$state/main-pid")" ]] || exit 1
    if [[ \$2 == prepare ]]; then
      for flag in job-id pending-offer receiving receiving-v2 pairing playback staging other-session; do
        [[ ! -f "\$state/\$flag" ]] || exit 1
      done
    elif [[ \$2 != ready ]]; then exit 2; fi
    if [[ -f "\$state/broken-reply" ]]; then echo incomplete; exit 0; fi
    code=1
    if [[ -f "\$state/pin" && \$(cat "\$state/pin") != pin-aaa111 ]]; then code=2; fi
    printf '%064d %s\\n' "\$code" "\$(cat "\$state/tail-available" 2>/dev/null || echo false)"
    ;;
  *) exit 1 ;;
esac
SH
  printf '#!/bin/sh\necho flitkind-%s\n' "$ver" > "$dir/flitkind"
  chmod +x "$dir/flitkin" "$dir/flitkind"
  if [[ $variant == desktop ]]; then
    printf '#!/bin/sh\necho desktop-%s\n' "$ver" > "$dir/flitkin-desktop"
    chmod +x "$dir/flitkin-desktop"
    cp "$here/linux/flitkin-desktop.desktop" "$here/internal/gui/flitkin-desktop.png" "$dir/"
  fi
}

refuse() {
  if "$@" >/dev/null 2>&1; then
    echo "Unexpected success: $*" >&2
    exit 1
  fi
}

new_env() {
  local name=$1
  export HOME="$work/$name/home"
  export XDG_CONFIG_HOME="$HOME/.config"
  export XDG_DATA_HOME="$HOME/.local/share"
  export FAKE_STATE="$work/$name/state"
  export TMPDIR="$work/$name/backup"
  export PATH="$tools:$HOME/.local/bin:/usr/bin:/bin"
  rm -rf "$work/$name"
  mkdir -p "$HOME" "$FAKE_STATE" "$TMPDIR"
  echo "$XDG_CONFIG_HOME/FlitKin/run/v1.sock" > "$FAKE_STATE/socket-path"
}

desktop_v1="$work/pkg-desktop-1"
desktop_v2="$work/pkg-desktop-2"
headless_v2="$work/pkg-headless-2"
make_pkg "$desktop_v1" desktop 6.3.0
make_pkg "$desktop_v2" desktop 6.3.1
make_pkg "$headless_v2" headless 6.3.1

# 1. Fresh desktop install, upgrade, switch to headless, switch back, and uninstall.
new_env lifecycle
mkdir -p "$XDG_CONFIG_HOME/FlitKin" "$HOME/Downloads/FlitKin"
echo "secret-identity" > "$XDG_CONFIG_HOME/FlitKin/identity.pem"
echo "photo" > "$HOME/Downloads/FlitKin/sample.jpg"

"$desktop_v1/install.sh"
[[ -x "$HOME/.local/bin/flitkin" && -x "$HOME/.local/bin/flitkind" && -x "$HOME/.local/bin/flitkin-desktop" ]]
[[ -f "$XDG_CONFIG_HOME/systemd/user/flitkind.service" ]]
[[ -f "$XDG_DATA_HOME/applications/flitkin-desktop.desktop" ]]
[[ -f "$XDG_DATA_HOME/icons/hicolor/256x256/apps/flitkin-desktop.png" ]]
[[ -x "$XDG_DATA_HOME/flitkin/uninstall.sh" ]]
grep -Fxq 'VARIANT=desktop' "$XDG_DATA_HOME/flitkin/install.env"
[[ $("$HOME/.local/bin/flitkind") == flitkind-6.3.0 ]]

# Upgrade desktop -> desktop preserves identity and config.
"$desktop_v2/install.sh"
[[ $("$HOME/.local/bin/flitkind") == flitkind-6.3.1 ]]
[[ $(cat "$XDG_CONFIG_HOME/FlitKin/identity.pem") == secret-identity ]]

# Switch desktop -> headless cleans desktop files and keeps daemon & config.
[[ ! -e "$FAKE_STATE/loginctl" ]]
echo no > "$FAKE_STATE/linger"
echo true > "$FAKE_STATE/tail-available"
output=$("$headless_v2/install.sh" 2>&1)
[[ $output == *'Local Tailscale interface detected'* && $output == *'not tested'* ]]
[[ $output == *'flitkin pair --tailscale --qr'* && $output == *'flitkin pair join --tailscale'* ]]
[[ $output == *'flitkin route DEVICE auto'* && $output == *'flitkin diagnose DEVICE --tailscale'* ]]
[[ $output == *'loginctl enable-linger'* && $output == *'all user services'* ]]
[[ $output != *pin-aaa111* && $output != *secret-identity* ]]
[[ $(cat "$FAKE_STATE/loginctl") == 'show-user 1000 -p Linger --value' ]]
[[ -x "$HOME/.local/bin/flitkin" && -x "$HOME/.local/bin/flitkind" ]]
[[ ! -e "$HOME/.local/bin/flitkin-desktop" ]]
[[ ! -e "$XDG_DATA_HOME/applications/flitkin-desktop.desktop" ]]
[[ ! -e "$XDG_DATA_HOME/icons/hicolor/256x256/apps/flitkin-desktop.png" ]]
grep -Fxq 'VARIANT=headless' "$XDG_DATA_HOME/flitkin/install.env"

# Linger is informational. Never change it or echo a failed query.
echo yes > "$FAKE_STATE/linger"
echo false > "$FAKE_STATE/tail-available"
output=$("$headless_v2/install.sh" 2>&1)
[[ $output == *'No local Tailscale interface detected yet'* ]]
[[ $output != *'enable-linger'* && $output == *'linger is enabled'* ]]
rm "$FAKE_STATE/linger" "$FAKE_STATE/tail-available"
output=$("$headless_v2/install.sh" 2>&1)
[[ $output != *'Local Tailscale interface detected'* ]]
[[ $output != *'private login diagnostic'* && $output != *'enable-linger'* ]]
[[ $(grep -c '^show-user 1000 -p Linger --value$' "$FAKE_STATE/loginctl") == 3 ]]
[[ $(wc -l < "$FAKE_STATE/loginctl") -eq 3 ]]

# Switch headless -> desktop restores desktop files.
"$desktop_v2/install.sh"
[[ -x "$HOME/.local/bin/flitkin-desktop" ]]
[[ -f "$XDG_DATA_HOME/applications/flitkin-desktop.desktop" ]]

# Refuse upgrade and uninstall during active job, pending offer, or receiving.
echo "job-1" > "$FAKE_STATE/job-id"
refuse "$desktop_v2/install.sh"
refuse "$XDG_DATA_HOME/flitkin/uninstall.sh"
rm "$FAKE_STATE/job-id"

touch "$FAKE_STATE/pending-offer"
refuse "$desktop_v2/install.sh"
refuse "$XDG_DATA_HOME/flitkin/uninstall.sh"
rm "$FAKE_STATE/pending-offer"

for flag in receiving receiving-v2 pairing playback staging other-session broken-reply fail-status foreign; do
  before=$(wc -l < "$FAKE_STATE/log")
  touch "$FAKE_STATE/$flag"
  refuse "$desktop_v2/install.sh"
  refuse "$XDG_DATA_HOME/flitkin/uninstall.sh"
  [[ $(wc -l < "$FAKE_STATE/log") == "$before" ]]
  rm "$FAKE_STATE/$flag"
done

# Uninstall using the saved uninstall script preserves config and received files.
"$XDG_DATA_HOME/flitkin/uninstall.sh"
[[ ! -e "$HOME/.local/bin/flitkin" && ! -e "$HOME/.local/bin/flitkind" && ! -e "$HOME/.local/bin/flitkin-desktop" ]]
[[ ! -e "$XDG_CONFIG_HOME/systemd/user/flitkind.service" ]]
[[ ! -e "$XDG_DATA_HOME/applications/flitkin-desktop.desktop" ]]
[[ ! -e "$XDG_DATA_HOME/icons/hicolor/256x256/apps/flitkin-desktop.png" ]]
[[ ! -e "$XDG_DATA_HOME/flitkin" ]]
[[ ! -f "$FAKE_STATE/active-flitkind" && ! -f "$FAKE_STATE/enabled-flitkind" ]]
[[ $(cat "$XDG_CONFIG_HOME/FlitKin/identity.pem") == secret-identity ]]
[[ $(cat "$HOME/Downloads/FlitKin/sample.jpg") == photo ]]

# Second uninstall is idempotent.
"$desktop_v2/uninstall.sh"

# 2. Rollback restores previous version on identity mismatch or startup failure.
new_env rollback
"$desktop_v1/install.sh"
echo "pin-changed" > "$FAKE_STATE/pin-on-start"
refuse "$desktop_v2/install.sh"
[[ $("$HOME/.local/bin/flitkind") == flitkind-6.3.0 ]]
[[ -f "$FAKE_STATE/active-flitkind" ]]
rm "$FAKE_STATE/pin-on-start"
echo "pin-aaa111" > "$FAKE_STATE/pin"

touch "$FAKE_STATE/fail-on-start"
refuse "$headless_v2/install.sh"
[[ $("$HOME/.local/bin/flitkind") == flitkind-6.3.0 ]]
[[ -x "$HOME/.local/bin/flitkin-desktop" ]]
[[ -f "$XDG_DATA_HOME/applications/flitkin-desktop.desktop" ]]
[[ -f "$FAKE_STATE/active-flitkind" ]]
rm -f "$FAKE_STATE/fail-on-start" "$FAKE_STATE/fail-status"

# 3. Safety refusals: root, non-Linux, symlink, foreign file, PATH conflict, standalone daemon, wrong PID, bad arch.
new_env guards
FAKE_UID=0 refuse "$desktop_v1/install.sh"
FAKE_OS=Darwin refuse "$desktop_v1/install.sh"
FAKE_UID=0 refuse "$desktop_v1/uninstall.sh"
FAKE_OS=Darwin refuse "$desktop_v1/uninstall.sh"

touch "$FAKE_STATE/bad-arch"
refuse "$desktop_v1/install.sh"
rm "$FAKE_STATE/bad-arch"

mkdir -p "$HOME/.local/bin"
ln -s /bin/true "$HOME/.local/bin/flitkin"
refuse "$desktop_v1/install.sh"
refuse "$desktop_v1/uninstall.sh"
rm "$HOME/.local/bin/flitkin"

printf '#!/bin/sh\nexit 0\n' > "$HOME/.local/bin/flitkin"
chmod +x "$HOME/.local/bin/flitkin"
refuse "$desktop_v1/install.sh"
refuse "$desktop_v1/uninstall.sh"
rm "$HOME/.local/bin/flitkin"

# PATH conflict with another flitkin binary.
mkdir -p "$work/guards/other-bin"
printf '#!/bin/sh\nexit 0\n' > "$work/guards/other-bin/flitkin"
chmod +x "$work/guards/other-bin/flitkin"
PATH="$work/guards/other-bin:$PATH" refuse "$desktop_v1/install.sh"

mkdir -p "$XDG_CONFIG_HOME/FlitKin"
echo "saved-key" > "$XDG_CONFIG_HOME/FlitKin/identity.pem"
"$headless_v2/install.sh"
[[ $(cat "$XDG_CONFIG_HOME/FlitKin/identity.pem") == saved-key ]]

# PID mismatch between systemd and socket owner.
echo "9999" > "$FAKE_STATE/daemon-pid"
refuse "$desktop_v2/install.sh"
refuse "$XDG_DATA_HOME/flitkin/uninstall.sh"
rm "$FAKE_STATE/daemon-pid"

# Standalone daemon (socket alive while systemd unit inactive).
rm -f "$FAKE_STATE/active-flitkind"
touch "$FAKE_STATE/standalone-daemon"
refuse "$desktop_v2/install.sh"
refuse "$XDG_DATA_HOME/flitkin/uninstall.sh"
rm -f "$FAKE_STATE/standalone-daemon"

# A matching binary or unit alone does not prove ownership.
new_env manual
mkdir -p "$HOME/.local/bin" "$XDG_CONFIG_HOME/systemd/user"
cp "$desktop_v1/flitkin" "$desktop_v1/flitkind" "$HOME/.local/bin/"
cp "$desktop_v1/flitkind.service" "$XDG_CONFIG_HOME/systemd/user/"
refuse "$desktop_v2/install.sh"
refuse "$desktop_v2/uninstall.sh"
refuse "$desktop_v1/install.sh"
refuse "$desktop_v1/uninstall.sh"
cmp "$desktop_v1/flitkind" "$HOME/.local/bin/flitkind"
[[ ! -e "$XDG_DATA_HOME/flitkin/install.env" ]]

# 5. Non-systemd environment installs cleanly and uninstalls cleanly.
new_env nosystemd
touch "$FAKE_STATE/no-systemd"
output=$("$headless_v2/install.sh" 2>&1)
[[ $output == *'Start ~/.local/bin/flitkind manually'* && $output == *'flitkin pair --tailscale'* ]]
[[ ! -e "$FAKE_STATE/loginctl" && $output != *'enable-linger'* ]]
[[ -x "$HOME/.local/bin/flitkin" && -x "$HOME/.local/bin/flitkind" ]]
[[ -f "$XDG_CONFIG_HOME/systemd/user/flitkind.service" ]]
"$XDG_DATA_HOME/flitkin/uninstall.sh"
[[ ! -e "$HOME/.local/bin/flitkin" && ! -e "$HOME/.local/bin/flitkind" ]]

new_env headless
icon="$XDG_DATA_HOME/icons/hicolor/256x256/apps/flitkin-desktop.png"
mkdir -p "$(dirname "$icon")"
echo mine > "$icon"
"$headless_v2/install.sh" >/dev/null
[[ $(cat "$icon") == mine ]]
refuse "$desktop_v2/install.sh"
"$XDG_DATA_HOME/flitkin/uninstall.sh"
[[ $(cat "$icon") == mine ]]

new_env ownership
"$desktop_v1/install.sh"
for file in "$HOME/.local/bin/flitkin" "$HOME/.local/bin/flitkind" "$HOME/.local/bin/flitkin-desktop" \
  "$XDG_CONFIG_HOME/systemd/user/flitkind.service" "$XDG_DATA_HOME/applications/flitkin-desktop.desktop" \
  "$XDG_DATA_HOME/icons/hicolor/256x256/apps/flitkin-desktop.png" "$XDG_DATA_HOME/flitkin/uninstall.sh"; do
  cp -p "$file" "$FAKE_STATE/original"
  echo edited >> "$file"
  cp -p "$file" "$FAKE_STATE/edited"
  refuse "$headless_v2/install.sh"
  refuse "$desktop_v2/uninstall.sh"
  cmp -s "$file" "$FAKE_STATE/edited"
  [[ -f "$FAKE_STATE/active-flitkind" ]]
  cp -p "$FAKE_STATE/original" "$file"
done
if grep -q '^stop:' "$FAKE_STATE/log"; then exit 1; fi
echo VARIANT=desktop > "$XDG_DATA_HOME/flitkin/install.env"
refuse "$desktop_v2/install.sh"
refuse "$desktop_v1/install.sh"
refuse "$desktop_v1/uninstall.sh"
[[ -f "$FAKE_STATE/active-flitkind" ]]

for flag in fail-stop still-running keep-socket fail-disable fail-reload; do
  new_env "uninstall-$flag"
  "$desktop_v1/install.sh"
  touch "$FAKE_STATE/$flag"
  if output=$("$XDG_DATA_HOME/flitkin/uninstall.sh" 2>&1); then exit 1; fi
  [[ $output != *'Removed FlitKin binaries'* ]]
  [[ -x "$HOME/.local/bin/flitkind" && -f "$XDG_DATA_HOME/flitkin/install.env" ]]
  [[ -x "$XDG_DATA_HOME/flitkin/uninstall.sh" && -f "$XDG_CONFIG_HOME/systemd/user/flitkind.service" ]]
  rm "$FAKE_STATE/$flag"
  if [[ "$flag" == keep-socket ]]; then rm -f "$(cat "$FAKE_STATE/socket-path")"; fi
  "$XDG_DATA_HOME/flitkin/uninstall.sh"
done

new_env retry-remove
"$desktop_v1/install.sh"
touch "$FAKE_STATE/fail-remove"
refuse "$XDG_DATA_HOME/flitkin/uninstall.sh"
[[ -f "$XDG_DATA_HOME/applications/flitkin-desktop.desktop" && -x "$XDG_DATA_HOME/flitkin/uninstall.sh" ]]
[[ -f "$XDG_DATA_HOME/flitkin/install.env" && -x "$HOME/.local/bin/flitkin" && -x "$HOME/.local/bin/flitkind" ]]
[[ -f "$XDG_CONFIG_HOME/systemd/user/flitkind.service" && ! -f "$FAKE_STATE/active-flitkind" ]]
rm "$FAKE_STATE/fail-remove"
"$XDG_DATA_HOME/flitkin/uninstall.sh"
[[ ! -e "$HOME/.local/bin/flitkind" && ! -e "$XDG_DATA_HOME/flitkin" ]]

new_env rollback-disabled
"$desktop_v1/install.sh"
rm "$FAKE_STATE/enabled-flitkind"
touch "$FAKE_STATE/fail-on-start"
refuse "$desktop_v2/install.sh"
[[ ! -e "$FAKE_STATE/enabled-flitkind" && -f "$FAKE_STATE/active-flitkind" ]]
[[ -z $(ls -A "$TMPDIR") ]]
rm "$FAKE_STATE/fail-on-start"
touch "$FAKE_STATE/stop-after-exit"
refuse "$desktop_v2/install.sh"
[[ -f "$FAKE_STATE/active-flitkind" && ! -e "$FAKE_STATE/enabled-flitkind" ]]
[[ $("$HOME/.local/bin/flitkind") == flitkind-6.3.0 ]]

new_env rollback-failure
"$desktop_v1/install.sh"
touch "$FAKE_STATE/fail-on-start" "$FAKE_STATE/fail-restart"
if output=$("$desktop_v2/install.sh" 2>&1); then exit 1; fi
[[ $output == *'restart'* && $output == *"$TMPDIR/flitkin-install."* && $output != *'restored previous'* ]]
[[ -n $(ls -A "$TMPDIR") && -f "$HOME/.local/bin/flitkind" ]]

new_env stale-socket
"$desktop_v1/install.sh"
touch "$FAKE_STATE/keep-socket"
refuse "$desktop_v2/install.sh"
[[ $("$HOME/.local/bin/flitkind") == flitkind-6.3.0 ]]

if grep -q '^start:' "$FAKE_STATE/log"; then exit 1; fi

new_env changing-manifest
"$desktop_v1/install.sh"
touch "$FAKE_STATE/drop-manifest"
refuse "$desktop_v1/uninstall.sh"
[[ -x "$HOME/.local/bin/flitkind" && -f "$XDG_CONFIG_HOME/systemd/user/flitkind.service" ]]

new_env rollback-file
"$desktop_v1/install.sh"
touch "$FAKE_STATE/fail-on-start" "$FAKE_STATE/fail-restore"
if output=$("$desktop_v2/install.sh" 2>&1); then exit 1; fi
[[ $output == *'restore '*'/flitkind'* && $output == *"$TMPDIR/flitkin-install."* && $output != *'restored previous'* ]]
[[ -n $(ls -A "$TMPDIR") && ! -f "$FAKE_STATE/active-flitkind" ]]
cmp "$desktop_v1/flitkin" "$HOME/.local/bin/flitkin"
cmp "$desktop_v1/flitkind" "$TMPDIR"/flitkin-install.*/flitkind

new_env lifecycle-disabled
touch "$FAKE_STATE/old-systemd" "$FAKE_STATE/fail-on-start"
if output=$("$desktop_v1/install.sh" 2>&1); then exit 1; fi
[[ $output == *'restored previous'* && -z $(ls -A "$TMPDIR") ]]
[[ ! -e "$HOME/.local/bin/flitkin" && ! -e "$FAKE_STATE/active-flitkind" && ! -e "$FAKE_STATE/enabled-flitkind" ]]
rm "$FAKE_STATE/fail-on-start" "$FAKE_STATE/fail-status"
"$desktop_v1/install.sh"

echo "Linux install/uninstall tests passed."
