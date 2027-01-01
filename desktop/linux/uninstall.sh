#!/usr/bin/env bash
set -euo pipefail

fail() { echo "FlitKin: $*" >&2; exit 1; }

# The package installer sources these checks. Never source the user's manifest.
setup() {
  [[ $(uname -s) == Linux && $(id -u) != 0 ]] || fail 'Run as a regular user on Linux. Do not use sudo.'
  [[ -n ${HOME:-} && -d $HOME ]] || fail 'HOME is not set.'
  (( $# == 0 )) || fail "Usage: $0"
  bin="$HOME/.local/bin"
  config_root="${XDG_CONFIG_HOME:-$HOME/.config}"
  data_root="${XDG_DATA_HOME:-$HOME/.local/share}"
  systemd_dir="$config_root/systemd/user"
  service="$systemd_dir/flitkind.service"
  icon="$data_root/icons/hicolor/256x256/apps/flitkin-desktop.png"
  desktop_entry="$data_root/applications/flitkin-desktop.desktop"
  install_dir="$data_root/flitkin"
  manifest="$install_dir/install.env"
  manifest_before=
  saved_uninstall="$install_dir/uninstall.sh"
  socket="$config_root/FlitKin/run/v1.sock"
  targets=("$bin/flitkin" "$bin/flitkind" "$service" "$saved_uninstall" "$bin/flitkin-desktop" "$desktop_entry" "$icon")
  names=(flitkin flitkind flitkind.service uninstall.sh flitkin-desktop flitkin-desktop.desktop flitkin-desktop.png)
  modes=(755 755 644 755 755 644 644)
  [[ ! -L "$config_root/FlitKin" && ! -L "$install_dir" && ! -L "$manifest" ]] || fail 'Refusing a symlink at the installation or configuration path.'
  [[ ! -e "$manifest" || -f "$manifest" ]] || fail "Invalid manifest at $manifest."
  if command -v sha256sum >/dev/null 2>&1; then
    hash=(sha256sum)
  elif command -v shasum >/dev/null 2>&1; then
    hash=(shasum -a 256)
  else
    fail 'Install sha256sum or shasum to verify ownership.'
  fi
}

digest() {
  local result
  result=$("${hash[@]}" < "$1") || return 1
  result=${result%% *}
  [[ $result =~ ^[0-9a-f]{64}$ ]] || return 1
  printf '%s' "$result"
}

verify_installation() {
  local requested=$1 i line dst old= current=absent
  local rows=()
  [[ ! -L "$install_dir" && ! -L "$manifest" && ( ! -e "$manifest" || -f "$manifest" ) ]] ||
    fail "Invalid manifest at $manifest."
  if [[ -f "$manifest" ]]; then current=$(digest "$manifest") || fail "Cannot read $manifest."; fi
  if [[ -n $manifest_before && $current != "$manifest_before" ]]; then
    fail "Installation manifest changed while stopping the service. Check $manifest."
  fi
  manifest_before=$current
  previous=0
  if [[ -f "$manifest" ]]; then
    while IFS= read -r line || [[ -n $line ]]; do rows+=("$line"); done < "$manifest"
    case ${rows[0]:-} in
      VARIANT=headless) previous=4 ;;
      VARIANT=desktop) previous=7 ;;
      *) fail "Unknown installation manifest at $manifest." ;;
    esac
    [[ ${rows[1]:-} == FORMAT=2 && ${#rows[@]} == $((previous + 2)) ]] || fail "Invalid manifest at $manifest."
  fi
  count=$requested
  if (( previous > count )); then count=$previous; fi
  for ((i=0; i<count; i++)); do
    dst=${targets[i]}
    [[ ! -L "$dst" && ( ! -e "$dst" || -f "$dst" ) ]] || fail "Refusing to change $dst."
    if (( i < previous )); then
      line=${rows[i+2]}
      old=${line#*=}
      [[ $line == "${names[i]}=$old" && $old =~ ^[0-9a-f]{64}$ ]] || fail "Invalid checksum in $manifest."
    fi
    [[ -e "$dst" ]] || continue
    (( i < previous )) || fail "Another file already exists at $dst. Back it up first."
    [[ $(digest "$dst") == "$old" ]] || fail "File changed since installation: $dst. Back it up first."
  done
}

unit_state() {
  systemctl --user show -p "$1" --value flitkind 2>/dev/null
}

process_stopped() {
  local pid
  pid=$(unit_state MainPID) || return 1
  [[ $pid == 0 || ( -z $pid && ! -e "$service" && $(unit_state LoadState) == not-found ) ]]
}

enabled_state() {
  local state
  if state=$(systemctl --user is-enabled flitkind 2>/dev/null); then
    [[ $state == enabled ]] || return 1
    echo true
  else
    if [[ $state != disabled ]]; then
      [[ ! -e "$service" && ! -L "$systemd_dir/default.target.wants/flitkind.service" &&
          ( $state == not-found || ( -z $state && $(unit_state LoadState) == not-found ) ) ]] || return 1
    fi
    echo false
  fi
}

check_manager() {
  local fragment
  systemd_ready=false
  was_active=false
  was_enabled=false
  if command -v systemctl >/dev/null 2>&1 && systemctl --user show-environment >/dev/null 2>&1; then
    systemd_ready=true
    fragment=$(unit_state FragmentPath) || fail 'Cannot identify the service.'
    [[ -z "$fragment" || "$fragment" == "$service" ]] || fail 'Another service owns flitkind.'
    case $(unit_state ActiveState) in
      active)
        [[ -f "$service" && "$fragment" == "$service" && $previous -gt 0 ]] || fail 'Unrecognized running service.'
        was_active=true ;;
      inactive|failed)
        process_stopped || fail 'Cannot verify that the service process has stopped.' ;;
      *) fail 'Cannot determine whether the service has stopped.' ;;
    esac
    was_enabled=$(enabled_state) || fail 'Cannot verify service enablement.'
  fi
  if ! $was_active && [[ -e "$socket" || -L "$socket" ]]; then
    fail 'A standalone daemon or a leftover control socket exists. Verify the service has stopped first.'
  fi
}

