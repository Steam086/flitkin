#!/usr/bin/env bash
set -euo pipefail
umask 022

if (( $# == 1 )) && [[ $1 == -h || $1 == --help ]]; then
  echo "Usage: $0" >&2
  echo "Install or update FlitKin for the current Linux user (~/.local/bin)." >&2
  exit 0
fi

pkg=$(cd "$(dirname "$0")" && pwd -P)
if [[ ! -f "$pkg/uninstall.sh" || -L "$pkg/uninstall.sh" ]]; then
  echo 'FlitKin: Missing package file: uninstall.sh' >&2
  exit 1
fi
source "$pkg/uninstall.sh"
setup "$@"
variant=headless
requested=4
if [[ -e "$pkg/flitkin-desktop" || -L "$pkg/flitkin-desktop" ]]; then
  variant=desktop
  requested=7
fi
for ((i=0; i<requested; i++)); do
  src="$pkg/${names[i]}"
  [[ -f "$src" && ! -L "$src" ]] || fail "Missing package file: ${names[i]}"
done
verify_installation "$requested"
for cmd in flitkin flitkind; do
  found=$(command -v "$cmd" 2>/dev/null || :)
  if [[ -n "$found" && "$found" != "$bin/$cmd" ]]; then
    fail "Another $cmd command is already on PATH ($found); left unchanged."
  fi
done
cli="$pkg/flitkin"
"$cli" version --json >/dev/null 2>&1 || fail 'This package cannot run on this machine (check CPU architecture).'
check_manager

backup=$(mktemp -d "${TMPDIR:-/tmp}/flitkin-install.XXXXXXXX")
chmod 700 "$backup"
targets[count]="$manifest"
names[count]=install.env
for ((i=0; i<=count; i++)); do
  if [[ -f "${targets[i]}" ]]; then
    cp -p "${targets[i]}" "$backup/${names[i]}"
  fi
done

pin=
temp=
staged=
stop_attempted=false
changed=0
enable_attempted=false
wait_ready() {
  local deadline=$((SECONDS + 15))
  for _ in {1..50}; do
    (( SECONDS < deadline )) || return 1
    if check_service ready; then
      [[ -z "$pin" || "$service_pin" == "$pin" ]] || return 1
      return 0
    fi
    sleep 0.1
  done
  return 1
}

restore_files() {
  local i dst src
  for ((i=0; i<changed; i++)); do
    dst=${targets[i]}
    src="$backup/${names[i]}"
    if [[ -L "$dst" || ( -e "$dst" && ! -f "$dst" ) ]]; then
      problem "target changed: $dst"
    elif (( i < requested )) && [[ -f "$dst" ]] && ! cmp -s "$pkg/${names[i]}" "$dst"; then
      problem "replacement changed: $dst"
    elif (( i >= requested && i < count )) && [[ -e "$dst" ]]; then
      problem "unexpected file: $dst"
    elif (( i == count )) && [[ -f "$dst" && $(digest "$dst") != "$installed_manifest" ]]; then
      problem "manifest changed: $dst"
    elif [[ -f "$src" ]]; then
      cp -p "$src" "$dst" && cmp -s "$src" "$dst" || problem "restore $dst"
    else
      rm -f "$dst" || problem "remove $dst"
    fi
  done
  rmdir "$install_dir" 2>/dev/null || true
  if (( count == 7 )); then refresh_desktop; fi
}

problem() {
  failed=true
  echo "FlitKin: Rollback failed: $*" >&2
}

rollback() {
  local rc=$? failed=false stopped=true
  trap - EXIT
  set +e
  cli="$pkg/flitkin"
  if [[ -n $temp ]]; then rm -f "$temp" || problem 'remove temporary manifest'; fi
  if [[ -n $staged ]]; then rm -f "$staged" || problem 'remove staged file'; fi
  if $enable_attempted; then
    systemctl --user stop flitkind || problem 'stop replacement service'
    if ! wait_stopped; then
      stopped=false
      problem 'verify replacement stopped'
    fi
    if ! $was_enabled; then
      systemctl --user disable flitkind || problem 'disable replacement service'
    fi
  fi
  if (( changed > 0 )) && $stopped; then
    restore_files
    if $systemd_ready; then
      systemctl --user daemon-reload || problem 'reload previous service'
      if $was_enabled && [[ $(enabled_state) != true ]]; then
        systemctl --user enable flitkind || problem 'enable previous service'
      fi
    fi
  fi
  if $systemd_ready && { $stop_attempted || (( changed > 0 )); }; then
    [[ $(enabled_state) == "$was_enabled" ]] || problem 'verify previous enablement'
    if $was_active; then
      if ! $failed && [[ $(unit_state ActiveState) != active ]]; then
        if [[ -e "$socket" || -L "$socket" ]] || ! process_stopped; then
          problem 'cannot verify the previous service stopped'
        elif [[ -L "$bin/flitkind" || -L "$service" ]] ||
            ! cmp -s "$backup/flitkind" "$bin/flitkind" || ! cmp -s "$backup/flitkind.service" "$service"; then
          problem 'verify previous service files'
        else
          systemctl --user start flitkind || problem 'restart previous service'
        fi
      fi
      if ! $failed; then wait_ready || problem 'verify previous service and identity'; fi
    else
      wait_stopped || problem 'verify inactive service'
    fi
  fi
  if $failed; then
    echo "FlitKin: Incomplete rollback. Private backup retained at $backup" >&2
  else
    rm -rf "$backup"
    if (( changed > 0 )); then echo 'FlitKin: Installation failed; restored previous files and service state.' >&2; fi
  fi
  exit "$rc"
}
trap rollback EXIT

if $was_active; then prepare_stop; fi
verify_installation "$requested"
mkdir -p "$bin" "$systemd_dir" "$install_dir"
if [[ $variant == desktop ]]; then mkdir -p "$(dirname "$icon")" "$(dirname "$desktop_entry")"; fi
temp=$(mktemp "$install_dir/.install.XXXXXXXX")
printf 'VARIANT=%s\nFORMAT=2\n' "$variant" > "$temp"
for ((i=0; i<count; i++)); do
  dst=${targets[i]}
  if (( i < requested )); then
    src="$pkg/${names[i]}"
    staged=$(mktemp "$dst.XXXXXXXX")
    install -m"${modes[i]}" "$src" "$staged"
    cmp -s "$src" "$staged" || fail "Failed to stage $dst."
    hash_value=$(digest "$staged") || fail "Cannot checksum $dst."
    printf '%s=%s\n' "${names[i]}" "$hash_value" >> "$temp"
    mv -f "$staged" "$dst"
    staged=
  else
    rm -f "$dst"
  fi
  changed=$((i + 1))
done
installed_manifest=$(digest "$temp") || fail 'Cannot verify the new manifest.'
mv -f "$temp" "$manifest"
changed=$((count + 1))
temp=
if (( count == 7 )); then refresh_desktop; fi

if $systemd_ready; then
  systemctl --user daemon-reload
  [[ $(unit_state FragmentPath) == "$service" ]] || fail 'Could not verify the installed service.'
  enable_attempted=true
  systemctl --user enable --now flitkind
  [[ $(enabled_state) == true ]] || fail 'Could not verify service enablement.'
  cli="$bin/flitkin"
  wait_ready || fail 'Could not verify the restarted service and desktop identity.'
fi

trap - EXIT
rm -rf "$backup"

echo "Installed FlitKin ($variant) into $bin."
echo "Uninstall later with: $saved_uninstall"
if [[ :$PATH: != *:"$bin":* ]]; then
  echo 'Add ~/.local/bin to your PATH: export PATH="$HOME/.local/bin:$PATH"' >&2
fi
if ! $systemd_ready; then
  echo 'User systemd is not active in this session. Start ~/.local/bin/flitkind manually or run systemctl --user enable --now flitkind in a systemd user session.' >&2
fi
if [[ $variant == headless ]]; then
  if $systemd_ready && command -v loginctl >/dev/null 2>&1; then
    if linger=$(loginctl show-user "$(id -u)" -p Linger --value 2>/dev/null); then
      case $linger in
        yes) echo 'Systemd linger is enabled. User services can run after logout.' ;;
        no)
          echo 'After your last logout, flitkind may stop. Optional: loginctl enable-linger "$USER"'
          echo 'This affects all user services. Undo with: loginctl disable-linger "$USER"'
          ;;
      esac
    fi
  fi
  if $systemd_ready; then
    case $tail_available in
      true) echo 'Local Tailscale interface detected. Peer connectivity not tested.' ;;
      false) echo 'No local Tailscale interface detected yet. Check with flitkin status after connecting.' ;;
    esac
  fi
  cat <<'HELP'

Optional: with flitkind running, connect both devices to your existing Tailscale network.
  New device: run flitkin pair --tailscale --qr in a private terminal here.
  Scan in FlitKin on Android, or run flitkin pair join --tailscale on another computer.
  Compare the six digits on both devices before confirming. Keep the QR and code private.
  Already paired? Run flitkin devices. Use flitkin route DEVICE auto on both computers,
  then flitkin reconnect DEVICE and flitkin diagnose DEVICE --tailscale to test.
  For a phone, test from its Connection settings. More: flitkin pair --help
HELP
fi
