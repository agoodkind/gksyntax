#!/usr/bin/env bash
# Rebuild the vendored shell parser sources under shellparser/bash/src and
# shellparser/zsh/src from the upstream source that each upstream.conf records.
#
# Usage: scripts/vendor-shell-parsers.sh [--check] [bash] [zsh]
#
# For each shell, the script fetches the pinned commit, applies the files in
# patches/, runs the upstream configure script, and generates the upstream
# headers. It then replaces src/ with the files that upstream-files.txt lists.
# --check compares src/ with the pinned source and does not write to src/.
#
# The configure result depends on the operating system. The script writes
# src/config_darwin.h on macOS and src/config_linux.h on Linux, and leaves the
# file for the other system unchanged. Run the script on both systems after a
# version change. Use an arm64 system for Linux, because config.h in the bash
# package expects its unsigned char setting. --check does not compare these two
# files, because they include the version of the operating system.
#
# The go build cache keys a cgo package on the files in its own directory. The
# cache does not record the files that unit_*.c includes from src/. After this
# script rewrites src/, run `go clean -cache` before building or testing.
#
# The script also compiles each package and checks that every global C symbol
# has the package prefix. When a symbol does not, add it to names.h. When the
# link step of `go test` reports a missing shell function, add it to stubs.c.
#
# Requirements: git, make, a C compiler, nm, and autoconf.
set -euo pipefail

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
readonly REPO_ROOT
readonly PARSERS_DIR="${REPO_ROOT}/shellparser"
readonly USAGE="usage: scripts/vendor-shell-parsers.sh [--check] [bash] [zsh]"

# shellcheck source=scripts/vendor-common.sh
source "${REPO_ROOT}/scripts/vendor-common.sh"

# The EXIT trap removes WORK_DIR wherever the run stopped.
WORK_DIR=""

cleanup() {
    if [[ -n "${WORK_DIR}" ]]; then
        rm -rf "${WORK_DIR}"
    fi
}
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM

# config_name prints the configuration file name for this system.
config_name() {
    case "$(uname -s)" in
        Darwin) echo "config_darwin.h" ;;
        Linux) echo "config_linux.h" ;;
        *)
            echo "vendor-shell-parsers: this script runs on macOS and Linux" >&2
            return 1
            ;;
    esac
}

# logged runs a command and prints its output only when it fails.
logged() {
    local log="${WORK_DIR}/command.log"
    if ! "$@" >"${log}" 2>&1; then
        tail -40 "${log}" >&2
        echo "vendor-shell-parsers: failed: $*" >&2
        return 1
    fi
}

# prepare_bash generates the Bash headers that parsing uses.
prepare_bash() {
    (
        cd "$1"
        logged ./configure --without-bash-malloc --disable-nls --disable-readline \
            --disable-history --disable-job-control --disable-net-redirections \
            --disable-progcomp
        logged make pathnames.h version.h syntax.c signames.h builtins/builtext.h
        # GCC 13 and earlier do not have the C23 header stdckdint.h. Use the
        # copy from Bash with every compiler.
        cp include/stdckdint.in.h include/stdckdint.h
    )
}

# prepare_zsh generates the Zsh headers that parsing uses. Zsh 5.9 does not
# compile in the C23 mode that newer compilers use by default.
prepare_zsh() {
    (
        cd "$1"
        logged ./Util/preconfig
        logged ./configure --disable-dynamic --disable-gdbm --disable-pcre \
            --disable-cap --disable-locale --with-tcsetpgrp CC="${CC:-cc} -std=gnu17"
        logged make prep
        logged make -C Src headers proto
        logged make -C Src -f Makemod version.h
    )
}

# extract_functions writes the functions that the extract= lines of a manifest
# list.
extract_functions() {
    local manifest="$1"
    local checkout="$2"
    local output="$3"
    local line request
    cat >"${output}" <<'HEADER'
/* scripts/vendor-shell-parsers.sh generates this file. Each function is an
   exact copy from a Zsh source file that parsing does not otherwise use. */
#include "zsh.mdh"
HEADER
    while IFS= read -r line; do
        if [[ "${line}" == extract=* ]]; then
            request="${line#extract=}"
            (
                cd "${checkout}"
                awk -v names="${request#* }" \
                    -f "${REPO_ROOT}/scripts/extract-c-functions.awk" "${request%% *}"
            ) >>"${output}"
        fi
    done <"${manifest}"
}