check_service() {
  local mode=$1 pid result
  pid=$(unit_state MainPID) && [[ $pid =~ ^[1-9][0-9]*$ ]] || return 1
  result=$("$cli" --service-check "$mode" "$pid" 2>/dev/null) || return 1
  [[ $result =~ ^([0-9a-f]{64})\ (true|false)$ ]] || return 1
  service_pin=${BASH_REMATCH[1]}
  tail_available=${BASH_REMATCH[2]}
  [[ $(unit_state MainPID) == "$pid" ]]
}

wait_stopped() {
  local state
  for _ in {1..60}; do
    state=$(unit_state ActiveState) || return 1
    if [[ ( $state == inactive || $state == failed ) && ! -e "$socket" && ! -L "$socket" ]] && process_stopped; then
      return 0
    fi
    sleep 0.1
  done
  return 1
}

prepare_stop() {
  check_service prepare || fail 'Cannot verify an idle service. Finish transfers, offers, pairing and playback first.'
  pin=$service_pin
  stop_attempted=true
  systemctl --user stop flitkind || fail 'Could not stop flitkind.'
  wait_stopped || fail 'Service or control socket is still present.'
}

refresh_desktop() {
  command -v update-desktop-database >/dev/null 2>&1 && update-desktop-database "$data_root/applications" >/dev/null 2>&1 || true
  command -v gtk-update-icon-cache >/dev/null 2>&1 && gtk-update-icon-cache -q -t "$data_root/icons/hicolor" >/dev/null 2>&1 || true
}

restore_unit() {
  local backup=$1
  [[ ! -e "$service" && ! -L "$service" ]] && mv "$backup/unit" "$service" ||
    fail "Unit restoration failed. Recover the unit from $backup."
  rmdir "$backup"
}

uninstall() {
  if (( $# == 1 )) && [[ $1 == -h || $1 == --help ]]; then
    echo "Usage: $0" >&2
    echo 'Remove FlitKin while keeping configuration and received files.' >&2
    return
  fi
  pkg=$(cd "$(dirname "$0")" && pwd -P)
  setup "$@"
  verify_installation 0
  if (( previous == 0 )); then
    for dst in "${targets[@]}"; do
      [[ ! -e "$dst" && ! -L "$dst" ]] || fail "Cannot verify ownership of $dst. Existing files were left unchanged."
    done
    echo 'FlitKin is not installed for this user.'
    return
  fi
  cli="$bin/flitkin"
  if [[ "$pkg" != "$install_dir" && -x "$pkg/flitkin" ]]; then cli="$pkg/flitkin"; fi
  check_manager
  if $was_active; then prepare_stop; fi
  if $systemd_ready; then
    if $was_enabled; then
      systemctl --user disable flitkind || fail 'Could not disable flitkind. Files retained for retry.'
    fi
    [[ $(enabled_state) == false ]] && wait_stopped || fail 'Cannot verify stopped and disabled service.'
  elif [[ -L "$systemd_dir/default.target.wants/flitkind.service" ]]; then
    fail 'Uninstall from a systemd user session to disable the service first.'
  fi
  verify_installation 0
  local backup= i dst
  if $systemd_ready && [[ -f "$service" ]]; then
    backup=$(mktemp -d "$systemd_dir/.flitkin-uninstall.XXXXXXXX")
    mv "$service" "$backup/unit"
    if ! systemctl --user daemon-reload; then
      restore_unit "$backup"
      fail 'Service reload failed. Files retained for retry.'
    fi
  fi
  # Keep the removal script and manifest until the optional files and binaries are gone.
  for ((i=count-1; i>=0; i--)); do
    dst=${targets[i]}
    if [[ $dst == "$service" || $dst == "$saved_uninstall" ]]; then continue; fi
    if ! rm -f "$dst"; then
      if [[ -n $backup ]]; then
        restore_unit "$backup"
        systemctl --user daemon-reload || fail 'Partial removal. Reload the restored service before retrying.'
      fi
      fail "Partial removal. Check permissions at $dst and retry the uninstaller."
    fi
  done
  if [[ -n $backup ]]; then
    rm "$backup/unit"
    rmdir "$backup"
  elif ! $systemd_ready; then
    rm -f "$service"
  fi
  rm -f "$saved_uninstall"
  rm -f "$manifest"
  rmdir "$install_dir" 2>/dev/null || true
  if (( count == 7 )); then refresh_desktop; fi
  echo 'Removed FlitKin binaries and user service.'
  echo 'Preserved configuration and received files. Keep configuration private and revoke grants first if retiring this device.'
}

if [[ ${BASH_SOURCE[0]} == "$0" ]]; then
  uninstall "$@"
fi
