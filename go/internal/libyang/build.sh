#!/usr/bin/env bash
# Two-stage static build of the vendored PCRE2 + libyang for the Go cgo layer.
# The engine-affecting CMake flags must match the cmake_flags pinned in /VERSIONS
# (asserted by scripts/diff-engine-config.sh) for consistent backend output
# across language bindings (see spec/ordering-invariants.md §4).
#
# Output: go/internal/libyang/.build/{pcre2-install,libyang-install} (gitignored).
# cgo references these via ${SRCDIR}/.build/... in build.go.
set -euo pipefail

HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
ROOT="$(cd "$HERE/../../.." && pwd)"
BUILD_ROOT="${CAMBIUM_BUILD_DIR:-$HERE/.build}"
# Old CMake caches record absolute vendor/ paths. Use fresh configure
# directories for the new layout without deleting a caller's build tree.
BUILD="$BUILD_ROOT/_deps"
JOBS="$(getconf _NPROCESSORS_ONLN 2>/dev/null || echo 4)"

# Optional cross-compiler override (e.g. CAMBIUM_CC="zig cc -target x86_64-linux-musl").
# If the override contains spaces, write a wrapper script so CMake treats it as a
# single compiler executable and does not inject host-specific flags.
if [ -n "${CAMBIUM_CC:-}" ]; then
  if [[ "$CAMBIUM_CC" == *" "* ]]; then
    CC_WRAPPER="$BUILD_ROOT/cambium-cc"
    mkdir -p "$BUILD_ROOT"
    printf '#!/bin/sh\nexec %s "$@"\n' "$CAMBIUM_CC" > "$CC_WRAPPER"
    chmod +x "$CC_WRAPPER"
    export CC="$CC_WRAPPER"
  else
    export CC="$CAMBIUM_CC"
  fi
fi

# Release-flatten layout: _deps/ takes precedence over workspace third_party.
if [ -d "$HERE/_deps/libyang" ] && [ -d "$HERE/_deps/pcre2" ]; then
  PCRE2_SRC="$HERE/_deps/pcre2"
  LIBYANG_SRC="$HERE/_deps/libyang"
elif [ -d "$ROOT/third_party/pcre2" ] && [ -d "$ROOT/third_party/libyang" ]; then
  PCRE2_SRC="$ROOT/third_party/pcre2"
  LIBYANG_SRC="$ROOT/third_party/libyang"
else
  echo "error: no vendored libyang/pcre2 source found (looked in _deps/ and $ROOT/third_party/)" >&2
  exit 1
fi
PCRE2_INSTALL="$BUILD_ROOT/pcre2-install"
LIBYANG_INSTALL="$BUILD_ROOT/libyang-install"

mkdir -p "$BUILD"

# CMake can update its cache before the new archive or binary is installed.
# Only a completed install with the current recipe can be reused.
STAMP="$LIBYANG_INSTALL/.cambium-recipe"
RECIPE="$(cat "${BASH_SOURCE[0]}" "$HERE/inline-xxhash.cmake" "$HERE/deferred-when.cmake" | cksum)"
if [ -f "$LIBYANG_INSTALL/lib/libyang.a" ] && [ -f "$PCRE2_INSTALL/lib/libpcre2-8.a" ] &&
   [ -f "$STAMP" ] && [ "$(<"$STAMP")" = "$RECIPE" ]; then
  echo "already built: $LIBYANG_INSTALL/lib/libyang.a"
  exit 0
fi
rm -f "$STAMP"

echo "=== Stage 1: PCRE2 (static, -fPIC) ==="
cmake -S "$PCRE2_SRC" -B "$BUILD/pcre2-build" \
  -DBUILD_SHARED_LIBS=OFF \
  -DPCRE2_BUILD_PCRE2_8=ON -DPCRE2_BUILD_PCRE2_16=OFF -DPCRE2_BUILD_PCRE2_32=OFF \
  -DPCRE2_BUILD_PCRE2GREP=OFF -DPCRE2_BUILD_TESTS=OFF \
  -DCMAKE_POSITION_INDEPENDENT_CODE=ON \
  -DCMAKE_INSTALL_LIBDIR=lib \
  -DCMAKE_INSTALL_PREFIX="$PCRE2_INSTALL" \
  -DCMAKE_BUILD_TYPE=Release
cmake --build "$BUILD/pcre2-build" --target install -j "$JOBS"

