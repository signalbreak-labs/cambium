# Keep libyang's normal XXHash and XXH3 probes. Only its hash translation
# unit needs the header implementation: a static archive does not carry
# CMake's transitive link flags to a downstream cgo executable.
set_property(SOURCE "${CMAKE_CURRENT_SOURCE_DIR}/src/hash_table.c"
             APPEND PROPERTY COMPILE_DEFINITIONS XXH_INLINE_ALL)
