---
title: "Dependency updates"
description: "How Renovate, the fixup workflow and the weekly flake update keep the Go modules, the actions and the flake's inputs up to date, and how a release reaches the flavors"
---

# Dependency updates

Renovate and two workflows keep chalkos's dependencies current. Renovate opens a pull request per
group of dependencies each Monday: the Go modules, the Go release and the GitHub Actions. The
workflow `renovate-fixup.yml` then sets what Nix
derives from Renovate's change, and the workflow `update-nixpkgs.yml` updates `flake.lock`, which
Renovate leaves alone. Every update reaches `main` as a pull request that CI checks like any
other, as [Continuous integration](ci.md) describes.

## Renovate's groups

`.github/renovate.json5` configures Renovate. It runs three managers: `gomod` for `go.mod`,
`github-actions` for the workflows and `.github/actions/`, and a regular-expression manager for
Hestia's `version` input beside its action. The `nix` manager and every other one stay off.

Renovate works on Monday before 06:00 Europe/Berlin. Each group is one pull request on the branch
`renovate/<group>`, labelled `dependencies`. Its commits are Conventional Commits: `deps:` for what chalkos ships, the Go modules, and
`ci(deps):` for actions. release-please makes a patch release for `deps:`
commits and lists them under Dependencies; `ci(deps):` commits change nothing chalkos ships and
release nothing. Branch protection does not require a pull request to be up to date with
`main`, so Renovate rebases one only when it conflicts with `main`, such as on `go.sum` or the
vendor hash after another update merged, and otherwise it merges as it is. Renovate lists every pending and open update on its Dependency
Dashboard, an issue it keeps open.

| Group | What it updates | Labels | Merge |
| --- | --- | --- | --- |
| `github-actions` | The actions' patch and minor releases and digests, which stay pinned by digest with the version as a comment, except those of `github-actions-release` | `dependencies` | automerge |
| `github-actions-release` | The patch and minor releases and digests of the actions that run in the release jobs holding `id-token: write`: those of the `nix` composite action and Hestia's `version` input, `sigstore/cosign-installer`, `actions/attest`, `actions/attest-build-provenance`, `actions/checkout`, `actions/upload-artifact` and `actions/download-artifact` | `dependencies` | by hand |
| `go-x` | The modules `golang.org/x/*` | `dependencies` | by hand |
| `go-deps` | Every other Go module's patch and minor releases and pseudo-versions | `dependencies` | by hand |
| `go-toolchain` | The `go` directive and the `toolchain` line of `go.mod` | `dependencies`, `e2e` | by hand |

Renovate proposes a release of an action or a Go module only once it is seven days old,
`minimumReleaseAge` in `.github/renovate.json5`. A compromised release is usually found and
withdrawn within that time, before Renovate opens a pull request for it. A security update does
not wait, as the next section describes, and neither does a patch release of Go: Renovate
proposes it as soon as it sees it, on any day. Go's patch releases fix the security issues of the
standard library, which govulncheck fails on once their advisories are out. A minor release of Go
waits seven days and comes on Monday, like a module's.

A major release of an action gets a pull request of its own, outside its group, and never merges
by itself. A major release of a Go module waits on the Dependency Dashboard under "Pending
Approval", since its API change usually needs the code ported. Tick its box to have Renovate open
a pull request with the import paths rewritten to the new major, then port the code on that
branch, or open your own pull request and close Renovate's. Indirect Go modules follow from
`go mod tidy`, which Renovate runs after each change of `go.mod`.

The Connect code generator, protoc-gen-connect-go, is not a Go module of `go.mod`: the flake
builds it from a pinned connect-go release in `nix/packages/protoc-gen-connect-go.nix`, for the
dev shell and the `api-generated` check. When Renovate updates `connectrpc.com/connect/v2`, set
the same version there, take `hash` and `vendorHash` from the errors of the next build, and run
`buf generate` in the dev shell.

The label `e2e` runs every end-to-end check on the pull request. The Go release changes chalkd and
every program in the images, so its pull request carries the label from the start.

## Security updates