echo "=== Stage 2: libyang (static) against staged PCRE2 ==="
# The pinned xpath1.0 plugin clears a caller's thread-local logging options
# after parsing a value, losing all but the last validation error. Restore
# the previous pointer in a private build copy. Keep the snapshot and the
# independent yanglint oracle unchanged. Recheck the workaround on upgrades.
XPATH_SRC=src/plugins_types/xpath1.0.c
if [ "$(grep -F 'ly_temp_log_options(' "$LIBYANG_SRC/$XPATH_SRC")" != '    ly_temp_log_options(&temp_lo);
    ly_temp_log_options(NULL);' ]; then
  echo "error: review the libyang xpath1.0 logging workaround for this version" >&2
  exit 1
fi
# Preparing an augment/deviation replaces the top thread-local log path
# even when compilation is deferred. Give the pinned helper a balanced
# frame of its own, including on failure, so later contexts see clean paths.
AMEND_SRC=src/schema_compile_amend.c
AMEND_RANGE='/^lys_precompile_mod_augments_deviations(/,/^}/'
if [ "$(sed -n "${AMEND_RANGE}p" "$LIBYANG_SRC/$AMEND_SRC" | cksum)" != '1852126920 2967' ]; then
  echo "error: review the libyang augment/deviation log-location workaround for this version" >&2
  exit 1
fi
# Use a fresh source and matching CMake cache even after an interrupted
# build from a read-only Go module. Never remove a caller's build directory.
STAGE="$(mktemp -d "$BUILD/libyang-stage.XXXXXXXX")"
trap 'chmod -R u+w "$STAGE"; rm -rf "$STAGE"' EXIT
STAGED="$STAGE/source"
# A symlinked source or plugin must become a private copy before editing.
cp -RL "$LIBYANG_SRC" "$STAGED"
chmod u+w "$STAGED/$XPATH_SRC" "$STAGED/$AMEND_SRC" "$STAGED/src/validation.c" \
    "$STAGED/src/xpath.c" "$STAGED/src/xpath.h" "$STAGED/src/tree_data.c" \
    "$STAGED/src/tree_schema.c" "$STAGED/src/diff.c" \
    "$STAGED/src/tree_data_common.c" "$STAGED/src/tree_data_new.c" \
    "$STAGED/src/json.c" "$STAGED/src/parser_json.c" "$STAGED/src/parser_xml.c" \
    "$STAGED/src/printer_data.c" "$STAGED/src/printer_json.c" "$STAGED/src/printer_lyb.c" "$STAGED/src/printer_xml.c" "$STAGED/src/parser_lyb.c" \
    "$STAGED/src/plugins_types.c" "$STAGED/src/plugins_types/leafref.c" \
    "$STAGED/src/plugins_types/union.c"
# Validation must revisit conditions blocked on later modules.
cmake -DSOURCE="$STAGED/src/validation.c" -P "$HERE/deferred-when.cmake"
sed -e 's/ly_temp_log_options(&temp_lo);/uint32_t *prev_lo = &/' \
    -e 's/ly_temp_log_options(NULL);/ly_temp_log_options(prev_lo);/' \
    "$LIBYANG_SRC/$XPATH_SRC" > "$STAGED/$XPATH_SRC"

awk '
  /^lys_precompile_mod_augments_deviations\(/ { in_helper = 1 }
  { print }
  in_helper && /LYSC_CTX_INIT_PMOD\(ctx, pmod, NULL\);/ { print "    ly_log_location(NULL, \"\", NULL);" }
  in_helper && /^cleanup:$/ { print "    ly_log_location_revert(0, 1, 0);" }
  /^}/ { in_helper = 0 }
' "$LIBYANG_SRC/$AMEND_SRC" > "$STAGED/$AMEND_SRC"

# libyang's FindPCRE2 only short-circuits on the PLURAL PCRE2_LIBRARIES/_INCLUDE_DIRS;
# without them it falls through to find_library and links a system pcre2 (or fails
# outright under cross-toolchains like zig/musl, where no host pcre2 exists). Seed
# both spellings so it always uses our pinned static lib.
cmake -S "$STAGED" -B "$STAGE/build" \
  -DBUILD_SHARED_LIBS=OFF \
  -DCMAKE_POSITION_INDEPENDENT_CODE=ON \
  -DCMAKE_PROJECT_libyang_INCLUDE="$HERE/inline-xxhash.cmake" \
  -DENABLE_LYD_PRIV=OFF \
  -DENABLE_TESTS=OFF \
  -DCMAKE_INSTALL_LIBDIR=lib \
  -DPCRE2_LIBRARIES="$PCRE2_INSTALL/lib/libpcre2-8.a" \
  -DPCRE2_INCLUDE_DIRS="$PCRE2_INSTALL/include" \
  -DPCRE2_LIBRARY="$PCRE2_INSTALL/lib/libpcre2-8.a" \
  -DPCRE2_INCLUDE_DIR="$PCRE2_INSTALL/include" \
  -DCMAKE_INSTALL_PREFIX="$LIBYANG_INSTALL" \
  -DCMAKE_BUILD_TYPE=Release
cmake --build "$STAGE/build" --target install -j "$JOBS"
printf '%s\n' "$RECIPE" > "$STAMP"

echo "=== Done ==="
ls -la "$LIBYANG_INSTALL/lib/libyang.a" "$PCRE2_INSTALL/lib/libpcre2-8.a"
