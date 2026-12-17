# viya-cli release runbook

Releases are driven by pushes to `main` through
[release-please](https://github.com/googleapis/release-please), not by manually
pushed tags. Release-please owns the release PR, `CHANGELOG.md` entries, the
`vX.Y.Z` tag, and the draft GitHub release. The release workflow builds the
tagged commit once with GoReleaser, signs the archive with Cosign, verifies the
bytes, and publishes the draft as its final step. Release Please still owns
**SDK** releases in `dingdayu/go-viya`; this repository only configures
release-please for the CLI.

## Prepare (maintainers)

1. Confirm go-viya `v1.1.0` resolves from the public module proxy and checksum
   database. In a clean CLI checkout run `GOWORK=off go mod tidy` and review and
   include the resulting SDK checksums. From a fresh clone of that revision,
   run `bash scripts/check.sh` and `GOWORK=off go build .`.
2. Configure the `release-automation` environment:
   - **Deployment branches and tags**: allow only `main`
   - **Required reviewers**: none (release-please runs on every push to `main`)
   - **Environment secrets**: add `RELEASE_PLEASE_PAT` (fine-grained PAT with
     *Contents* and *Pull requests* read/write).

   The secret belongs to this main-only environment, not Repository secrets,
   so a same-repository pull request branch cannot read it by modifying a
   workflow file. The `release-please` job in `release-please.yml` declares
   `environment: release-automation`; the caller maps the secret name and
   GitHub resolves it from the environment. Do not also create a repository
   secret with the same name. A PAT is required instead of `GITHUB_TOKEN` so
   the release PR's events trigger CI; if it expires, the `release-please` job
   fails. The PAT owner must be allowed to create release tags.
3. Configure active GitHub tag rulesets for `v*`: restrict creation to the
   release maintainers, and disallow updates and deletion (including for tag
   creators; use separate rulesets if necessary). Protect `main` with review
   and CI. Configure the `release-signing` environment to allow deployments from
   `main` and require a reviewer. Enable GitHub Release immutability. Confirm
   the workflows are present at the reviewed commit on `main`.
4. Keep commits on `main` in [Conventional Commits](CONTRIBUTING.md) form
   (`feat`, `fix`, `perf`, `revert`; use `!:` or a `BREAKING CHANGE:` footer for
   breaking changes). Release-please derives the version bump and changelog
   sections from them. `.release-please-manifest.json` is bootstrapped at
   `0.0.0`; review the first proposed version and changelog in the release PR.

## Adding a release

1. Merge normal work into `main` with Conventional Commits and keep CI green.
2. Release-please keeps an open **release PR**
   (`chore(main): release X.Y.Z`) updated with the version bump in
   `.release-please-manifest.json` and the `CHANGELOG.md` entries. Its
   `draft: true` and `force-tag-creation: true` settings mean the tag is
   created as soon as the release PR is merged, keeping the release boundary
   stable for the next run.
3. Merge the release PR. The push to `main` starts the `release` workflow:

   | Job | What it does |
   | --- | --- |
   | `release-please` | runs in the main-only `release-automation` environment; creates a **draft** GitHub release and the `vX.Y.Z` tag at the merge commit (skipped for `workflow_dispatch` replay) |
   | `build` | checks out the release commit, verifies the tag resolves to it and is on `main`, runs `scripts/check.sh`, builds the archive **once** (`goreleaser release --clean --skip=publish`), smoke-tests it outside the checkout, and uploads the unsigned bytes |
   | `sign` | runs in the `release-signing` environment; signs the archive with Cosign keyless OIDC, tests that altered bytes and wrong identities are rejected, and uploads the signed bytes |
   | `publish` | downloads the signed artifact, stages it into the existing draft with `scripts/stage-release.sh`, verifies the remote bytes, then runs `gh release edit --draft=false` |

   Nothing is user-visible until the final publish step, so a failed stage
   leaves a draft release rather than a half-published one. The signature's
   certificate identity is the release workflow on `main`:

   ```
   https://github.com/dingdayu/viya-cli/.github/workflows/release.yml@refs/heads/main
   ```

   with issuer `https://token.actions.githubusercontent.com`.

Do not hand-edit release-please release sections in `CHANGELOG.md`, edit the
release assets by hand, or push a `v*` tag by hand.

## Review and verify

Approving the `release-signing` environment for the signing job is the final
pre-publication gate; after approval the workflow stages, verifies, and
publishes automatically. To inspect the unsigned result before approving, open
the run's `unsigned-release` Actions artifact. After publication, download the
assets into an empty directory and verify them with the matching checkout and
Cosign v3.0.5:

```bash
tag=v1.0.0
archive="viya-cli_${tag}_linux_amd64.tar.gz"
commit=$(git rev-parse "refs/tags/$tag^{commit}")
downloads=$(mktemp -d)
gh release download "$tag" --repo dingdayu/viya-cli --dir "$downloads" \
  --pattern "$archive" --pattern "$archive.sha256" --pattern "$archive.sigstore.json" &&
  bash scripts/verify-release.sh "$downloads/$archive" "$tag" "$commit"
```

The verifier checks the certificate identity and issuer, verifies the SHA-256
before extracting, and runs the packaged binary from a temporary directory
(including version, commit, platform, workflow example, and embedded Skill
checks). The [installation instructions](install.md) show how downstream users
download, verify, extract, and install the embedded Skill.

## Recovering a failed release

A failed stage before publication leaves the release as a draft. Recover it
by replaying that tag — do **not** push a new tag, delete the old one, or
hand-edit release-please labels.

**Preferred: replay the workflow for the tag.** Dispatch from `main` so the
certificate identity remains `release.yml@refs/heads/main`. The workflow
definition comes from the ref you dispatch from (`main`), so a fixed pipeline
repairs a tag released by an older definition.

```bash
gh workflow run release.yml -f tag=v1.0.0
# equivalent: Actions → release → Run workflow → branch: main → tag: v1.0.0
```

This skips release-please and repeats the build, sign, and publish steps, all
of which are safe to re-run:

| Stage | Behaviour on a replay |
| --- | --- |
| tag check | verifies the existing tag resolves to the checked-out commit and is on `main`; never moves or deletes it |
| `scripts/check.sh` + goreleaser | reproducible build (`-trimpath`, `mod_timestamp` = commit time, pinned toolchain) |
| smoke test | runs the same archive verification outside the checkout |
| Cosign signing | signs the same bytes under the `release-signing` environment |
| `scripts/stage-release.sh` | reuses the draft, uploads only missing assets, compares existing assets byte-for-byte, and verifies the remote bytes; a differing or public release blocks staging |
| `gh release edit --draft=false` | no-op if the release is already published |

**Re-running the original run** works too — GitHub keeps the outputs of jobs
that succeeded, so `release_created` is still available — but it replays the
**old** workflow definition and only within 30 days of the original run, so it
cannot help when the failure was a pipeline bug.

```bash
gh run rerun <run-id> --failed
```

Do **not** use *Re-run all jobs*: release-please creates no new release on the
second pass (the release PR is already tagged), so `release_created` stays
empty and the `build` job is skipped, leaving the draft stuck.

**If the draft release does not exist at all** (release-please failed before
creating it, or the tag exists but the draft is missing), create the draft at
the existing tag, then replay:

```bash
gh release create v1.0.0 --repo dingdayu/viya-cli --verify-tag --draft \
  --title v1.0.0 --generate-notes
gh workflow run release.yml -f tag=v1.0.0
```

If the tag itself is missing, recover the release-please run that failed before
creating the release; do not create or move a tag by hand. A draft with an
unrecoverable asset mismatch remains unpublished. If the workflow itself is
broken, fix it on `main` and replay from `main`; do not rerun a successful
build after signing or replace a public asset.

## Candidate development before the SDK is published

Use an absolute, disposable workspace outside both checkouts for local tests.
The module's `go.mod` keeps `v1.1.0`; this is a candidate validation only:

```bash
cli=$(pwd)
sdk=/absolute/path/to/go-viya
work=$(mktemp -d)
(
  cd "$work"
  go work init "$sdk" "$cli"
  go work edit -replace="github.com/dingdayu/go-viya@v1.1.0=$sdk"
)
GOWORK="$work/go.work" go vet ./...
GOWORK="$work/go.work" go test -race -cover ./...
GOWORK="$work/go.work" go build -o "$work/viya-cli" .
```

The candidate SDK adds strict versioned Batch request media types and typed
receipts, bounded media-type-aware Job Execution log reads, and read-only
Compute file properties/content reads. The CLI detects these typed SDK methods
at build time; with the pinned v1.1.0 module it falls back to the published
methods and rejects invalid requests locally before any POST. Do not commit a
local `replace` or copy the candidate code into this repository. This workspace
validation cannot generate or validate the public SDK's Go checksums. Target
OpenCode discovery and real Viya integration are separate from archive and
mock acceptance. See the
[target-environment matrix](../README.md#target-environment-verification-matrix).
