#!/usr/bin/env bash
# notes.sh <core|agent|mcp> <previous_tag> <version> [core_version]
#
# Prints the Markdown release notes of one module: the install line, the
# required core release (when core_version is given), the commits since
# previous_tag (which may be empty) and, when previous_tag is set and
# REPO_URL is in the environment, a compare link. Run from the repository
# root.
set -euo pipefail

script_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=scripts/release/lib.sh
. "$script_dir/lib.sh"

if [ $# -lt 3 ] || [ $# -gt 4 ]; then
	release_die "usage: notes.sh <core|agent|mcp> <previous_tag> <version> [core_version]"
fi
module=$1
previous_tag=$2
version=$3
core_version=${4:-}

release_check_module "$module"
release_check_repo
if ! release_is_version v "$version"; then
	release_die "version '$version' is not a release version of the form vX.Y.Z"
fi
if [ -n "$core_version" ] && ! release_is_version v "$core_version"; then
	release_die "core version '$core_version' is not a release version of the form vX.Y.Z"
fi
if [ -n "$previous_tag" ] && ! git rev-parse -q --verify "refs/tags/$previous_tag" >/dev/null; then
	release_die "previous tag '$previous_tag' does not exist"
fi

dir="$(release_module_dir "$module")"
module_path="$(release_module_path "$dir")"
prefix="$(release_tag_prefix "$dir")"
tag="${prefix%v}$version"
log="$(release_log "$dir" "$previous_tag" --format='%H %s')"

printf '## Install\n\n    go get %s@%s\n\n' "$module_path" "$version"

if [ -n "$core_version" ]; then
	printf 'Requires %s %s or later.\n\n' "\`$(release_module_path .)\`" "$core_version"
fi

printf '## Changes\n\n'
if [ -z "$log" ]; then
	printf '%s\n' "No changes to this module's files since the previous release."
else
	while IFS= read -r line; do
		hash=${line%% *}
		subject=${line#* }
		printf -- '- %s (%s)\n' "$subject" "${hash:0:7}"
	done <<<"$log"
fi

if [ -n "$previous_tag" ] && [ -n "${REPO_URL:-}" ]; then
	printf '\n**Full changes:** %s/compare/%s...%s\n' "$REPO_URL" "$previous_tag" "$tag"
fi
