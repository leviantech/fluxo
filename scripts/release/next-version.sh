#!/usr/bin/env bash
# next-version.sh <core|agent|mcp> <auto|patch|minor|major> [version]
#
# Computes the next release of one module from its latest release tag and
# the commits since then. Run from the repository root. On success prints
# module, dir, module_path, tag_prefix, previous_tag, version, tag, bump and
# reason as key=value lines, suitable for $GITHUB_OUTPUT.
set -euo pipefail

script_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=scripts/release/lib.sh
. "$script_dir/lib.sh"

if [ $# -lt 2 ] || [ $# -gt 3 ]; then
	release_die "usage: next-version.sh <core|agent|mcp> <auto|patch|minor|major> [version]"
fi
module=$1
bump=$2
explicit=${3:-}

release_check_module "$module"
case "$bump" in
auto | patch | minor | major) ;;
*) release_die "unknown bump '$bump' (expected auto, patch, minor or major)" ;;
esac
release_check_repo
if [ "$(git rev-parse --is-shallow-repository)" = true ]; then
	release_die "the repository is a shallow clone; fetch the full history and tags first"
fi

dir="$(release_module_dir "$module")"
module_path="$(release_module_path "$dir")"
prefix="$(release_tag_prefix "$dir")"

# A commit is released at most once. A re-run of a run that got past its
# push, or a run queued behind a release, would otherwise tag it again.
head_tags="$(git tag --points-at HEAD)"
while IFS= read -r head_tag; do
	if [ -n "$head_tag" ] && release_is_version "$prefix" "$head_tag"; then
		release_die "HEAD is already released as $head_tag"
	fi
done <<<"$head_tags"

previous_tag="$(release_latest_tag "$prefix")"

die_v2() {
	release_die "$1: Go requires a major version of 2 or more to change the module path to $module_path/v2, which this workflow does not release"
}

# version_gt <a> <b>: true when vX.Y.Z <a> is greater than <b>.
version_gt() {
	local a1 a2 a3 b1 b2 b3
	IFS=. read -r a1 a2 a3 <<<"${1#v}"
	IFS=. read -r b1 b2 b3 <<<"${2#v}"
	[ "$a1" -gt "$b1" ] && return 0
	[ "$a1" -lt "$b1" ] && return 1
	[ "$a2" -gt "$b2" ] && return 0
	[ "$a2" -lt "$b2" ] && return 1
	[ "$a3" -gt "$b3" ]
}

previous_version=""
if [ -n "$previous_tag" ]; then
	previous_version="v${previous_tag#"$prefix"}"
fi

if [ -n "$explicit" ]; then
	if ! release_is_version v "$explicit"; then
		release_die "version '$explicit' is not a release version of the form vX.Y.Z"
	fi
	case "$explicit" in
	v0.* | v1.*) ;;
	*) die_v2 "version $explicit has a major version of 2 or more" ;;
	esac
	if git rev-parse -q --verify "refs/tags/${prefix%v}$explicit" >/dev/null; then
		release_die "tag ${prefix%v}$explicit already exists"
	fi
	if [ -n "$previous_version" ] && ! version_gt "$explicit" "$previous_version"; then
		release_die "version $explicit is not greater than the latest release $previous_tag"
	fi
	version=$explicit
	kind="explicit"
	reason="explicit version $explicit requested"
elif [ -z "$previous_tag" ]; then
	version="v0.1.0"
	kind="initial"
	reason="first release of $module"
else
	IFS=. read -r major minor patch <<<"${previous_version#v}"
	case "$bump" in
	auto)
		hashes="$(release_log "$dir" "$previous_tag" --format=%H)"
		if [ -z "$hashes" ]; then
			release_die "nothing to release: no commits touching $module since $previous_tag"
		fi
		breaking_re='^[A-Za-z]+(\([^)]*\))?!:'
		feat_re='^feat(\([^)]*\))?:'
		breaking=""
		feat=""
		while IFS= read -r hash; do
			subject="$(git log -1 --no-show-signature --format=%s "$hash")"
			body="$(git log -1 --no-show-signature --format=%b "$hash")"
			if [[ $subject =~ $breaking_re ]] || grep -Eq '^BREAKING[ -]CHANGE:' <<<"$body"; then
				breaking=$hash
			elif [[ $subject =~ $feat_re ]]; then
				feat=$hash
			fi
		done <<<"$hashes"
		if [ -n "$breaking" ]; then
			if [ "$major" -ne 0 ]; then
				die_v2 "breaking change since $previous_tag (commit ${breaking:0:7})"
			fi
			kind="minor"
			reason="breaking change since $previous_tag, a minor bump while the major version is 0"
		elif [ -n "$feat" ]; then
			kind="minor"
			reason="feat commit since $previous_tag"
		else
			kind="patch"
			reason="no feat or breaking commit since $previous_tag"
		fi
		;;
	major)
		if [ "$major" -ne 0 ]; then
			die_v2 "major bump from $previous_tag"
		fi
		kind="major"
		reason="major bump requested"
		;;
	*)
		kind=$bump
		reason="$bump bump requested"
		;;
	esac
	case "$kind" in
	patch) version="v$major.$minor.$((patch + 1))" ;;
	minor) version="v$major.$((minor + 1)).0" ;;
	major) version="v1.0.0" ;;
	esac
fi

printf '%s\n' \
	"module=$module" \
	"dir=$dir" \
	"module_path=$module_path" \
	"tag_prefix=$prefix" \
	"previous_tag=$previous_tag" \
	"version=$version" \
	"tag=${prefix%v}$version" \
	"bump=$kind" \
	"reason=$reason"
