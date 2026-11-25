#!/usr/bin/env bash
# mcp-ozon-readonly-run — secret wrapper for mcp-ozon-readonly.
#
# Sources the canonical secrets file (chmod 600) so the password never has to
# live in ~/.zcode/cli/config.json alongside the provider keys, then execs the
# binary. Used as the MCP `command` from ZCode.
#
# Override the secrets path with MCP_OZON_SECRETS if you keep it elsewhere.
set -euo pipefail

SECRETS="${MCP_OZON_SECRETS:-$HOME/.config/mcp-ozon-readonly/env}"

if [[ -f "$SECRETS" ]]; then
  # shellcheck disable=SC1090
  set -a; source "$SECRETS"; set +a
else
  echo "mcp-ozon-readonly-run: warning: secrets file not found at $SECRETS" \
       "(set PG_USER_PWD another way or create it)" >&2
fi

exec "$HOME/bin/mcp-ozon-readonly" "$@"