# Working on viya-cli

`viya-cli` is a Go CLI for clinical SAS programming on Viya. These instructions
are for agents editing this repository. For agents operating the installed CLI,
use the [clinical-stats Skill](skills/clinical-stats/SKILL.md).

## Repository map

- `main.go`, `commands.go`, and `api_command.go`: root executable, command
  registration, and the authenticated REST `api` command (raw streaming,
  validated Viya pagination, built-in `--jq`/`--template`). Keep the root build
  and install entry point working.
- `auth.go`, `config.go`, `context.go`: credentials, profile selection, and
  Compute contexts. The official `sas-viya` profile cache is read-only.
- `workflow_command.go`, `workflow.schema.json`, `internal/workflow`: the
  public `workflow check` and `workflow run` commands and the `sas-workflow` v1
  format. `workflow` is the only public multi-step SAS orchestrator and is
  distinct from Studio `.flw` and server-side Job Flow. Job Execution commands
  are registered in `commands.go`.
- `run.go`, `plan_check.go`, `plan_run.go`, `plan_delivery.go`, `session.go`:
  Compute execution, directory preparation, session handling, and workflow
  verification and delivery. `internal/plan` holds the shared internal DAG and
  validation logic used after workflow normalization. `internal/project` holds
  the machine-independent project manifest and storage mapping (including
  segment-based client↔Pod path resolution).
- `batch.go`, `batch_log.go`, `batch_nas.go`, `deliverables.go`, `studio.go`,
  `reports_va.go`, `project_command.go`: Batch file sets, default independent
  SAS log discovery, `--rem-log-path` v2 semantics, deliverables, Studio export,
  the `va` Visual Analytics commands, and the `project` manifest check.
- `program_source.go`, `sdk_adapter.go`, `compute_file_channel.go`: separated
  local-code/derived-Pod/actual-Pod-read source records and SAS-side binding
  preambles; optional candidate-SDK typed Batch receipts/versioned requests,
  bounded Job Execution log reads, and read-only Compute file channel via
  `go.work` validation without a committed `replace`.
- `result.go`, `output.go`, `diagnostics.go`, `evidence.go`, `artifacts.go`,
  `artifactdir.go`: result contracts, log diagnostics (`logLine` vs verified
  source lines), and evidence persistence.
- `runrecord.go`, `recover.go`, `batch_nas.go`, `result.schema.json`: durable
  non-secret run records/checkpoints, read-only recovery bound to the original
  environment/project/backend, Batch project/NAS wiring, and versioned result
  schemas.
- `internal/project/discovery.go`, `internal/project/conflicts.go`: row-free
  CSV/XLSX discovery and resolved path-conflict checks (server/local aliases,
  writers, prefixes).
- Root `*_test.go` files: local HTTP contracts and binary tests.
  `workflow_mock_test.go` provides shared workflow HTTP mocks.
  `workflow_test.go` and `workflow_convergence_test.go` cover conditions,
  acceptance, execution scope, and recovery. `clinical_delivery_test.go`,
  `plan_delivery_test.go`, and `result_contract_test.go` cover delivery gates
  and actual-output schema validation. `synthetic_examples_test.go` exercises
  the synthetic inputs in `examples/`. `skills.go` embeds
  `skills/clinical-stats/`.

## Build and verify

From the repo root, verify the published dependency with
`GOWORK=off go build -mod=readonly .` and `bash scripts/check.sh`. The Linux CI
script sets `GOWORK=off` internally, checks the SDK pin in `go.mod` (currently
`go-viya v1.1.0`), and needs Go, Bash, and `jq`.

For changes that use or affect unpublished SDK capabilities, or modify shared
SDK client or token setup, also verify with the candidate SDK. Use
`go env GOWORK` and
`go list -m -json github.com/dingdayu/go-viya` to confirm that the workspace
selects the intended local SDK checkout. If needed, set up a temporary
workspace using [the candidate SDK instructions](docs/release.md#candidate-development-before-the-sdk-is-published).
With that workspace active, run `go build ./...`, `go vet ./...`, and
`go test -race -cover ./...` directly. Confirm that the relevant candidate-only
tests run rather than skip, and report results for both dependency modes
separately. Keep unpublished SDK capabilities optional so the published SDK
build continues to work until the dependency is upgraded. Keep local `go.work`,
`go.work.sum`, and local SDK replacements out of commits.

Format changed Go files with `gofmt` and run `git diff --check`. See
[CONTRIBUTING.md](CONTRIBUTING.md) for native checks, Issue/PR guidance, and
the difference between mocked, platform, and target Viya verification.

## Contracts and data

- When changing a public command, flag, schema, result field, exit code, or
  recovery behavior, update the relevant tests, examples, both READMEs, and
  Agent references. Keep status, QC, evidence, and deliverables distinct. A
  wait timeout does not prove remote cancellation; recovery must not silently
  submit a second job.
- Use synthetic fixtures and local HTTP mocks by default. Never expose
  credentials, actual tenant URLs, patient data, or production logs in code,
  tests, documentation, issues, or Agent output.
- Get explicit authorization for live Viya checks or access to shared NAS data;
  confirm the target, scope, and any writes. Do not upload study data, edit
  profiles, publish releases, or push tags as part of routine development.
- Use [docs/install.md](docs/install.md) for user setup and
  [docs/release.md](docs/release.md) for maintainer release procedures. Do not
  present a mock test or cross-build as real Viya or Windows acceptance.
