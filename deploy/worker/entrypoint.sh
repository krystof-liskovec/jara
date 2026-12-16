#!/bin/sh
# Joins the control plane on the first start (JARA_JOIN_CODE), then keeps the
# link. Later starts reuse the identity in the state volume.
set -eu
if ! jara worker status >/dev/null 2>&1; then
  if [ -z "${JARA_JOIN_CODE:-}" ]; then
    echo "jara-worker: not joined; start the container with JARA_JOIN_CODE from jara cp invite --worker" >&2
    exit 1
  fi
  jara join "$JARA_JOIN_CODE" ${JARA_WORKER_NAME:+--name "$JARA_WORKER_NAME"}
fi
exec jara worker run
