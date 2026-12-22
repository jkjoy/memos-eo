#!/bin/sh
set -eu

# Only rearrange a disposable Makers checkout. For local builds use the
# standalone project under build/makers, as described in MAKERS.md.
case "${EO_PAGES_CI:-}" in
  1|true) ;;
  *)
    echo "For local builds, use build/makers/ as described in MAKERS.md." >&2
    exit 1
    ;;
esac

(cd web && pnpm release)
node scripts/package-makers.mjs

# A root go.mod makes the CLI copy web/node_modules as runtime resources
# and copy server/ over its own server binary. Use the standalone Go module
# instead, retaining the original inputs outside the function bundle.
mv go.mod build/makers/root.go.mod
mv cloud-functions build/makers/source-cloud-functions
mv build/makers/cloud-functions cloud-functions
