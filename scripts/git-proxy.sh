#!/usr/bin/env bash
# =============================================================================
# Run git commands through the Duo S HTTP CONNECT proxy (default: 192.168.50.6:8118).
# Usage:
#   ./scripts/git-proxy.sh push origin main
#   ./scripts/git-proxy.sh pull --rebase
#   GIT_PROXY_HOST=192.168.50.6 GIT_PROXY_PORT=8118 ./scripts/git-proxy.sh fetch
# =============================================================================
set -euo pipefail

if [ $# -eq 0 ]; then
  echo "Usage: $0 <git-args...>" >&2
  exit 2
fi

PROXY_HOST="${GIT_PROXY_HOST:-192.168.50.6}"
PROXY_PORT="${GIT_PROXY_PORT:-8118}"
PROXY_URL="http://${PROXY_HOST}:${PROXY_PORT}"

export http_proxy="${PROXY_URL}"
export https_proxy="${PROXY_URL}"
export HTTP_PROXY="${PROXY_URL}"
export HTTPS_PROXY="${PROXY_URL}"
export GIT_SSH_COMMAND="ssh -o ConnectTimeout=15 -o ProxyCommand=\"nc -X connect -x ${PROXY_HOST}:${PROXY_PORT} %h %p\""

exec git "$@"
