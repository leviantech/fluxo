# Releasing

This repository holds three Go modules, released separately:

| Module | Directory | Module path | Tag |
|---|---|---|---|
| core | `.` | `github.com/leviantech/fluxo` | `vX.Y.Z` |
| agent | `agent/` | `github.com/leviantech/fluxo/agent` | `agent/vX.Y.Z` |
| mcp | `mcp/` | `github.com/leviantech/fluxo/mcp` | `mcp/vX.Y.Z` |

Package `rag` is part of the core module and is released with it. Releases
are made by the Release workflow; do not push release tags by hand.

## How to release

Open Actions → Release → Run workflow, choose `main`, and fill in:

- `module`: `core`, `agent` or `mcp`.
- `bump`: `auto` (the default) reads the commits since the module's latest
  tag that touch its files (for core, everything outside `agent/` and `mcp/`;
  merge commits are left out). A breaking change (a subject such as `feat!:`,
  or a body line starting `BREAKING CHANGE:`) gives a minor bump while the
  major version is 0; otherwise a `feat` commit gives a minor bump and
  anything else a patch. With no commits the run stops: there is nothing to
  release. `patch` and `minor` force that bump, even with no commits (but not
  on a commit that is already released); `major`
  goes from v0 to `v1.0.0`. Override `auto` when the commit subjects do not
  describe the change. A module with no release tag yet gets `v0.1.0` unless `version` is set.
- `version`: an exact `vX.Y.Z`, used instead of the computed one. It must be
  greater than the latest tag, not exist yet, and have major version 0 or 1.
- `core_version`: sub-modules only. The core release the module will require;
  empty means the latest core tag.
- `dry_run`: ticked by default, which makes the run a rehearsal: it computes
  and checks everything but pushes and publishes nothing. Untick it to
  publish. A published version cannot be withdrawn, so a real release takes
  this one deliberate step.

Major versions 2 and above need a new module path ending in `/v2`, which the
workflow does not do: it fails on a breaking change or a `major` bump once a
module is at v1.

Run the default rehearsal first and read the run summary: it shows the
module, previous and new tag, bump, reason, core requirement and the release
notes. Then run again with `dry_run` unticked to publish. A dry run works from
any branch; a real release runs only from `main`.

## The first release

1. Release `core` first. The latest core tag, `v0.3.0`, predates `Define`
   and `rag`, which `agent` and `mcp` use.
2. Then release `agent` and `mcp`, each requiring a released core that
   contains what it uses (leave `core_version` empty to take the release made
   in step 1). The run checks this and stops if the module does not build and
   pass its tests against that core, or needs a newer core than that one.
3. Afterwards, update by hand the "no release yet" install notes in
   `README.md`, `agent/README.md`, `mcp/README.md` and `rag/README.md`.

## What a run does

1. Checks out the chosen branch with its full history and tags.
2. Refuses a real release from any other branch.
3. Computes the version and tag (`scripts/release/next-version.sh`). It
   refuses a shallow clone, and a commit that already carries a release tag
   of the module: a commit is released at most once.
4. Sets up Go from the module's `go.mod`, runs `go vet` and `go test -race`
   in the module's directory.
5. Sub-modules only: picks the core version, writes it into the module's
   `require` line (the `replace` directive stays for development; consumers
   ignore it), and checks in a temporary copy without the `replace` that the
   module tidies, vets and passes its tests against that released core, and
   that the build did not select a newer core instead
   (`scripts/release/check-released-core.sh`).
6. Writes the release notes (`scripts/release/notes.sh`) and the run summary.
   A dry run stops here.
7. Commits the sub-module's `go.mod` change, if there is one, as
   `chore(<module>): release <tag>`, creates the annotated tag, and pushes the
   commit and the tag to `main` in one atomic push. It stops before the push
   if any other tracked file changed during the run (for core, if anything
   changed at all).
8. Creates the GitHub release from the notes; only core releases are marked
   as latest.
9. If a commit was pushed, starts Go CI on `main` (a push made with the
   workflow's token does not start other workflows by itself).
10. Fetches and builds the new version from a fresh module, as a consumer
    would (`scripts/release/consumer-check.sh`), retrying while the module
    proxy catches up.

Steps 9 and 10 run whenever the push succeeded, even if step 8 failed; the
run is still marked as failed.

## When it fails

Before the push (steps 1 to 6, and step 7 up to the push), nothing was
published: fix the cause and run the workflow again. The push itself is
atomic: if `main` moved after the run started, it is rejected, nothing is
pushed, and you can run again.

After the push (steps 8 to 10), the tag is public and the Go module proxy may
already have recorded the version, which it keeps forever. Never move or
delete the tag, and never reuse the version.

Never use "Re-run jobs" on a run that got past the push step. A re-run starts
again from the same commit and inputs while the tag it pushed already exists,
so it would release that commit a second time. `next-version.sh` refuses a
commit that already carries a release tag of the module, and a push of an
older commit to `main` is rejected, so such a re-run fails instead of
publishing a duplicate version; but finish the run by hand instead:

- If the GitHub release is missing, create it from the existing tag (title
  `Fluxo <version>`, `fluxoagent <version>` or `fluxomcp <version>`; only core
  is marked as latest), with the release notes shown in the run summary.
- If a commit was pushed (sub-module releases whose `go.mod` changed), start
  Go CI on `main` (Actions → Go CI → Run workflow).
- If the consumer check failed, the module proxy may only be lagging behind:
  wait a few minutes, then run `go get <module path>@<version>` in an empty
  module yourself before you conclude that the release is broken.

If the version is broken, fix it and release a newer patch version; for a
version that must not be used, add a `retract` directive to the module's
`go.mod` in that release, for example `retract v0.4.0 // broken build`.

## Requirements

- The workflow pushes to `main` with its own token (`contents: write`, and
  `actions: write` to start CI). This works because `main` is not protected.
  Branch protection, a tag or branch ruleset that covers `main` or the
  release tags, or an organisation policy that limits the workflow token to
  read access would each make the push step fail.
- Runs never overlap: they share the concurrency group `release`.
- The scripts are tested by the "Release scripts" job of Go CI; locally, run
  `bash scripts/release/release_test.sh` (it needs Git and Go, and no
  network).
