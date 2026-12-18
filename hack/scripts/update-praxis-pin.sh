#!/usr/bin/env bash
# Bump the praxis gateway-controller Go module pin to the tip of its branch and
# regenerate the CRDs/RBAC derived from it ("make manifests").
#
# The go.mod version is the single pin for both the embedded Praxis core code
# and its generated manifests. gateway-controller publishes no release tags, so
# Dependabot never proposes bumps for its pseudo-version; this script (run by
# .github/workflows/update-praxis-pin.yml, or "make update-praxis-pin") does.
#
# In GitHub Actions, writes outputs updates-needed, old-version and
# new-version. Exits 0 without changes when the module is not a dependency or
# is already at the tip.
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
PROJECT_ROOT="$(cd "${SCRIPT_DIR}/../.." && pwd)"

PRAXIS_MODULE="${PRAXIS_MODULE:-github.com/praxis-proxy/gateway-controller}"
PRAXIS_BRANCH="${PRAXIS_BRANCH:-main}"

write_output() {
    local key="$1" value="$2"
    if [[ -n "${GITHUB_OUTPUT:-}" ]]; then
        echo "${key}=${value}" >> "${GITHUB_OUTPUT}"
    fi
}

module_version() {
    go list -m -f '{{.Version}}' "${PRAXIS_MODULE}"
}

# Git ref for a module version: the commit prefix of a pseudo-version
# (v0.0.0-20261214124137-7df5c68b674e), or the version itself for a tag.
version_ref() {
    local version="$1" suffix="${1##*-}"
    if [[ "${suffix}" =~ ^[0-9a-f]{12}$ ]]; then
        echo "${suffix}"
    else
        echo "${version}"
    fi
}

cd "${PROJECT_ROOT}"

if ! old_version="$(module_version 2>/dev/null)" || [[ -z "${old_version}" ]]; then
    echo "${PRAXIS_MODULE} is not a dependency in go.mod; nothing to bump"
    write_output "updates-needed" "false"
    exit 0
fi

# A replace directive means the pin is managed by hand (e.g. a local checkout
# during development); bumping the required version would not change the build.
if [[ -n "$(go list -m -f '{{if .Replace}}replaced{{end}}' "${PRAXIS_MODULE}")" ]]; then
    echo "${PRAXIS_MODULE} has a replace directive in go.mod; refusing to bump" >&2
    exit 1
fi

echo "Current ${PRAXIS_MODULE} version: ${old_version}"
go get "${PRAXIS_MODULE}@${PRAXIS_BRANCH}"
new_version="$(module_version)"

if [[ "${new_version}" == "${old_version}" ]]; then
    echo "${PRAXIS_MODULE} is already at the tip of ${PRAXIS_BRANCH} (${old_version})"
    write_output "updates-needed" "false"
    exit 0
fi

echo "Bumped ${PRAXIS_MODULE}: ${old_version} -> ${new_version}"
go mod tidy
make manifests

write_output "updates-needed" "true"
write_output "old-version" "${old_version}"
write_output "new-version" "${new_version}"
write_output "compare-url" "https://${PRAXIS_MODULE}/compare/$(version_ref "${old_version}")...$(version_ref "${new_version}")"
