# Working on viya-cli

`viya-cli` is a Go CLI for clinical SAS programming on Viya. These instructions
are for agents editing this repository. For agents operating the installed CLI,
use the [clinical-stats Skill](skills/clinical-stats/SKILL.md).

## Repository map

- `main.go` and `commands.go`: root executable and command registration. Keep
  the root build and install entry point working.
- `auth.go`, `config.go`, `context.go`: credentials, profile selection, and
  Compute contexts. The official `sas-viya` profile cache is read-only.
- `run.go`, `workflow_command.go`, `plan_command.go`, `plan_check.go`,
  `plan_run.go`, `plan_delivery.go`, `session.go`: Compute execution, the
  single-file `workflow` command, the preserved versioned compute-plan DAG,
  directory preparation, SDK Compute file identity/reads, verify-vs-local
  delivery, and recovery. `internal/plan` holds the pure DAG/schema logic;
  `internal/workflow` parses `sas-workflow` v1 and normalizes it into that
  shared plan without a second scheduler; `internal/project` holds the
  machine-independent project manifest and storage mapping (including
  segment-based client↔Pod path resolution). `workflow` and `compute plan` are
  distinct from both Studio `.flw` and server-side Job Flow. Job Execution
  commands are registered in `commands.go`.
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
- Root `*_test.go` files: local HTTP contracts and binary tests. `examples/`
  contains synthetic inputs (`project.yaml`, `workflow.yaml`, `plan.yaml`,
  `plan-reference.yaml`, `raw/`, `expected/`, `sas/`); `skills.go` embeds
  `skills/clinical-stats/`. `synthetic_examples_test.go`,
  `clinical_delivery_test.go`, `workflow_test.go`,
  `plan_delivery_test.go`, and `result_contract_test.go` cover the synthetic
  drill, delivery gates, workflow conditions/status bindings/local delivery,
  run records/recovery, and actual-output schema validation.

## Build and verify

From the repo root, run `GOWORK=off go build -mod=readonly .` and
`bash scripts/check.sh`. The latter is the Linux CI check and needs Go, Bash,
and `jq`. Format changed Go files with `gofmt` and run `git diff --check`.
See [CONTRIBUTING.md](CONTRIBUTING.md) for native checks, Issue/PR guidance,
and the difference between mocked, platform, and target Viya verification.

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
