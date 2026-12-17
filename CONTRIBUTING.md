# Contributing

Start with the [README](README.md) for user behavior, [AGENTS.md](AGENTS.md)
for the repository map and coding instructions, and the
[Code of Conduct](CODE_OF_CONDUCT.md) for community expectations.

## Build and test locally

Clone the repository (or your fork) and run the commands from its root. Go
1.26 is the module minimum; CI uses the toolchain pinned in
[`.github/workflows/ci.yml`](.github/workflows/ci.yml). No Viya account is needed
for local tests.

```bash
git clone https://github.com/dingdayu/viya-cli.git
cd viya-cli
GOWORK=off go build -mod=readonly .
bash scripts/check.sh
git diff --check
```

The CI script uses Bash and `jq` and checks formatting, the released SDK and
module state, vet, and tests with race detection and coverage. On Windows
without Bash, set `$env:GOWORK = 'off'` in PowerShell and run
`go build -mod=readonly .`, `go vet ./...`, and `go test ./...`. The Linux CI
check is still required for a PR. Format only the Go files you changed; update
module dependencies only when the change needs it.

Use synthetic SAS code, temporary directories, and `httptest` for remote API
responses. For a changed command contract, test what the caller observes:
stdout/stderr, JSON, exit code, recorded IDs, files written, and whether a
submission was made. When changing auth, QC, evidence, or recovery, include
the failure or interruption case as well as success. The existing
`binary_regressions_test.go` and `*_contract_test.go` show the patterns.

Report Linux mock tests, native Windows runs, and live Viya checks separately.
A mock cannot validate a site's permissions, API media types, or mounted
paths. Any live check needs an explicitly approved target and scope; use the
[verification matrix](README.md#target-environment-verification-matrix).

## Report an issue or open a PR

- Search [existing issues](https://github.com/dingdayu/viya-cli/issues) first.
  For a new issue, include CLI version, OS and architecture, a sanitized
  command, expected and observed behavior, exit code, and relevant `errorCode`
  or `phase` if present. Use synthetic input and a small redacted excerpt;
  leave out actual tenant URLs, credentials, patient data, and production logs.
- Open a focused PR with the motivation, user-visible behavior, verification
  commands and results, and any target-environment checks still needed.
  Update the relevant schema, tests, examples, both READMEs, and embedded
  Skill/reference whenever their documented contract changes.
- Use Conventional Commits on `main` (`feat`, `fix`, `perf`, `revert`, with
  `!:` or `BREAKING CHANGE:` for breaking changes): release-please derives the
  version bump and [CHANGELOG.md](CHANGELOG.md) entries from them. Do not edit
  release-please-managed changelog sections or push tags by hand. Maintainers
  manage releases through the [release runbook](docs/release.md).

## Source and attribution

The initial tree is a snapshot of `examples/viya-cli` from
[go-viya commit `93648d6`](https://github.com/dingdayu/go-viya/tree/93648d67fd7b095a8ead3bc2fbb1afaa6086090b/examples/viya-cli).
It was exported from the local commit, which was 22 commits ahead of its
tracking branch at migration time. This is a snapshot import; the original
repository retains the earlier commit history. The original MIT license and
copyright notice are in [LICENSE](LICENSE).
