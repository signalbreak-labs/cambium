#!/usr/bin/env bash
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT/go"

# Pure-Go packages eligible for -race without building the deprecated libyang C
# engine. Once go/libyangbackend and go/internal/libyang are removed, this
# switches to `CGO_ENABLED=1 go test -race ./...`.
CGO_ENABLED=1 go test -race \
  ./cambium \
  ./codegen \
  ./compat \
  ./datatree \
  ./yangpattern \
  ./cmd/cambium-ir \
  ./internal/confmanifest \
  ./internal/xsdregex \
  ./internal/yangparse/...
