#!/usr/bin/env bash
# Tests for next-version.sh, notes.sh and check-released-core.sh. Needs bash,
# git and Go; no network: the Go module proxy is a local directory. Every
# repository is built in a temporary directory that is removed on exit.
#
#   bash scripts/release/release_test.sh
set -euo pipefail

script_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
next="$script_dir/next-version.sh"
notes="$script_dir/notes.sh"
check="$script_dir/check-released-core.sh"

work="$(mktemp -d)"
# The Go module cache is read-only.
trap 'chmod -R u+w "$work" 2>/dev/null; rm -rf "$work"' EXIT

# Never depend on the machine's git configuration.
export GIT_CONFIG_NOSYSTEM=1
export GIT_CONFIG_GLOBAL=/dev/null
export GIT_AUTHOR_NAME="Release Test"
export GIT_AUTHOR_EMAIL="release-test@example.test"
export GIT_COMMITTER_NAME="Release Test"
export GIT_COMMITTER_EMAIL="release-test@example.test"
unset REPO_URL

passed=0
failed=0
repos=0
edits=0

pass() {
	passed=$((passed + 1))
	printf 'PASS  %s\n' "$1"
}

fail() {
	failed=$((failed + 1))
	printf 'FAIL  %s\n      %s\n' "$1" "$2"
}

g() {
	git -c commit.gpgsign=false -c tag.gpgsign=false "$@"
}

# new_repo: a fresh repository holding the three modules, with one commit;
# the working directory becomes its root.
new_repo() {
	repos=$((repos + 1))
	local repo="$work/repo$repos"
	mkdir -p "$repo/agent" "$repo/mcp"
	cd "$repo" || exit 2
	g init -q
	printf 'module github.com/leviantech/fluxo\n\ngo 1.25\n' >go.mod
	printf 'module github.com/leviantech/fluxo/agent\n\ngo 1.25\n' >agent/go.mod
	printf 'module github.com/leviantech/fluxo/mcp\n\ngo 1.25\n' >mcp/go.mod
	g add -A
	g commit -q -m "chore: init"
}

