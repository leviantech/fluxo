#!/usr/bin/env bash
# consumer-check.sh <module_path> <version> <import_path>...
#
# Checks that a published version can be fetched and built the way a
# consumer would: in a temporary module, go get <module_path>@<version>
# (retried up to 6 times, RELEASE_RETRY_SLEEP seconds apart, default 20, as
# the module proxy may not have the new tag yet), then build a main package
# that blank-imports every <import_path>.
set -euo pipefail

script_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=scripts/release/lib.sh
. "$script_dir/lib.sh"

if [ $# -lt 3 ]; then
	release_die "usage: consumer-check.sh <module_path> <version> <import_path>..."
fi
module_path=$1
version=$2
shift 2

failed() {
	release_die "$module_path@$version cannot be fetched and built by a consumer"
}

sleep_seconds=${RELEASE_RETRY_SLEEP:-20}
case "$sleep_seconds" in
'' | *[!0-9]*) release_die "RELEASE_RETRY_SLEEP must be a whole number of seconds, not '$sleep_seconds'" ;;
esac
for import_path in "$@"; do
	case "$import_path" in
	'' | *[!A-Za-z0-9._~/-]*) release_die "'$import_path' is not an import path" ;;
	esac
done

work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT
cd "$work" || release_die "cannot enter $work"
export GOFLAGS=-mod=mod GOWORK=off

go mod init releasecheck || failed

attempts=6
attempt=1
until go get "$module_path@$version"; do
	if [ "$attempt" -ge "$attempts" ]; then
		failed
	fi
	printf 'release: go get %s@%s failed (attempt %d of %d), retrying in %ss\n' \
		"$module_path" "$version" "$attempt" "$attempts" "$sleep_seconds" >&2
	attempt=$((attempt + 1))
	sleep "$sleep_seconds"
done

{
	printf 'package main\n\nimport (\n'
	for import_path in "$@"; do
		printf '\t_ "%s"\n' "$import_path"
	done
	printf ')\n\nfunc main() {}\n'
} >main.go

go build ./... || failed
