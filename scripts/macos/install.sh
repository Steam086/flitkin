#!/usr/bin/env bash
set -euo pipefail
umask 077
export PATH=/usr/bin:/bin:/usr/sbin:/sbin
fail() { echo "FlitKin: $*" >&2; exit 1; }
[[ $(uname -s) == Darwin && $(id -u) != 0 ]] || fail 'Run as the signed-in Mac user.'
root=$(cd "$(dirname "$0")/../.." && pwd -P)
source_app="$root/dist/FlitKin.app"
app="$HOME/Applications/FlitKin.app"
support="$HOME/Library/Application Support"
config="$support/FlitKin"
domain="gui/$(id -u)"
label=com.flitkin.daemon
target="$HOME/Library/LaunchAgents/$label.plist"
socket="$config/run/v1.sock"
link="$HOME/.local/bin/flitkin"
previous_dir="$HOME/Applications"
from=
if (( $# )); then
  [[ $# == 2 && $1 == --from ]] || fail 'Usage: install.sh [--from OLD_CHECKOUT]'
  if [[ -d "$2" ]]; then
    from=$(cd "$2" && pwd -P)
  else
    # A renamed checkout can leave an absolute path in the old LaunchAgent.
    [[ "$2" == /* && ! -e "$2" && ! -L "$2" ]] || fail 'Expected the original absolute checkout path.'
    from=${2%/}
  fi
  previous_dir="$from/dist"
fi
loaded() { launchctl print "$domain/$label" >/dev/null 2>&1; }
service_pid() {
  launchctl list "$label" | awk '/"PID" =/{gsub(/;/,"",$3);print $3}'
}
check_service() {
  local pid result
  pid=$(service_pid) && [[ $pid =~ ^[1-9][0-9]*$ ]] || return 1
  result=$("$source_app/Contents/MacOS/flitkinctl" --service-check "$1" "$pid" 2>/dev/null) || return 1
  [[ $result =~ ^([0-9a-f]{64})\ (true|false)$ ]] || return 1
  service_pin=${BASH_REMATCH[1]}
  [[ $(service_pid) == "$pid" ]]
}
wait_ready() {
  local deadline=$((SECONDS + 15))
  for attempt in {1..100}; do
    (( SECONDS < deadline )) || return 1
    if [[ -S "$socket" ]] && check_service ready; then
      return 0
    fi
    sleep .15
  done
  return 1
}
wait_stopped() {
  for attempt in {1..60}; do
    if [[ ! -e "$socket" && ! -L "$socket" ]] && ! loaded; then return 0; fi
    sleep .1
  done
  return 1
}
verify() {
  [[ -x "$1/Contents/MacOS/flitkind" && -x "$1/Contents/MacOS/flitkinctl" ]] || fail 'Build the app with ./build.sh darwin first.'
  codesign --verify --deep --strict -R="identifier \"com.flitkin.desktop\"" "$1"
  codesign --verify --strict -R="identifier \"com.flitkin.daemon\"" "$1/Contents/MacOS/flitkind"
}
verify "$source_app"
[[ ! -L "$app" && ! -L "$target" && ! -L "$config" ]] || fail 'Refusing a symlink at the installation path.'
previous="$previous_dir/FlitKin.app"
if [[ -e "$target" ]]; then
  program=$(plutil -extract ProgramArguments.0 raw "$target")
  [[ $(plutil -extract Label raw "$target") == "$label" &&
     "$program" == "$previous/Contents/MacOS/flitkind" ]] ||
      fail 'A different installation owns the service. To migrate, use --from OLD_CHECKOUT.'
elif loaded || [[ -n "$from" ]]; then
  fail 'No matching LaunchAgent to migrate.'
fi
if [[ -e "$app" && ( ! -f "$target" || "$previous" != "$app" ) ]]; then
  fail 'Refusing to replace an unmanaged app.'
fi
if [[ -z "$from" && -f "$target" ]]; then
  [[ ! -L "$previous" ]] || fail 'Refusing a symlink at the previous installation path.'
  if [[ -e "$previous" ]]; then verify "$previous"; fi
fi
old_cli="$previous/Contents/MacOS/flitkinctl"
new_cli="$app/Contents/MacOS/flitkinctl"
migrate_cli=false
if [[ -f "$target" && "$old_cli" != "$new_cli" && $(readlink "$link" || :) == "$old_cli" ]]; then
  migrate_cli=true
fi
was_running=false
pin=
if loaded; then
  was_running=true
  check_service ready || fail 'Could not verify the running service and its identity.'
  pin=$service_pin
elif [[ -e "$socket" || -L "$socket" ]]; then
  fail 'Verify the standalone service has stopped and its socket has been removed first.'
fi
if [[ -f "$target" && ! -s "$config/identity.pem" ]]; then
  fail 'Missing original desktop identity.'
fi

mkdir -p "$HOME/Applications" "$HOME/Library/LaunchAgents" "$support/FlitKin Backups"
backup=$(mktemp -d "$support/FlitKin Backups/install.XXXXXXXX")
echo "Private backup: $backup"
ditto "$source_app" "$backup/new.app"
verify "$backup/new.app"
if [[ -e "$target" ]]; then cp -p "$target" "$backup/agent.plist"; fi
new="$backup/new.plist"
plutil -create xml1 "$new"
plutil -insert Label -string "$label" "$new"
plutil -insert AssociatedBundleIdentifiers -array "$new"
plutil -insert AssociatedBundleIdentifiers.0 -string com.flitkin.desktop "$new"
plutil -insert ProgramArguments -array "$new"
plutil -insert ProgramArguments.0 -string "$app/Contents/MacOS/flitkind" "$new"
plutil -insert RunAtLoad -bool true "$new"
plutil -insert KeepAlive -bool true "$new"
plutil -insert ProcessType -string Background "$new"
plutil -insert Umask -integer 63 "$new"
plutil -insert ThrottleInterval -integer 10 "$new"
plutil -lint "$new" >/dev/null
changed=false
stop_attempted=false
rollback() {
  local rc=$? restored=true stopped=true
  trap - EXIT
  set +e
  if $changed; then
    if loaded; then
      launchctl bootout "$domain/$label" || echo 'Rollback could not unload the replacement service.' >&2
    fi
    if ! wait_stopped; then
      echo 'Rollback could not verify service shutdown. App and login item left in place.' >&2
      stopped=false
      restored=false
    fi
    if $stopped; then
      if [[ -e "$app" ]]; then
        mv "$app" "$backup/failed.app" || restored=false
      fi
      if [[ -d "$backup/old.app" ]]; then
        [[ ! -e "$previous" ]] && mv "$backup/old.app" "$previous" || restored=false
      fi
      if $restored; then
        echo 'Rollback restored the previous app location.' >&2
      else
        echo 'Rollback could not restore the app.' >&2
      fi
      if [[ -f "$backup/agent.plist" ]]; then
        if cp -p "$backup/agent.plist" "$target" && cmp -s "$backup/agent.plist" "$target"; then
          echo 'Rollback verified the previous login item.' >&2
        else
          echo 'Rollback could not restore the login item.' >&2
          restored=false
        fi
      elif ! rm -f "$target"; then
        echo 'Rollback could not remove the new login item.' >&2
        restored=false
      fi
    fi
  fi
  if $stop_attempted && $restored; then
    if ! loaded && ! wait_stopped; then
      echo 'Rollback could not verify shutdown. Previous service left stopped.' >&2
    elif ! loaded && ! launchctl bootstrap "$domain" "$target"; then
      echo 'Rollback could not restart the previous service.' >&2
    elif wait_ready && [[ $service_pin == "$pin" ]]; then
      echo 'Rollback verified the previous service PID and desktop identity.' >&2
    else
      echo 'Rollback could not verify the previous service and identity.' >&2
    fi
  elif $was_running && ! $restored; then
    echo 'Rollback skipped restart because restoration was incomplete.' >&2
  fi
  echo "Installation failed. Private backup retained at $backup." >&2
  exit "$rc"
}
trap rollback EXIT
if $was_running; then
  check_service prepare && [[ $service_pin == "$pin" ]] ||
    fail 'Cannot verify an idle service. Finish transfers, offers, pairing and playback first.'
  stop_attempted=true
  launchctl bootout "$domain/$label"
fi
wait_stopped || fail 'Service still running.'
if [[ -n "$from" ]]; then
  mkdir "$backup/state"
  if [[ -d "$config" ]]; then
    tar -C "$config" --exclude='./run' -cf - . | tar -C "$backup/state" -xf -
  fi
fi
if [[ -z "$from" && -d "$previous" ]]; then mv "$previous" "$backup/old.app"; fi
changed=true
mv "$backup/new.app" "$app"
mv "$new" "$target"
launchctl bootstrap "$domain" "$target"
wait_ready || fail 'Service did not become ready.'
[[ -z $pin || $service_pin == "$pin" ]] || fail 'Desktop identity changed.'
if $migrate_cli; then
  [[ $(readlink "$link") == "$old_cli" ]] || fail 'CLI link changed during installation.'
  ln -sfn "$new_cli" "$link"
fi
trap - EXIT
echo "Installed $app and verified the user service."
