# viya-cli release runbook

Maintainers own the changelog and tags. The first candidate is `v1.0.0-rc.1`;
the stable release will be `v1.0.0` with its own changelog entry and tag. The
tag workflow owns the draft and asset staging. A maintainer publishes the draft
after acceptance and separate publication approval. GoReleaser only builds,
archives, and generates SHA-256. Release Please still owns **SDK** releases in
`dingdayu/go-viya`; no CLI Release Please workflow or PAT is needed.

## Prepare

1. Confirm go-viya `v1.1.0` resolves from the public module proxy and checksum
   database. In a clean CLI checkout run `GOWORK=off go mod tidy` and review and
   include the resulting SDK checksums. From a fresh clone of that revision,
   run `bash scripts/check.sh` and `GOWORK=off go build .`.
2. Configure active GitHub tag rulesets for `v*`: restrict creation to the
   release maintainers, and disallow updates and deletion (including for tag
   creators; use separate rulesets if necessary). Protect `main` with review
   and CI. Configure the `release-signing` environment to allow only `v*` tags
   and require a reviewer. Enable GitHub Release immutability. Confirm the
   workflow is present at the reviewed commit on `main`.
3. Check the exact `## vX.Y.Z` or `## vX.Y.Z-rc.N` changelog heading and notes.
   With tag/push approval, create and push the tag once from the reviewed
   commit using a maintainer credential. The workflow binds the checkout to
   the protected tag and event SHA and checks that it is in `origin/main`.

`release.yml` runs on the tag push itself. Fulcio uses the job workflow ref from
GitHub OIDC, so the expected certificate SAN is exactly
`https://github.com/dingdayu/viya-cli/.github/workflows/release.yml@refs/tags/<tag>`
and the issuer is `https://token.actions.githubusercontent.com`. The build job
has read-only contents permission. Only the signing job has OIDC permission;
only the draft job has Release write permission. Ordinary CI has neither.

## Verify the draft, then publish

Find the draft under [GitHub Releases](https://github.com/dingdayu/viya-cli/releases).
The draft job re-downloads its three assets, compares every byte against the
signing job's artifact, and runs signature, checksum, version, commit,
platform, compute-plan example and embedded Skill checks. The signing job tests
that altered bytes, a different bundle, and wrong repository/workflow/tag
identities are rejected. Use the matching checkout and Cosign v3.0.5 for a
maintainer's independent check:

```bash
tag=v1.0.0-rc.1
archive="viya-cli_${tag}_linux_amd64.tar.gz"
commit=$(git rev-parse "refs/tags/$tag^{commit}")
downloads=$(mktemp -d)
gh release download "$tag" --repo dingdayu/viya-cli --dir "$downloads" \
  --pattern "$archive" --pattern "$archive.sha256" --pattern "$archive.sigstore.json" &&
  bash scripts/verify-release.sh "$downloads/$archive" "$tag" "$commit"
```

The verifier checks identity and SHA-256 before extracting and runs the
packaged binary from a temporary directory. Confirm the three checks and the
expected prerelease flag in the draft. With explicit publication approval,
publish the existing draft using `gh release edit "$tag" --repo
dingdayu/viya-cli --draft=false`. Then download the three files again into an
empty directory from the public release and repeat verification. The
[installation instructions](install.md) show how downstream users
download, verify, extract, and install the embedded Skill.

## Recover the same tag

- For a transient failure, run `gh run rerun <run-id> --failed` on the original
  tag run. If staging failed, retain the successful signed artifact from that
  run; the draft job uploads only missing files and compares existing ones.
  A published release or a differing existing asset blocks staging.
- If an interrupted upload leaves an empty `starter` asset, confirm via the
  Releases API that it belongs to the still-unpublished draft, remove only
  that incomplete asset, and retry staging from the same signed artifact.
  This is a maintainer recovery action. Keep the signed Actions artifact until
  publication; after expiration, a complete draft can still be independently
  verified. A draft with an unrecoverable mismatch remains unpublished.
- Do not rerun successful builds after signing, move the tag, or replace a
  public asset. If the workflow itself is broken at the tag, fix it on `main`
  and use the next approved RC tag. A checkout of the old tag from a workflow
  on `main` does not obtain the old tag's certificate identity.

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
