#!/usr/bin/env bash
# Runs all tests with cross-package coverage and fails below 100%.
set -euo pipefail
profile="${1:-coverage.out}"
go test -race -coverpkg=./... -coverprofile="$profile" ./...
total=$(go tool cover -func="$profile" | awk '/^total:/ {print $3}')
echo "total coverage: $total"
if [ "$total" != "100.0%" ]; then
  go tool cover -func="$profile" | grep -v '100.0%' || true
  echo "coverage must be 100.0%" >&2
  exit 1
fi
