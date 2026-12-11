---
title: "Release chalkos"
description: "How the release pull request, the release workflow and its dry run make and publish a release of chalkos"
---

# Release chalkos

A release of chalkos starts as a pull request that release-please keeps open, and ends with a
tag, a GitHub release and signed downloads: chalkctl, chalkbuild, the installer and their SBOMs.
A release publishes no node images at present. The workflow pushes the images of the flake output
`releaseImages` to the GitHub Container Registry, and that list is empty until a flavorless base
image is published, which is decided later. This page explains each step, the dry run that tries
the build without publishing, and what the repository needs before the first release.
[Releases](../get-started/releases.md) describes what a release publishes from a user's side.

## The release pull request

The workflow `.github/workflows/release.yml` runs
[release-please](https://github.com/googleapis/release-please) on every push to `main`. It reads
the Conventional Commits since the last release and opens or updates the release pull request,
titled `chore(main): release <version>`. The pull request sets the version, adds the release's
section to `CHANGELOG.md`, and changes every line that `release-please-config.json` lists:

| File | What changes |
| --- | --- |
| `version.nix` | The version, which the programs and the release images record. |
| `examples/extensions/flake.nix` | The tag in the URL of the `chalkos` input, `github:chalkos-dev/chalkos/v<version>`. |
| `README.md`, the [quick start](../get-started/quick-start.md), [Release your own images](../build/release-your-images.md), [Releases](../get-started/releases.md) and [Continuous integration](ci.md) | The tag in the commands and files that name a release. |

A line changes when it holds the marker `x-release-please-version`, or when it lies between the
markers `x-release-please-start-version` and `x-release-please-end`. In Markdown the markers are
HTML comments around a code block. A new file that names the release's tag needs the markers and
a line in `extra-files` of `release-please-config.json`. A YAML file takes an entry of the type
`generic`, `{"type": "generic", "path": "<file>"}`, so that release-please changes its marked
lines alone. The check `release-eval` fails when a marked line or block names another x.y.z
version than the release's, such as an earlier release's.

Before 1.0, a `feat` commit or a breaking change raises the minor version and a `fix` the patch
version (`bump-minor-pre-major`). Only `feat`, `fix`, `perf` and `revert` commits and breaking
changes appear in the changelog, and a release needs at least one of them.

release-please labels the pull request `autorelease: pending` and `e2e`. The label `e2e` makes CI
run every end-to-end check on it once it is ready, as
[Continuous integration](ci.md#end-to-end-labels) describes. release-please finds its pull request
by both labels, so keep them on it. The `result` check and a code owner's review then gate the
merge as on any pull request.

The release pull request stays a draft until a release is due, so the pushes to `main` that
rebuild it run only the [draft jobs](ci.md#draft-pull-requests) on it, and no end-to-end check.
release-please opens it as a draft, `draft-pull-request` in `release-please-config.json`, but
leaves a ready pull request ready when it rebuilds it. The release workflow therefore converts the
pull request back to draft after every rebuild, with `gh pr ready --undo` and the release App's
token, which does nothing to a pull request that is already a draft. The App's token matters here
too: a conversion that the workflow's own token makes starts no CI run, so the full run that the
rebuild started would go on.

To release, tick the box "main has settled" in the pull request's description and mark it
"Ready for review", as [Merge and publish](#merge-and-publish) describes. CI then runs every
check, the end-to-end checks of its `e2e` label included, on the rebuilt commit. Any later push to
`main` rebuilds the pull request, clears the box and returns it to draft, so tick the box and mark
it ready again after that rebuild.

release-please's commit is signed off by the release GitHub App's bot, the `signoff` of
`release-please-config.json`. The `dco` job of [Continuous integration](ci.md#pull-requests)
exempts the bot's commits anyway.

## Merge and publish

The release pull request must hold the changes of every pull request merged before it, or the
release's versioned files and changelog miss them. release-please rebuilds it on each push to
`main`, within about a minute, as one commit on `main`'s new tip. `always-update` in
`release-please-config.json` makes it rebuild even when the changelog stays the same, as after a
`docs:` or `ci:` commit; without it the pull request would stay on the older `main`. GitHub
does not run a pull request's checks again when `main` moves, and branch protection does not
require branches to be up to date, so the last green run of the release pull request can belong
to an older `main`. Two things keep such a release pull request from being merged:

- release-please ends the pull request's description with a checkbox, the `pull-request-footer`
  of `release-please-config.json`:

  ```markdown
  - [ ] main has settled: release-please rebuilt this pull request on main's latest commit
  ```

  release-please writes the description again on every rebuild, which clears the box. Ticking it
  edits the description, and the edit runs CI again.
- The CI job `release-pr` runs on the release pull request alone, once it is ready. It reads the
  description from GitHub's API when it runs, not from the event that started it, and fails
  unless three things hold, each with an error that says what to do:

  | Check | Error | What to do |
  | --- | --- | --- |
  | The box is ticked. | `Box not ticked` | Tick it once `main` has settled. |
  | The pull request's head is one commit that release-please made, whose parent is the current tip of `main`. | `Not release-please's commit` or `Older main` | Wait until release-please rebuilds the pull request. |
  | The release workflow's run of the push of `main`'s tip has finished. | `Release workflow not finished` | Wait for that run, then edit the description or re-run the job. |

  A commit of anyone else, such as the merge that "Update branch" adds, fails the second check:
  that merge brings `main`'s changes into the branch but not into the release's versioned files.

Never use "Update branch" on the release pull request; wait until release-please rebuilds it. A
merge queue does not replace this, because it tests the pull request on `main`'s tip but does not
let release-please regenerate its contents.

To merge the release pull request:

1. Wait until `main` has settled: no pull request is about to merge, and the release workflow of
   the last push to `main` has finished, which rebuilt the release pull request and returned it
   to draft.

   ```sh
   gh run list --workflow release.yml --branch main --event push --limit 1
   ```

2. Tick the box "main has settled" in the pull request's description, and mark it "Ready for
   review". Ticking the box first starts one full run rather than two; in the other order, the
   run that "Ready for review" starts fails `release-pr`, and the edit's run cancels it.
3. Wait for `result`.
4. Merge it with "Squash and merge", like any other.

A merge to `main` while the pull request waits rebuilds it, clears the box and returns it to
draft, so start again at step 1. A merge in the minute before release-please rebuilds it is the
one case the checks do not catch, which is why step 1 asks that no pull request is about to merge.

The ruleset on `main` allows squash merges alone and requires signed commits and a linear
history. Every commit of a pull request needs a signature that GitHub verifies, and GitHub signs
the squash commit it makes.
release-please's commit passes, since release-please makes it through GitHub's API, which signs
it as the App's bot. The squash commit's subject is the pull request's title,
`chore(main): release <version>`, which the `pr-title` job accepts. The push to `main` runs the
release workflow again: release-please tags the squash commit `v<version>`, creates the GitHub
release with the changelog as its notes, and relabels the pull request `autorelease: tagged`.
The same run then publishes the release from the tagged commit:

| Job | What it does |
| --- | --- |
| `dispatch` | Sends the repository dispatch `upstream-release` with the release's tag to chalkos-router, chalkos-k8s and chalkos-controller, whose `bump-upstream.yml` opens the pull request that moves each to the release, as [Dependency updates](dependencies.md#releases-reach-the-flavors) describes. It runs beside the other jobs. |
| `plan` | Lists the images of the flake output `releaseImages`, none at present, and fails when `version.nix` or an image's tag is not the release's. |
| `image <name>` | One job per image, skipped while the release has none: builds its OCI layout and its SBOM, `releaseImages.<name>.sbom`, pushes the image with `chalkbuild push` to its repository and tag, signs the digest with `cosign sign`, attests its provenance in the registry, and attaches the SBOM to the digest with `cosign attest --type spdxjson` and with a GitHub SBOM attestation. A KVM image's job also builds its containerDisk, `releaseImages.<name>.containerDisk`, pushes it with `crane push` from the flake's nixpkgs to `<name>-disk` with the same tag, since `chalkbuild push` pushes chalkos images alone, signs it and attests its provenance; it has no SBOM of its own, since it holds the same image. |
| `assets` | Waits for the images, if any. Builds the generic installer, chalkctl and chalkbuild with their SBOMs, `chalkctl.sbom` and `chalkbuild.sbom`, compresses the installer's raw image, adds any images' SBOMs as `<image>.spdx.json`, writes `SHA256SUMS`, signs every file with `cosign sign-blob`, attests their provenance and the programs' SBOMs and uploads them to the release. |
| `notes` | Appends the images' references by digest, when the release has images, and the commands that verify the images and assets to the release's notes. |

Signing is keyless: cosign and the attestations use a certificate that Sigstore issues to the
workflow run, `release.yml` on `refs/heads/main`, so the repository holds no signing key. The
identity is the branch rather than the tag, because the run that publishes is the one that the
merge to `main` starts.

One release workflow runs at a time, and a run that publishes is never cancelled. When a job
fails, use "Re-run failed jobs" on the run: it builds the same commit, pushes the same digests,
uploads the assets again over the old ones and replaces the section of the notes it added
before.

The jobs substitute from the caches what runs on `main` built, and build the rest. They write
nothing to the caches.

## Try a release with a dry run

A dry run builds every image and asset of a ref, and publishes nothing:

```sh
gh workflow run release.yml --ref <branch> -f dry-run=true
```

It runs the jobs of a release from `plan` on, at the ref's commit, without release-please and
without any step that pushes, signs, attests or uploads. The run's summary lists each image's
reference with the digest it would push, each asset with its size and checksum, and each SBOM
with its number of components and how many of them have a licence. The assets, the SBOMs among
them, are the run's artifact `release-assets`, kept for seven days. Run one after a change to
`nix/release.nix`, to the installer or to the workflow, before it reaches a release.

A dispatched run with `dry-run=false` does what a push to `main` does, and fails on any other
branch.

## Publish a release whose run stopped

release-please reports a release as created only in the run that tags it. If that run is cancelled
or fails before `plan`, the release keeps its tag and its GitHub release but no images or assets,
and no later push publishes them. Start the workflow on `main` with the release's tag instead:

```sh
gh workflow run release.yml --ref main -f tag=v0.7.0                  # a dry run of the tag
gh workflow run release.yml --ref main -f tag=v0.7.0 -f dry-run=false # publish it
```

The run skips release-please and runs `plan` and the jobs after it at the tag's commit. `plan`
fails when `version.nix` at the tag names another version. With `dry-run=false`, it also fails
when the run is not on `main`, since the signatures name `release.yml` on `refs/heads/main`, and
when the tag has no GitHub release. The run pushes the same digests the merge's run would have,
uploads the assets over any that are there and replaces the images' section of the notes.

## Before the first release

These settings live in GitHub, not in the repository, so a maintainer makes them once:

1. Create a GitHub App owned by the repository's owner, with no webhook and these repository
   permissions: Contents, Pull requests and Issues, each read and write. Install it on
   `chalkos-dev/chalkos` and on the repositories that build on it: chalkos-router, chalkos-k8s
   and chalkos-controller. release-please acts with the App's token, because a pull request, a
   label or a tag that a workflow's own token creates starts no workflow, and the release pull
   request must run CI. The workflows of [Dependency updates](dependencies.md) use the same App
   for the same reason. The `dispatch` job sends `upstream-release` to the other repositories
   with it, which needs its Contents permission there.
2. Add two repository secrets: `RELEASE_APP_ID`, the App's client ID, and
   `RELEASE_APP_PRIVATE_KEY`, a private key generated for it in PEM form. Without them the release
   workflow fails on every push to `main` with the error `No release App`.
3. Protect `main` with a ruleset: allow squash merges alone, with the default commit message
   "Pull request title and commit details", and require signed commits, a linear history, a code
   owner's review and the status check `result`. Leave "Require branches to be up to date before
   merging" off; the box and `release-pr` guard the release pull request instead.
4. Once a release publishes images, make each package public: the GitHub Container Registry
   creates a package, such as `chalkos/<name>`, private on its first push. Set its visibility to
   public in the package's settings. A later release that adds an image adds a package, which
   needs the same.

The first release is v0.1.0: `.release-please-manifest.json` holds `0.0.0`, which counts as no
release, and `initial-version` in `release-please-config.json` sets the version of the first one.
`bootstrap-sha` limits the first changelog to the commits after the release workflow was added.
release-please reads neither once a release exists, so both may be removed afterwards.

## Check that it worked

The GitHub release lists the installer, the two programs, their SBOMs, `SHA256SUMS` and a
`.sigstore.json` bundle for each, and the SBOMs of the images when the release has any; its notes
then end with the images' references. `cosign verify` and `gh attestation verify` accept each
image and asset, as
[Releases](../get-started/releases.md#download-chalkctl-and-the-installer) shows, `cosign verify-attestation --type
spdxjson` finds each image's SBOM, as
[Fetch and verify an SBOM](../get-started/releases.md#fetch-and-verify-an-sbom) shows, and an anonymous
`docker manifest inspect` or `crane manifest` of each image succeeds once its package is public.