An update that fixes a known vulnerability does not wait for Monday. Renovate reads the
vulnerabilities of the Go modules and the actions from the repository's Dependabot alerts and from
the [OSV](https://osv.dev/) database, and opens a pull request for each fixed version at any time,
outside its group, labelled `dependencies` and `security`. Its title ends with `[SECURITY]`. It
merges like the group it leaves: an action's fix of the `github-actions` group by itself once CI
passes, every other fix by hand.
`vulnerabilityAlerts` in `.github/renovate.json5` sets this.

govulncheck in CI fails when the code calls a vulnerable function, often before Renovate's pull
request arrives. Fix it by updating the module to the fixed version the job prints, then setting
the vendor hash:

```sh
go get golang.org/x/net@v0.60.0
go mod tidy
nix run .#update-vendor-hash
nix run .#govulncheck
```

A vulnerability of the standard library names the Go release that fixes it, such as
`Found in: net/http@go1.27.4, Fixed in: net/http@go1.27.5`. Renovate's `go-toolchain` group
proposes that patch release on the day Renovate sees it. To fix it before that, move the `go`
directive by hand, update go-overlay when it lacks the release, and commit the change as
`deps: update Go to 1.27.5` in a pull request labelled `e2e`:

```sh
sed -i 's/^go .*/go 1.27.5/' go.mod
nix flake update go-overlay
nix run .#update-vendor-hash
nix run .#govulncheck
```

## Automerge

Only the `github-actions` group merges by itself, and only with every check green. Renovate
enables GitHub's auto-merge on the pull request, with a squash merge, so GitHub merges it once
the checks that branch protection requires pass. Where GitHub's auto-merge is unavailable, as
while the repository setting "Allow auto-merge" is off, Renovate merges the pull request itself
on a later run, once every check of the branch has passed. A pull request with a failed or
pending check, or with no check at all, stays open.

The release workflow's `image` and `assets` jobs hold `id-token: write`, which lets any step in
them sign an image or a binary as `release.yml@refs/heads/main`, the identity users verify. An
update of an action that runs in those jobs therefore goes to the `github-actions-release` group,
which a maintainer merges after reading the action's diff. When an action is added to either
job, add it to that group's `matchDepNames` too.

GitHub's auto-merge waits only for the required checks. With "Allow auto-merge" on and no
required check, GitHub merges an action's pull request at once, before CI finishes. Turn the
setting on only together with a branch protection rule or ruleset on `main` that requires the
check `result`.

## The renovate check

The check `renovate`, in the fast tier, runs `renovate-config-validator --strict` on the
configuration, and on the example configuration of the guide
[Release your own images](../build/release-your-images.md).

## The fixup workflow

Renovate changes `go.mod` and `go.sum`, but not the hashes Nix derives from them,
so the builds of its pull request would fail. The workflow `.github/workflows/renovate-fixup.yml`
runs on every push to a `renovate/` branch whose latest commit is Renovate's, compares the branch
with `main`, and fixes what the change needs:

| Changed against `main` | Fix | Commit |
| --- | --- | --- |
| `go.mod` or `go.sum` | `nix flake update go-overlay` when go-overlay lacks the Go release `go.mod` names, then `nix run .#update-vendor-hash` | `build(deps): update go-overlay for Go <version>`, `build(deps): update the vendor hash` |

go-overlay adds a Go release within hours of its publication, so its update in a Go pull request
holds the release Renovate proposes. The workflow commits each fix as the release GitHub App's
bot, signed off by the bot. `.github/scripts/push-signed.sh` then makes each commit again on the
branch through GitHub's GraphQL API, `createCommitOnBranch`, with the App's token. GitHub
authors such a commit as the bot and signs it, so it passes the ruleset's
[signature check](conventions.md#signed-commits), and CI runs on it; a commit pushed with a
workflow's own token starts no workflow. A push of the bot's own commits, or
of a person's, runs nothing, so the workflow does not loop. Renovate's configuration ignores the
bot's commits in `gitIgnoredAuthors`, so Renovate still rebases the branch. A rebase replaces the
branch with a new commit of Renovate's, and the workflow fixes it again.

Renovate's commits carry no sign-off. The `dco` job of
[Continuous integration](ci.md#pull-requests) exempts them, and the bot's.

## The weekly flake update

The workflow `.github/workflows/update-nixpkgs.yml` runs each Monday at 04:00 UTC. It runs
`nix flake update`, which moves every input of `flake.lock` to its newest revision: nixpkgs,
go-overlay with the inputs it brings, and bombon, which builds the SBOMs. Updating them together
keeps go-overlay's list of Go releases current for the next Go update, and makes one pull request
a week. A change of nixpkgs
can change how Nix fetches the Go modules, so the workflow runs `update-vendor-hash` after it.

When anything changed, the workflow commits it as `deps: update the flake inputs`, signed
off by the App's bot, and makes the commit through GitHub's API like the fixup workflow, on a
branch of the run that starts at `main`. It then moves `bot/update-flake-lock` to that commit,
replacing what the branch held, deletes the run's branch, and opens a pull request labelled
`dependencies` and `e2e`, or updates the open one. Its description lists each input's old and new
revision. A week with no change leaves the branch and the pull request alone.

A newer nixpkgs can make an image outgrow its size ceiling, and the `image-size` check then fails
the pull request. The workflow never raises a ceiling: a person decides whether to raise it in a
commit of its own on the branch or to hold the update. The next week's run replaces the branch,
so merge or carry over such a commit before then.

Start the workflow by hand with `dry-run` to list the changes in the run's summary without pushing
anything:

```sh
gh workflow run update-nixpkgs.yml -f dry-run=true
```

## The vendor hash

Every Go program of chalkos shares one download of the Go modules, a fixed-output derivation whose
hash is `vendorHash` in `nix/overlay/build-go-program.nix`. A change of `go.mod` or `go.sum`
changes the download, so the hash must change with it:

```sh
nix run .#update-vendor-hash
```

The app sets `vendorHash` to `lib.fakeHash`, builds the module download, which fails with the
hash it got, and writes that hash back. The fake hash forces the download: a download of the old
hash already in the store would otherwise pass for the new one. A second run changes nothing.
When the build fails for another reason, the app restores the old hash and prints the build's
log. It needs network access to the Go module proxy.

## Releases reach the flavors

chalkos-router, chalkos-k8s and chalkos-controller build on chalkos, and chalkos-k8s on
chalkos-router too. Each pins its upstream to a release: go.mod requires it and a flake input
names its tag. No Renovate rule moves those pins. A release moves them instead.

Once release-please has created a chalkos release, the `dispatch` job of `release.yml` sends the
repository dispatch `upstream-release`, with the payload `dependency: chalkos` and the release's
tag, to the three repositories. It runs beside the image builds, as the dependents need only the
tag. chalkos-router's release workflow sends the same event to chalkos-k8s. In each dependent the
workflow `bump-upstream.yml` runs `.github/scripts/bump-upstream.sh`, which:

1. points the flake input at the tag and locks it with `nix flake update <input>`;
2. runs `go get github.com/chalkos-dev/<dependency>@<tag>` and `go mod tidy`;
3. moves any other chalkos-dev input to the version go.mod now requires, so a chalkos-router
   release that requires a newer chalkos moves chalkos-k8s's `chalkos` input with it;
4. sets the vendor hash with the repository's `vendor-hash.sh`;
5. runs `nix run .#generate` when the flake has that app, as chalkos-controller's does for its
   CRDs and API reference.

The dependents build with chalkos's Go: their `pkgs.chalkos.go` comes from chalkos's overlay,
which builds the release chalkos's `go.mod` names. The script pins the flake input before `go get`,
so `go get` runs with that Go, and raises the dependent's `go` directive to the one chalkos's
`go.mod` requires. A Go update of chalkos therefore reaches the dependents with chalkos's next
release, and Renovate leaves their `go` directive alone. Raising it by hand before that release
fails their Nix builds, which run with `GOTOOLCHAIN=local` and the older Go of the pinned chalkos:
`go: go.mod requires go >= 1.27.5 (running go 1.27.4; GOTOOLCHAIN=local)`.

The workflow commits the result as `deps: update chalkos to v0.33.0`, signed by the release App's
bot through GitHub's API, on the branch `deps/chalkos-v0.33.0`. It opens the pull request
labelled `dependencies` and closes the open pull request of an older release of the same
dependency. A maintainer merges it, and the `deps:` type makes release-please release the
dependent. The chain goes on from there: chalkos-router's release then reaches chalkos-k8s.

Start the workflow by hand in a dependent when a dispatch was lost. An empty tag takes the
upstream's newest release:

```sh
gh workflow run bump-upstream.yml -R chalkos-dev/chalkos-k8s -f dependency=chalkos -f tag=v0.33.0
```

## Install Renovate

Renovate runs as the Mend Renovate GitHub App, which a maintainer installs once:

1. Install the [Mend Renovate App](https://github.com/apps/renovate) and give it access to
   `chalkos-dev/chalkos` alone.
2. Renovate reads `.github/renovate.json5` from `main` and runs once the file is there. Its
   first run opens the Dependency Dashboard issue, which lists the updates as awaiting the
   schedule until the next Monday morning. Tick an update's box on the dashboard to have
   Renovate open its pull request at once.
3. To let actions merge without a person, require the check `result` on `main` in a branch
   protection rule or ruleset, then turn on "Allow auto-merge" in the repository's settings. In
   that order: see [Automerge](#automerge).

The fixup and flake workflows act with the release GitHub App, from the secrets `RELEASE_APP_ID`
and `RELEASE_APP_PRIVATE_KEY`, as [Release chalkos](releasing.md#before-the-first-release)
describes. The App's bot authors their commits.
