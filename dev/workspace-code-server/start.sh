#!/bin/sh
set -eu

# Keep editor state and the SSH host identity with the persistent Workspace data.
state=/workspace/.git/rock-environment
mkdir -p "$state/ssh" "$state/ide"
chmod 0700 "$state/ssh"
if [ ! -f "$state/ssh/host_key" ]; then
  ssh-keygen -q -t ed25519 -N '' -f "$state/ssh/host_key"
fi
chmod 0600 "$state/ssh/host_key"
if [ -f "$state/ssh/authorized_keys" ]; then
  chmod 0600 "$state/ssh/authorized_keys"
fi
if [ -n "${ROCK_SSH_AUTHORIZED_KEYS_FILE:-}" ]; then
  # The kubelet owns the read-only projection directory. Keep StrictModes
  # enabled and have sshd read the projected keys using a trusted executable.
  test "$ROCK_SSH_AUTHORIZED_KEYS_FILE" = /run/rock-ssh/authorized_keys
  ssh_user=$(id -un)
  set -- -o AuthorizedKeysFile=none \
    -o "AuthorizedKeysCommand=/bin/cat $ROCK_SSH_AUTHORIZED_KEYS_FILE" \
    -o "AuthorizedKeysCommandUser=$ssh_user" -o "AllowUsers=$ssh_user"
else
  set -- -o "AuthorizedKeysFile=$state/ssh/authorized_keys"
fi

/usr/sbin/sshd -D -e -f /dev/null \
  -o Port=2222 -o ListenAddress=0.0.0.0 \
  -o HostKey="$state/ssh/host_key" -o PidFile="$state/ssh/sshd.pid" \
  -o UsePAM=no -o PasswordAuthentication=no -o KbdInteractiveAuthentication=no \
  -o PermitRootLogin=no -o PubkeyAuthentication=yes \
  -o AllowTcpForwarding=no -o AllowAgentForwarding=no -o X11Forwarding=no \
  -o PermitTunnel=no -o PermitUserRC=no "$@" &
ssh_pid=$!
trap 'kill "$ssh_pid" 2>/dev/null || true' EXIT INT TERM
code-server --bind-addr 0.0.0.0:8080 --auth none --disable-telemetry \
  --disable-update-check --user-data-dir "$state/ide" /workspace &
ide_pid=$!
trap 'kill "$ssh_pid" "$ide_pid" 2>/dev/null || true' EXIT INT TERM
wait "$ide_pid"