# commit_file <path> <subject> [body]: change <path> and commit it.
commit_file() {
	edits=$((edits + 1))
	mkdir -p "$(dirname "$1")"
	printf 'edit %s\n' "$edits" >>"$1"
	g add -- "$1"
	if [ $# -ge 3 ]; then
		g commit -q -m "$2" -m "$3"
	else
		g commit -q -m "$2"
	fi
}

tag() {
	g tag -a "$1" -m "$1"
}

# run_cmd <command...>: runs the command, stdout and stderr to files, and
# sets rc to its exit status.
run_cmd() {
	rc=0
	"$@" >"$work/stdout" 2>"$work/stderr" || rc=$?
}

# expect_ok <description> <expected line>... -- <command...>
# The command must succeed and print every expected line.
expect_ok() {
	local desc=$1 why="" line
	local expected=()
	shift
	while [ $# -gt 0 ] && [ "$1" != "--" ]; do
		expected+=("$1")
		shift
	done
	if [ $# -eq 0 ]; then
		printf 'release_test: expect_ok "%s" has no --\n' "$desc" >&2
		exit 2
	fi
	shift
	run_cmd "$@"
	if [ "$rc" -ne 0 ]; then
		why="exit status $rc: $(tail -n 1 "$work/stderr")"
	else
		for line in ${expected[@]+"${expected[@]}"}; do
			if ! grep -Fxq -- "$line" "$work/stdout"; then
				why="missing line: $line"
				break
			fi
		done
	fi
	if [ -z "$why" ]; then
		pass "$desc"
	else
		fail "$desc" "$why"
	fi
}

# expect_fail <description> <stderr substring> -- <command...>
# The command must exit non-zero, print nothing to stdout, and print the
# substring to stderr.
expect_fail() {
	local desc=$1 want=$2 why=""
	if [ $# -lt 4 ] || [ "$3" != "--" ]; then
		printf 'release_test: expect_fail "%s" is malformed\n' "$desc" >&2
		exit 2
	fi
	shift 3
	run_cmd "$@"
	if [ "$rc" -eq 0 ]; then
		why="exit status 0"
	elif [ -s "$work/stdout" ]; then
		why="stdout not empty: $(head -n 1 "$work/stdout")"
	elif ! grep -Fq -- "$want" "$work/stderr"; then
		why="stderr lacks \"$want\": $(tail -n 1 "$work/stderr")"
	fi
	if [ -z "$why" ]; then
		pass "$desc"
	else
		fail "$desc" "$why"
	fi
}

# --- next-version.sh: core ---

new_repo
tag v0.3.0
commit_file root.txt "feat: x"
expect_ok "core: feat since v0.3.0 gives v0.4.0" \
	module=core dir=. module_path=github.com/leviantech/fluxo tag_prefix=v \
	previous_tag=v0.3.0 version=v0.4.0 tag=v0.4.0 bump=minor \
	-- "$next" core auto

new_repo
tag v0.3.0
commit_file root.txt "fix: x"
commit_file README.md "docs: y"
expect_ok "core: fix and docs since v0.3.0 give v0.3.1" \
	version=v0.3.1 tag=v0.3.1 bump=patch \
	-- "$next" core auto

new_repo
tag v0.3.0
commit_file agent/agent.txt "feat(agent): x"
expect_fail "core: a commit only in agent/ is nothing to release" \
	"nothing to release: no commits touching core since v0.3.0" \
	-- "$next" core auto

new_repo
tag v0.3.0
commit_file root.txt "feat!: x"
expect_ok "core: feat! at major 0 gives a minor" \
	version=v0.4.0 bump=minor \
	-- "$next" core auto

new_repo
tag v0.3.0
commit_file root.txt "fix: x" "BREAKING CHANGE: y"
expect_ok "core: BREAKING CHANGE body at major 0 gives a minor" \
	version=v0.4.0 bump=minor \
	-- "$next" core auto

new_repo
tag v0.3.0
commit_file root.txt "fix(core): x" "Some text.
BREAKING-CHANGE: y"
expect_ok "core: BREAKING-CHANGE body at major 0 gives a minor" \
	version=v0.4.0 bump=minor \
	-- "$next" core auto

new_repo
tag v1.2.3
commit_file root.txt "feat!: x"
expect_fail "core: breaking change at v1 fails naming v2" "v2" \
	-- "$next" core auto
expect_fail "core: major from v1 fails naming v2" "v2" \
	-- "$next" core major
expect_ok "core: minor from v1.2.3 gives v1.3.0" \
	version=v1.3.0 bump=minor \
	-- "$next" core minor
expect_ok "core: patch from v1.2.3 gives v1.2.4" \
	version=v1.2.4 bump=patch \
	-- "$next" core patch

new_repo
tag v0.3.0
# HEAD must move past the tag (a released commit is refused) without a
# commit that counts for core.
commit_file agent/agent.txt "feat(agent): x"
expect_ok "core: major from v0.3.0 gives v1.0.0" \
	version=v1.0.0 tag=v1.0.0 bump=major \
	-- "$next" core major
expect_ok "core: patch with no commits gives v0.3.1" \
	version=v0.3.1 bump=patch \
	-- "$next" core patch
expect_fail "core: auto with no commits is nothing to release" \
	"nothing to release" \
	-- "$next" core auto

new_repo
for t in v0.3.0 v0.10.0 v0.9.0 v0.11.0-rc.1 vfoo agent/v5.0.0; do
	tag "$t"
done
commit_file root.txt "fix: z"
expect_ok "core: latest tag is the highest exact vX.Y.Z" \
	previous_tag=v0.10.0 version=v0.10.1 \
	-- "$next" core auto

# --- next-version.sh: sub-modules ---

new_repo
commit_file agent/agent.txt "feat(agent): x"
for b in auto patch minor major; do
	expect_ok "agent: no tag, bump $b gives the initial v0.1.0" \
		module=agent dir=agent module_path=github.com/leviantech/fluxo/agent \
		tag_prefix=agent/v previous_tag= version=v0.1.0 tag=agent/v0.1.0 bump=initial \
		-- "$next" agent "$b"
done

new_repo
commit_file agent/agent.txt "feat(agent): x"
tag agent/v0.1.0
commit_file agent/agent.txt "fix(agent): x"
commit_file root.txt "feat: y"
expect_ok "agent: a root feat does not count for agent" \
	previous_tag=agent/v0.1.0 version=v0.1.1 tag=agent/v0.1.1 bump=patch \
	-- "$next" agent auto

new_repo
commit_file mcp/mcp.txt "feat(mcp): x"
tag mcp/v0.2.0
commit_file mcp/mcp.txt "feat(mcp): y"
expect_ok "mcp: feat since mcp/v0.2.0 gives mcp/v0.3.0" \
	module=mcp dir=mcp module_path=github.com/leviantech/fluxo/mcp tag_prefix=mcp/v \
	previous_tag=mcp/v0.2.0 version=v0.3.0 tag=mcp/v0.3.0 bump=minor \
	-- "$next" mcp auto

# --- next-version.sh: explicit versions and bad input ---

new_repo
tag v0.3.0
commit_file root.txt "fix: x"
expect_ok "explicit: v0.5.0 over v0.3.0" \
	version=v0.5.0 tag=v0.5.0 bump=explicit \
	-- "$next" core auto v0.5.0
expect_fail "explicit: v0.3.0 already exists" "already exists" \
	-- "$next" core auto v0.3.0
expect_fail "explicit: v0.2.9 is lower than v0.3.0" "not greater than" \
	-- "$next" core auto v0.2.9
for v in 0.5.0 v0.5 v0.5.0-rc.1; do
	expect_fail "explicit: $v is not a release version" "not a release version" \
		-- "$next" core auto "$v"
done
expect_fail "explicit: v2.0.0 fails naming v2" "/v2" \
	-- "$next" core auto v2.0.0
expect_fail "explicit: the bump is still validated" "unknown bump" \
	-- "$next" core huge v0.5.0
expect_fail "unknown module rag" "unknown module" \
	-- "$next" rag auto
expect_fail "unknown bump huge" "unknown bump" \
	-- "$next" core huge

# --- next-version.sh: a released commit is never released again ---

new_repo
commit_file root.txt "feat: x"
tag v0.3.0
for b in patch minor major auto; do
	expect_fail "released: core $b with v0.3.0 on HEAD fails" \
		"HEAD is already released as v0.3.0" \
		-- "$next" core "$b"
done
expect_fail "released: core explicit v0.5.0 with v0.3.0 on HEAD fails" \
	"HEAD is already released as v0.3.0" \
	-- "$next" core auto v0.5.0

new_repo
tag v0.3.0
commit_file agent/agent.txt "feat(agent): x"
tag agent/v0.1.0
expect_fail "released: agent with agent/v0.1.0 on HEAD fails" \
	"HEAD is already released as agent/v0.1.0" \
	-- "$next" agent patch
expect_ok "released: core, tagged on an older commit, still computes" \
	previous_tag=v0.3.0 version=v0.3.1 bump=patch \
	-- "$next" core patch

new_repo
tag v0.3.0
commit_file root.txt "feat: x"
tag v0.4.0-rc.1
expect_ok "released: a non-release tag on HEAD does not block" \
	previous_tag=v0.3.0 version=v0.4.0 bump=minor \
	-- "$next" core auto

# --- next-version.sh: a shallow clone is refused ---

new_repo
tag v0.3.0
commit_file root.txt "fix: x"
commit_file root.txt "fix: y"
g clone -q --depth 1 "file://$PWD" "$work/shallow"
cd "$work/shallow" || exit 2
expect_fail "shallow: a shallow clone is refused" \
	"the repository is a shallow clone; fetch the full history and tags first" \
	-- "$next" core auto

# --- next-version.sh: tags, merges and subjects from the review ---

new_repo
tag v0.3.0
commit_file agent/agent.txt "feat(agent): x"
tag agent/v0.1.0-beta
expect_ok "review: agent with only agent/v0.1.0-beta and core tags is initial" \
	previous_tag= version=v0.1.0 tag=agent/v0.1.0 bump=initial \
	-- "$next" agent auto

new_repo
tag v0.3.0
base="$(git symbolic-ref --short HEAD)"
g checkout -q -b topic
commit_file root.txt "fix: on the branch"
g checkout -q "$base"
# A change on both sides keeps the merge in a path-limited git log.
commit_file README.md "docs: on the base branch"
g merge -q --no-ff -m "feat: merged" topic
expect_ok "review: a feat merge over a fix-only branch gives a patch" \
	version=v0.3.1 bump=patch \
	-- "$next" core auto

new_repo
tag v0.9.0
tag v0.010.0
# git sorts v0.010.0 below v0.9.0 anyway; v1.00.0 sorts above it.
tag v1.00.0
commit_file root.txt "feat: x"
expect_ok "review: v0.010.0 and v1.00.0 are ignored, feat after v0.9.0 gives v0.10.0" \
	previous_tag=v0.9.0 version=v0.10.0 bump=minor \
	-- "$next" core auto

# --- commit subjects are data ---

new_repo
tag v0.3.0
# The subject must reach git unexpanded.
# shellcheck disable=SC2016
subject='fix: handle `$(touch PWNED)` and "quotes"'
commit_file root.txt "$subject"
hash="$(git rev-parse HEAD)"
expect_ok "data: a subject with shell syntax gives a patch" \
	version=v0.3.1 bump=patch \
	-- "$next" core auto
expect_ok "data: notes.sh prints the subject unchanged" \
	"- $subject (${hash:0:7})" \
	-- "$notes" core v0.3.0 v0.3.1
if [ -e PWNED ] || [ -e "$script_dir/PWNED" ] || [ -e "$work/PWNED" ]; then
	fail "data: nothing in the subject ran" "a file PWNED exists"
else
	pass "data: nothing in the subject ran"
fi

new_repo
tag v0.3.0
dash_subject='-n --help: a subject starting with a dash'
commit_file root.txt "$dash_subject"
dash_hash="$(git rev-parse HEAD)"
expect_ok "data: a subject starting with - gives a patch" \
	version=v0.3.1 bump=patch \
	-- "$next" core auto
expect_ok "data: notes.sh prints a subject starting with - unchanged" \
	"- $dash_subject (${dash_hash:0:7})" \
	-- "$notes" core v0.3.0 v0.3.1

# --- notes.sh ---

new_repo
commit_file agent/agent.txt "feat(agent): first"
tag agent/v0.1.0
commit_file agent/agent.txt "feat(agent): add a thing"
feat_hash="$(git rev-parse HEAD)"
commit_file root.txt "feat: a core thing"
commit_file agent/other.txt "fix(agent): repair a thing"
fix_hash="$(git rev-parse HEAD)"

expect_ok "notes: install, requires, changes and compare link" \
	"## Install" \
	"    go get github.com/leviantech/fluxo/agent@v0.2.0" \
	"Requires \`github.com/leviantech/fluxo\` v0.4.0 or later." \
	"## Changes" \
	"- feat(agent): add a thing (${feat_hash:0:7})" \
	"- fix(agent): repair a thing (${fix_hash:0:7})" \
	"**Full changes:** https://example.test/o/r/compare/agent/v0.1.0...agent/v0.2.0" \
	-- env REPO_URL=https://example.test/o/r "$notes" agent agent/v0.1.0 v0.2.0 v0.4.0
out="$work/notes.md"
cp "$work/stdout" "$out"
bullets="$(grep -c '^- ' "$out" || true)"
if [ "$bullets" != 2 ]; then
	fail "notes: one bullet per considered commit" "$bullets bullets"
elif grep -q 'a core thing' "$out"; then
	fail "notes: one bullet per considered commit" "the root commit is listed"
elif [ "$(grep '^- ' "$out" | head -n 1)" != "- fix(agent): repair a thing (${fix_hash:0:7})" ]; then
	fail "notes: one bullet per considered commit" "not newest first"
else
	pass "notes: one bullet per considered commit, newest first"
fi

run_cmd env REPO_URL=https://example.test/o/r "$notes" agent agent/v0.1.0 v0.2.0
if [ "$rc" -ne 0 ]; then
	fail "notes: no Requires line without core_version" "exit status $rc"
elif grep -q 'Requires' "$work/stdout"; then
	fail "notes: no Requires line without core_version" "Requires line printed"
else
	pass "notes: no Requires line without core_version"
fi

run_cmd "$notes" agent "" v0.1.0
if [ "$rc" -ne 0 ]; then
	fail "notes: no compare link with no previous tag and no REPO_URL" "exit status $rc"
elif grep -q 'Full changes' "$work/stdout"; then
	fail "notes: no compare link with no previous tag and no REPO_URL" "compare link printed"
elif ! grep -q '^- feat(agent): first ([0-9a-f]\{7\})$' "$work/stdout"; then
	fail "notes: no compare link with no previous tag and no REPO_URL" "first commit not listed"
else
	pass "notes: no compare link with no previous tag and no REPO_URL"
fi

run_cmd env REPO_URL=https://example.test/o/r "$notes" agent "" v0.1.0
if [ "$rc" -eq 0 ] && ! grep -q 'Full changes' "$work/stdout"; then
	pass "notes: no compare link with no previous tag"
else
	fail "notes: no compare link with no previous tag" "exit status $rc or compare link printed"
fi

tag agent/v0.2.0
expect_ok "notes: no commits gives the No changes line" \
	"No changes to this module's files since the previous release." \
	-- "$notes" agent agent/v0.2.0 v0.2.1
if grep -q '^- ' "$work/stdout"; then
	fail "notes: no bullets with no commits" "a bullet printed"
else
	pass "notes: no bullets with no commits"
fi

# --- check-released-core.sh ---

# A core at the root with tags v0.1.0 (no package rag) and v0.2.0 (with rag),
# both served by a file:// module proxy, and a sub-module mcp/ importing rag.
new_repo
printf 'module example.com/core\n\ngo 1.21\n' >go.mod
printf 'package core\n' >core.go
g add -A
g commit -q -m "feat: core"
tag v0.1.0
mkdir rag
printf 'package rag\n\nfunc Name() string { return "rag" }\n' >rag/rag.go
g add -A
g commit -q -m "feat: rag"
tag v0.2.0
printf 'module example.com/core/mcp\n\ngo 1.21\n\nrequire example.com/core v0.2.0\n\nreplace example.com/core => ../\n' >mcp/go.mod
printf 'package mcp\n\nimport "example.com/core/rag"\n\nfunc Use() string { return rag.Name() }\n' >mcp/mcp.go
g add -A
g commit -q -m "feat(mcp): use rag"
proxy="$work/proxy/example.com/core/@v"
mkdir -p "$proxy"
for v in v0.1.0 v0.2.0; do
	g archive --format=zip --prefix="example.com/core@$v/" -o "$proxy/$v.zip" "$v" -- . ':(exclude)agent' ':(exclude)mcp'
	g show "$v:go.mod" >"$proxy/$v.mod"
	printf '{"Version":"%s","Time":"2026-01-01T00:00:00Z"}\n' "$v" >"$proxy/$v.info"
	printf '%s\n' "$v" >>"$proxy/list"
done
gocheck() {
	env GOENV=off GOTOOLCHAIN=local GOPROXY="file://$work/proxy" GOSUMDB=off \
		GOPRIVATE='' GONOPROXY='' GONOSUMDB='' GOMODCACHE="$work/gomodcache" "$check" "$@"
}

if ! command -v go >/dev/null 2>&1; then
	fail "core check: go is installed" "go not found in PATH"
else
	run_cmd gocheck mcp v0.1.0
	want="release: mcp needs a newer core than v0.1.0: the build selected v0.2.0"
	if [ "$rc" -eq 0 ]; then
		fail "core check: a core lacking an imported package fails" "exit status 0"
	elif ! grep -Fxq -- "$want" "$work/stderr"; then
		fail "core check: a core lacking an imported package fails" "stderr lacks \"$want\": $(tail -n 1 "$work/stderr")"
	else
		pass "core check: a core lacking an imported package fails"
	fi
	expect_ok "core check: the core that has the package passes" \
		-- gocheck mcp v0.2.0
fi

printf '\n%d passed, %d failed\n' "$passed" "$failed"
if [ "$failed" -ne 0 ]; then
	exit 1
fi
