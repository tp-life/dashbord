#!/usr/bin/env bash
# Generates sdk/dashbord-plugin-sdk.d.ts (the type declarations plugin authors use) from the
# plugin-facing part of the kernel plugin runtime's types (@workbench/shell src/plugins/types.ts) —
# everything above the "host-side shapes" marker. The runtime lives in the workbench kernel; point
# WORKBENCH_DIR at its checkout (default: a sibling ../workbench clone).
set -euo pipefail
cd "$(dirname "$0")/.."
src="${WORKBENCH_DIR:-../workbench}/packages/shell/src/plugins/types.ts"
if [ ! -f "$src" ]; then
  echo "gen-plugin-sdk: $src not found; set WORKBENCH_DIR to the workbench checkout" >&2
  exit 1
fi
out=sdk/dashbord-plugin-sdk.d.ts
{
  cat <<'HEAD'
/*
 * Dashbord plugin SDK — type declarations for frontend plugins.
 * Generated from @workbench/shell src/plugins/types.ts by scripts/gen-plugin-sdk.sh; do not edit by hand.
 *
 * Usage (TypeScript or JSDoc):
 *   import type { DashbordPluginContext } from './dashbord-plugin-sdk'
 *   export function activate(ctx: DashbordPluginContext) { ... }
 *
 * See docs/plugins.md for the manifest format, permissions and the packaging rules.
 */

HEAD
  awk '/^\/\/ -+ host-side shapes/ { exit } NR > 5 { print }' "$src" | sed -e '/^$/N;/^\n$/D'
} > "$out"
echo "wrote $out"

# The connector SDK is the same declarations under the connector-facing header.
cout=sdk/dashbord-connector-sdk.d.ts
{
  cat <<'HEAD'
/*
 * Dashbord connector SDK — type declarations for the UI of dynamic external connectors.
 * Generated from @workbench/shell src/plugins/types.ts by scripts/gen-plugin-sdk.sh; do not edit by hand.
 *
 * Usage (TypeScript or JSDoc):
 *   import type { DashbordConnectorContext } from './dashbord-connector-sdk'
 *   export function activate(ctx: DashbordConnectorContext) { ... }
 *
 * See docs/connectors.md for the manifest, the proxy (ctx.connector.fetch) and per-device trust.
 */

HEAD
  awk '/^\/\/ -+ host-side shapes/ { exit } NR > 5 { print }' "$src" | sed -e '/^$/N;/^\n$/D'
} > "$cout"
echo "wrote $cout"
