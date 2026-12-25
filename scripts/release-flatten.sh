#!/usr/bin/env bash
# Release-flatten: copy the vendored libyang + PCRE2 C source into the
# publishable Go module so it builds without git submodules (`go get` does not
# clone them).
#
# Output:
#   go/internal/libyang/_deps/{libyang,pcre2}
#
# Tests/ are stripped; LICENSE/NOTICE files are preserved.
#
# Do NOT run this inside a CI build; it is a pre-publish step.
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
THIRD_PARTY="$ROOT/third_party"

echo "=== Release flatten ==="

for src in libyang pcre2; do
  if [ ! -f "$THIRD_PARTY/$src/CMakeLists.txt" ]; then
    echo "error: missing $THIRD_PARTY/$src (run git submodule update --init --recursive)" >&2
    exit 1
  fi
done
if [ ! -f "$THIRD_PARTY/pcre2/deps/sljit/sljit_src/sljitLir.c" ]; then
  echo "error: missing sljit (run git submodule update --init --recursive)" >&2
  exit 1
fi

# ---- Go module -----------------------------------------------------------------
GO_DEPS="$ROOT/go/internal/libyang/_deps"
mkdir -p "$GO_DEPS"
rm -rf "$GO_DEPS/libyang" "$GO_DEPS/pcre2"

echo "Copying C source into go/internal/libyang/_deps ..."
cp -R "$THIRD_PARTY/libyang" "$GO_DEPS/libyang"
cp -R "$THIRD_PARTY/pcre2" "$GO_DEPS/pcre2"

rm -rf "$GO_DEPS/libyang/tests"
rm -rf "$GO_DEPS/pcre2/tests"
# These upstream files are ignored in Cambium and were never part of its
# CMake snapshot. Omit them explicitly so a fresh flatten matches the
# committed tree. Keep the archive check strict for new ignored files.
(
  cd "$GO_DEPS/pcre2"
  rm -f Makefile.in aclocal.m4 ar-lib compile config.guess config.sub configure \
    depcomp install-sh ltmain.sh missing test-driver \
    m4/{libtool,ltoptions,ltsugar,ltversion,lt~obsolete}.m4 \
    maint/manifest-libpcre2-{8,16,32,posix}.so testdata/testbtables \
    deps/sljit/docs/website/src/pages/{index.js,index.module.css}
)
# Submodule checkout pointers must never travel with a source snapshot.
find "$GO_DEPS/libyang" "$GO_DEPS/pcre2" -name .git -prune -exec rm -rf {} +

echo "=== Done ==="
echo "Flattened vendored C is in:"
echo "  $GO_DEPS"
echo ""
echo "Next: run scripts/check-flattened-build.sh to build the flattened module in isolation."
