# Keep libyang's normal XXHash and XXH3 probes. Only its hash translation
# unit needs the header implementation: a static archive does not carry
# CMake's transitive link flags to a downstream cgo executable.
set_property(SOURCE "${CMAKE_CURRENT_SOURCE_DIR}/src/hash_table.c"
             APPEND PROPERTY COMPILE_DEFINITIONS XXH_INLINE_ALL)

# Keep the random staging path out of libyang's __FILE__ diagnostics.
include(CheckCCompilerFlag)
check_c_compiler_flag("-ffile-prefix-map=from=to" CAMBIUM_HAS_FILE_PREFIX_MAP)
if(CAMBIUM_HAS_FILE_PREFIX_MAP)
    add_compile_options("-ffile-prefix-map=${CMAKE_CURRENT_SOURCE_DIR}=libyang")
endif()
