#!/usr/bin/env bash
# shellcheck disable=SC2317,SC2329
# Shared by the release scripts: the module table, tag matching and the
# commit selection. Source it from a script run at the repository root.
# (The directive above is file-wide: these functions are called by the
# scripts that source this file, never here.)
set -euo pipefail

release_xyz='(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)'

release_die() {
	printf 'release: %s\n' "$*" >&2
	exit 1
}

release_check_module() {
	release_module_dir "$1" >/dev/null
}

release_check_repo() {
	if ! git rev-parse --is-inside-work-tree >/dev/null 2>&1; then
		release_die "not inside a git repository"
	fi
	if [ ! -f go.mod ]; then
		release_die "run from the repository root (no go.mod in $(pwd))"
	fi
}

# release_module_dir <module>: the module's directory, relative to the root.
# This is the module table; release_log lists the sub-module directories too.
release_module_dir() {
	case "$1" in
	core) printf '.\n' ;;
	agent) printf 'agent\n' ;;
	mcp) printf 'mcp\n' ;;
	*) release_die "unknown module '$1' (expected core, agent or mcp)" ;;
	esac
}

# release_tag_prefix <dir>: v for the root, <dir>/v for a sub-module.
release_tag_prefix() {
	if [ "$1" = . ]; then
		printf 'v\n'
	else
		printf '%s/v\n' "$1"
	fi
}

# release_module_path <dir>: the module path declared in <dir>/go.mod.
release_module_path() {
	local gomod="$1/go.mod" path
	if [ ! -f "$gomod" ]; then
		release_die "$gomod not found"
	fi
	path="$(awk '$1 == "module" { print $2; exit }' "$gomod")"
	if [ -z "$path" ]; then
		release_die "no module line in $gomod"
	fi
	printf '%s\n' "$path"
}

# release_is_version <prefix> <string>: true when <string> is exactly
# <prefix>X.Y.Z, with no leading zeros and no suffix. <prefix> ends in v.
release_is_version() {
	local re="^$1$release_xyz\$"
	[[ $2 =~ $re ]]
}

# release_latest_tag <prefix>: the highest <prefix>X.Y.Z tag, or nothing.
release_latest_tag() {
	local tags tag
	tags="$(git tag -l --sort=-v:refname "$1*")"
	while IFS= read -r tag; do
		if [ -n "$tag" ] && release_is_version "$1" "$tag"; then
			printf '%s\n' "$tag"
			return 0
		fi
	done <<<"$tags"
}

# release_log <dir> <previous_tag> [git log options...]: the commits that
# count for the module in <dir>, newest first, merges left out. The root
# module leaves out the sub-module directories. With an empty
# <previous_tag> every commit reachable from HEAD counts.
release_log() {
	local dir=$1 range=HEAD
	if [ -n "$2" ]; then
		range="refs/tags/$2..HEAD"
	fi
	shift 2
	if [ "$dir" = . ]; then
		git log --no-merges --no-show-signature "$@" "$range" -- . ':(exclude)agent' ':(exclude)mcp'
	else
		git log --no-merges --no-show-signature "$@" "$range" -- "$dir"
	fi
}
