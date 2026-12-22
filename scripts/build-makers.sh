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

# Makers invokes Go in a separate process after this script exits. Set the
# defaults only in the builder's disposable home, never a developer's Go env.
case "$(pwd -P):${HOME:-}" in
  /dev/shm/repo/*:/dev/shm/home|/dev/shm/repo/*:/tmp/home)
    echo "Limiting Go compiler parallelism for the Makers build"
    GOTOOLCHAIN=local go env -w 'GOFLAGS=-p=1 -ldflags=-s "-gcflags=github.com/anthropics/anthropic-sdk-go/v2=-c=1 -l -dwarf=false" "-gcflags=github.com/openai/openai-go/v3=-c=1 -l -dwarf=false"'
    ;;
esac
