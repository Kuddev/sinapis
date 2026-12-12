#!/usr/bin/env bash
# Source before configuring QEMU. A relocated GCC may have a working linker
# plugin but no binutils plugin directory for indexing slim LTO archives.
sinapis_gcc_lto_tools() {
    local macros target version name tool
    local -a compiler
    read -r -a compiler <<< "${CC:-cc}"
    macros=$("${compiler[@]}" -dM -E -x c /dev/null) || return
    if [[ $macros != *'define __GNUC__ '* || $macros == *'define __clang__ '* ]]; then
        return 0
    fi
    target=$("${compiler[@]}" -dumpmachine)
    version=$("${compiler[@]}" -dumpversion)
    for name in AR RANLIB; do
        [[ -z ${!name:-} ]] || continue
        for tool in "$target-gcc-${name,,}-$version" "$target-gcc-${name,,}"; do
            if command -v "$tool" >/dev/null; then
                export "$name=$tool"
                break
            fi
        done
    done
}
sinapis_gcc_lto_tools
