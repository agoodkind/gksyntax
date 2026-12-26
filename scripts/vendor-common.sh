# Functions that the vendoring scripts share. Source this file from bash.

# manifest_value prints the value of one key=value line in a manifest. A
# missing key is an error, and the run stops with the manifest path and key.
manifest_value() {
    local manifest="$1"
    local key="$2"
    local line
    while IFS= read -r line || [[ -n "${line}" ]]; do
        if [[ "${line}" == "${key}="* ]]; then
            printf '%s\n' "${line#"${key}="}"
            return 0
        fi
    done <"${manifest}"
    echo "${0##*/}: ${manifest} has no ${key}= line" >&2
    return 1
}

# upstream_git runs git without the global and system configuration. Hooks,
# line-ending conversion, and filters from a maintainer's configuration then
# cannot alter the checked-out upstream bytes that the scripts vendor.
upstream_git() {
    GIT_CONFIG_GLOBAL=/dev/null GIT_CONFIG_NOSYSTEM=1 git "$@"
}

# fetch_upstream checks out one commit of an upstream repository into a new
# directory and verifies that the checked-out commit is the pinned one.
fetch_upstream() {
    local repository="$1"
    local commit="$2"
    local checkout="$3"
    upstream_git -c init.defaultBranch=main init --quiet "${checkout}"
    upstream_git -C "${checkout}" fetch --quiet --depth 1 "${repository}" "${commit}"
    upstream_git -C "${checkout}" -c advice.detachedHead=false checkout --quiet FETCH_HEAD
    local fetched
    fetched="$(upstream_git -C "${checkout}" rev-parse HEAD)"
    if [[ "${fetched}" != "${commit}" ]]; then
        echo "${0##*/}: ${repository} checked out ${fetched}, expected ${commit}" >&2
        return 1
    fi
}
