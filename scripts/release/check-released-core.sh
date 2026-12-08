#!/usr/bin/env bash
# check-released-core.sh <agent|mcp> <core_version>
#
# Checks that a sub-module builds and passes its tests against a released
# core instead of the local one: in a temporary copy of the module, drops the
# replace directive, requires the core at <core_version>, then runs go mod
# tidy, go vet and go test, and fails if the build selected a core other than
# <core_version>. Run from the repository root; the repository's files are
# not modified.
set -euo pipefail

script_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=scripts/release/lib.sh
. "$script_dir/lib.sh"

if [ $# -ne 2 ]; then
	release_die "usage: check-released-core.sh <agent|mcp> <core_version>"
fi
module=$1
core_version=$2

case "$module" in
agent | mcp) ;;
core) release_die "check-released-core.sh checks a sub-module against a released core; core is not a sub-module" ;;
*) release_die "unknown module '$module' (expected agent or mcp)" ;;
esac
if ! release_is_version v "$core_version"; then
	release_die "core version '$core_version' is not a release version of the form vX.Y.Z"
fi
release_check_repo

dir="$(release_module_dir "$module")"
core_path="$(release_module_path .)"

work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT
cp -R "$dir/." "$work/"

failed="$module does not build and pass its tests against the released core $core_version"
export GOFLAGS=-mod=mod GOWORK=off

if ! (
	cd "$work" &&
		go mod edit -dropreplace="$core_path" -require="$core_path@$core_version" &&
		go mod tidy &&
		go vet ./... &&
		go test ./...
); then
	release_die "$failed"
fi

# go mod tidy resolves an import the named core lacks by upgrading the core,
# so the tests may have run against a newer one.
if ! selected="$(cd "$work" && go list -m -f '{{.Version}}' "$core_path")"; then
	release_die "$failed"
fi
if [ "$selected" != "$core_version" ]; then
	printf 'release: %s needs a newer core than %s: the build selected %s\n' \
		"$module" "$core_version" "$selected" >&2
	release_die "$failed"
fi
