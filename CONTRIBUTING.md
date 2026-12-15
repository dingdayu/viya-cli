# Contributing

Keep changes focused and add regressions for changes to command behavior,
evidence, diagnostics, or recovery. Use synthetic fixtures and HTTP mocks for
normal tests. See [SKILLS.md](SKILLS.md) for the CLI contracts and
[CODE_OF_CONDUCT.md](CODE_OF_CONDUCT.md) for community expectations.

1. Format with `gofmt -w .` and tidy with `GOWORK=off go mod tidy`.
2. Run `bash scripts/check.sh` and `git diff --check`.
3. Describe user-visible changes for the maintainers to record in
   [CHANGELOG.md](CHANGELOG.md). See the [release runbook](docs/release.md).

## Source and attribution

The initial tree is a snapshot of `examples/viya-cli` from
[go-viya commit `93648d6`](https://github.com/dingdayu/go-viya/tree/93648d67fd7b095a8ead3bc2fbb1afaa6086090b/examples/viya-cli).
It was exported from the local commit, which was 22 commits ahead of its
tracking branch at migration time. This is a snapshot import; the original
repository retains the earlier commit history. The original MIT license and
copyright notice are in [LICENSE](LICENSE).
