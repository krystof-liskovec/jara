#!/bin/bash
# Starts the control plane daemon (under its supervisor, which upgrades it)
# as cp and sshd, and stops when either does.
set -euo pipefail

for type in ed25519 rsa; do
  key=/var/lib/jara-ssh/ssh_host_${type}_key
  [ -f "$key" ] || ssh-keygen -q -t "$type" -N "" -f "$key"
done
chmod 0600 /var/lib/jara-ssh/ssh_host_*_key
chmod 0644 /var/lib/jara-ssh/ssh_host_*_key.pub

# The owner's public keys, when mounted, log in normally; without them (an
# empty mount, /dev/null) only machines log in, by the keys they registered.
if [ -s /run/secrets/authorized_keys ]; then
  install -d -o cp -g cp -m 0700 /home/cp/.ssh
  install -o cp -g cp -m 0600 /run/secrets/authorized_keys /home/cp/.ssh/authorized_keys
else
  rm -f /home/cp/.ssh/authorized_keys
fi

runuser -u cp -- env JARA_CP_HOME="$JARA_CP_HOME" JARA_HOST_KEY_FILES="$JARA_HOST_KEY_FILES" \
  JARA_CP_ARTIFACTS="$JARA_CP_ARTIFACTS" JARA_AUTO_UPDATE="${JARA_AUTO_UPDATE:-on}" \
  ${JARA_NPM_REGISTRY:+JARA_NPM_REGISTRY="$JARA_NPM_REGISTRY"} /usr/local/bin/jara cp run &
serve=$!

# Wait for its socket as long as it runs: a first start after an upgrade
# backs up the store first, which takes a while on a large one.
waited=0
until [ -S "$JARA_CP_HOME/cp.sock" ]; do
  if ! kill -0 "$serve" 2>/dev/null; then
    wait "$serve" || true
    echo "jara cp run ended before the control plane started" >&2
    exit 1
  fi
  sleep 0.2
  waited=$((waited + 1))
  if [ $((waited % 50)) -eq 0 ]; then
    echo "waiting for the control plane to start ($((waited / 5))s)…"
  fi
done
if [ -n "${JARA_CP_ADDRESS:-}" ]; then
  runuser -u cp -- env JARA_CP_HOME="$JARA_CP_HOME" /usr/local/bin/jara cp config set address "$JARA_CP_ADDRESS" ||
    echo "the address was not set; set it with: docker exec -u cp jara-cp jara cp config set address $JARA_CP_ADDRESS" >&2
fi

/usr/sbin/sshd -D -e &
sshd=$!

trap 'kill -TERM "$serve" "$sshd" 2>/dev/null || true' TERM INT
wait -n "$serve" "$sshd"
kill -TERM "$serve" "$sshd" 2>/dev/null || true
wait
