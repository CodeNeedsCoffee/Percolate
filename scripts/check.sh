#!/usr/bin/env bash
# Everything that has to pass before a commit.
set -euo pipefail
cd "$(dirname "$0")/.."
./scripts/go.sh sh -c 'test -z "$(gofmt -l .)" && go vet ./... && go test ./... && go build -o /dev/null ./cmd/percolate'
./db/test/run.sh | tail -1
./scripts/integration.sh | grep -E "^(ok|FAIL|---)" 
