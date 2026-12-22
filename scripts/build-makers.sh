#!/bin/sh
set -eu

# The CLI filters the build command's environment, including EO_PAGES_CI.
# Allow Makers' temporary checkout and exported source archives, but leave
# ordinary Git working trees (including linked worktrees) alone.
case "$(pwd -P)" in
  /dev/shm/repo/*) ;;
  *)
    if [ -e .git ] || git rev-parse --is-inside-work-tree >/dev/null 2>&1; then
      echo "For local builds, use build/makers/ as described in MAKERS.md." >&2
      exit 1
    fi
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

# The CLI runs its own go build after this shell exits. Warm its Linux build
# cache with bounded concurrency so the large SDKs do not compile all at once.
# Build the library only; the CLI adds middleware and links the executable.
(
  cd cloud-functions
  export GOOS=linux GOARCH=amd64 CGO_ENABLED=0
  GOMAXPROCS=2 GOMEMLIMIT=1700MiB go build -p 2 github.com/usememos/memos/server
)
