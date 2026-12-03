#!/usr/bin/env bash
# Fail closed; never equate successful quick checks with task acceptance.
set -eu
cd "$(dirname "$0")/.."
if [ "${RACE:-0}" = 1 ]; then
  exec python3 scripts/yf_devloop.py quick-check --race
fi
exec python3 scripts/yf_devloop.py quick-check