# stage_sources copies the listed files, the license, and this system's
# configuration into a new src/ directory.
stage_sources() {
    local shell="$1"
    local checkout="$2"
    local stage="$3"
    local package="${PARSERS_DIR}/${shell}"
    local manifest="${package}/upstream.conf"
    local file license config
    while IFS= read -r file; do
        mkdir -p "$(dirname "${stage}/${file}")"
        cp "${checkout}/${file}" "${stage}/${file}"
    done <"${package}/upstream-files.txt"
    license="$(manifest_value "${manifest}" license)"
    cp "${checkout}/${license}" "${stage}/LICENSE"
    if [[ "${shell}" == "zsh" ]]; then
        extract_functions "${manifest}" "${checkout}" "${stage}/Src/extracted.c"
    fi
    # The vendored files include config.h from this directory.
    echo '#include "../config.h"' >"${stage}/config.h"
    for config in config_darwin.h config_linux.h; do
        if [[ -f "${package}/src/${config}" ]]; then
            cp "${package}/src/${config}" "${stage}/${config}"
        fi
    done
    cp "${checkout}/config.h" "${stage}/$(config_name)"
}

# check_symbols compiles each C file in a package and reports global symbols
# that do not have the package prefix.
check_symbols() {
    local shell="$1"
    local package="${PARSERS_DIR}/${shell}"
    local objects="${WORK_DIR}/${shell}/objects"
    local flags=()
    local line flag unit unprefixed
    while IFS= read -r line; do
        for flag in ${line#// #cgo CFLAGS: }; do
            flags+=("${flag//\$\{SRCDIR\}/${package}}")
        done
    done < <(grep '^// #cgo CFLAGS: ' "${package}/binding.go")
    mkdir -p "${objects}"
    for unit in "${package}"/*.c; do
        "${CC:-cc}" "${flags[@]}" -c "${unit}" -o "${objects}/$(basename "${unit}").o"
    done
    unprefixed="$(nm -g "${objects}"/*.o | awk -v prefix="gk_${shell}_" '
        NF == 3 && $2 != "U" {
            if (index($3, "_" prefix) != 1 && index($3, prefix) != 1) print $3
        }' | sort -u)"
    if [[ -n "${unprefixed}" ]]; then
        echo "vendor-shell-parsers: ${shell}: symbols without a prefix:" >&2
        echo "${unprefixed}" >&2
        return 1
    fi
    echo "vendor-shell-parsers: ${shell}: every global symbol has a prefix"
}

# vendor_shell rebuilds or checks the src/ directory of one shell.
vendor_shell() {
    local shell="$1"
    local mode="$2"
    local package="${PARSERS_DIR}/${shell}"
    local manifest="${package}/upstream.conf"
    local checkout="${WORK_DIR}/${shell}/checkout"
    local stage="${WORK_DIR}/${shell}/src"
    local repository commit patch
    repository="$(manifest_value "${manifest}" repository)"
    commit="$(manifest_value "${manifest}" commit)"

    echo "vendor-shell-parsers: ${shell}: fetching ${repository} at ${commit}"
    fetch_upstream "${repository}" "${commit}" "${checkout}"
    for patch in "${package}"/patches/*.patch; do
        if [[ -f "${patch}" ]]; then
            upstream_git -C "${checkout}" apply "${patch}"
        fi
    done
    echo "vendor-shell-parsers: ${shell}: generating headers"
    "prepare_${shell}" "${checkout}"
    stage_sources "${shell}" "${checkout}" "${stage}"

    if diff -rq -x config_darwin.h -x config_linux.h "${stage}" "${package}/src"; then
        echo "vendor-shell-parsers: ${shell}: src/ matches ${commit}"
    elif [[ "${mode}" == "check" ]]; then
        echo "vendor-shell-parsers: ${shell}: src/ differs from ${commit}. Run scripts/vendor-shell-parsers.sh ${shell} to rewrite it." >&2
        return 1
    fi
    if [[ "${mode}" == "write" ]]; then
        rm -rf "${package}/src"
        mv "${stage}" "${package}/src"
        echo "vendor-shell-parsers: ${shell}: rewrote src/. Run 'go clean -cache' before building or testing."
    fi
    check_symbols "${shell}"
}

main() {
    local mode="write"
    local shells=()
    local argument shell
    for argument in "$@"; do
        case "${argument}" in
            --check)
                mode="check"
                ;;
            bash | zsh)
                shells+=("${argument}")
                ;;
            *)
                echo "${USAGE}" >&2
                return 2
                ;;
        esac
    done
    if [[ ${#shells[@]} -eq 0 ]]; then
        shells=(bash zsh)
    fi

    WORK_DIR="$(mktemp -d "${TMPDIR:-/tmp}/vendor-shell-parsers.XXXXXX")"
    for shell in "${shells[@]}"; do
        vendor_shell "${shell}" "${mode}"
    done
}

main "$@"
