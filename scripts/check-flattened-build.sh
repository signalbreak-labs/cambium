#!/usr/bin/env bash
# Exercise the same module zip that downstream users receive, without a network.
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
# A caller inside a Git hook may have exported paths to the real index.
while IFS= read -r var; do
  unset "$var"
done < <(git rev-parse --local-env-vars)
export GOWORK=off GOENV=off
unset GOFLAGS CAMBIUM_BUILD_DIR
# Resolve the module's selected toolchain before isolating the module cache.
GO_ROOT="$(cd "$ROOT/go" && GOPROXY=off go env GOROOT)"
GO="$GO_ROOT/bin/go"
TMP="$(mktemp -d)"
trap 'chmod -R u+w "$TMP"; rm -rf "$TMP"' EXIT

SNAPSHOT="$TMP/snapshot"
mkdir -p "$SNAPSHOT" "$TMP/home" "$TMP/consumer"
# Include ignored paths: upstream ignore rules can conceal new sources
# that would otherwise disappear when creating a clean release checkout.
extra=$(git -C "$ROOT" ls-files --others -- go/internal/libyang/_deps)
if [ -n "$extra" ]; then
  printf 'error: stage new source files before checking the archive\n%s\n' "$extra" >&2
  exit 1
fi
# Copy tracked paths without dereferencing symlinks or including local builds.
git -C "$ROOT" ls-files -z -- go LICENSE |
  tar -C "$ROOT" -cf - --null -T - | tar -C "$SNAPSHOT" -xf -
if [ -n "$(find "$SNAPSHOT/go/internal/libyang/_deps" -type l -print -quit)" ]; then
  echo "error: Go module archives omit symlinks in the bundled C sources" >&2
  exit 1
fi

export HOME="$TMP/home" GOMODCACHE="$TMP/modcache" GOCACHE="$TMP/gocache"
export GOTOOLCHAIN=local GOSUMDB=off GOPROXY=direct
export GIT_ALLOW_PROTOCOL=file GIT_CONFIG_NOSYSTEM=1 GIT_CONFIG_GLOBAL=/dev/null
export GIT_CONFIG_COUNT=1
export GIT_CONFIG_KEY_0=url.file://$SNAPSHOT.insteadOf
export GIT_CONFIG_VALUE_0=https://github.com/signalbreak-labs/cambium

git -C "$SNAPSHOT" init -q
git -C "$SNAPSHOT" add -f .
git -C "$SNAPSHOT" -c user.name=test -c user.email=test@example.invalid commit -qm snapshot
git -C "$SNAPSHOT" tag go/v0.0.0

GO_VERSION="$(awk '$1 == "go" { print $2; exit }' "$ROOT/go/go.mod")"
cat > "$TMP/consumer/go.mod" <<MOD
module example.invalid/consumer

go $GO_VERSION

require github.com/signalbreak-labs/cambium/go v0.0.0
MOD
cd "$TMP/consumer"
"$GO" mod download github.com/signalbreak-labs/cambium/go
MODULE="$GOMODCACHE/github.com/signalbreak-labs/cambium/go@v0.0.0"
for engine in libyang pcre2; do
  if [ ! -f "$MODULE/internal/libyang/_deps/$engine/CMakeLists.txt" ]; then
    echo "error: module zip is missing bundled $engine C sources" >&2
    exit 1
  fi
done
diff -r "$SNAPSHOT/go/internal/libyang/_deps" "$MODULE/internal/libyang/_deps"
if [ -e "$MODULE/internal/libyang/.build" ]; then
  echo "error: module zip contains build artifacts" >&2
  exit 1
fi

# Build a writable copy of the downloaded module, with the corpus required by tests.
cp -R "$MODULE" "$TMP/go"
chmod -R u+w "$TMP/go"
cp -R "$ROOT/conformance" "$TMP/conformance"
cd "$TMP/go"
bash internal/libyang/build.sh
"$GO" vet ./...
"$GO" test -race ./internal/libyang

cat >> "$TMP/consumer/go.mod" <<MOD

replace github.com/signalbreak-labs/cambium/go => ../go
MOD
cat > "$TMP/consumer/main.go" <<'GO'
package main

import "github.com/signalbreak-labs/cambium/go/libyangbackend"

func main() {
	ctx, err := libyangbackend.NewContext()
	if err != nil {
		panic(err)
	}
	ctx.Close()
}
GO
cd "$TMP/consumer"
"$GO" run .
echo '=== Flattened module zip builds OK ==='
