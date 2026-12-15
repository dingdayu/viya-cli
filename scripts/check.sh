#!/usr/bin/env bash
set -euo pipefail
export GOWORK=off

test -z "$(gofmt -l .)"
go mod edit -json | jq -e '(.Replace // []) | length == 0' >/dev/null
go mod tidy -diff
go list -mod=readonly -m -json github.com/dingdayu/go-viya |
  jq -e '.Version == "v1.1.0" and .Replace == null' >/dev/null
go vet ./...
go test -race -cover ./...
