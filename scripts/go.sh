#!/usr/bin/env bash
# Runs a Go command for server/ in a pinned container, so no local Go install is needed.
set -euo pipefail
root="$(cd "$(dirname "$0")/.." && pwd)"
exec podman run --rm --security-opt label=disable \
  -v "$root":/src -v percolate-gomod:/go/pkg/mod -v percolate-gobuild:/root/.cache/go-build \
  -w /src/server -e CGO_ENABLED=0 docker.io/library/golang:1.26-alpine "$@"
