# viya-cli TODO

Remaining work for the clinical-statistics CLI. Only synthetic data and local
mocks belong in this repository.

## Done

- Compute typed log line types (`type:error`/`type:warning`), page-integrity
  checks, SYSCC presence, strict QC, and bounded evidence collection.
- Batch return-code presence, `--expect-file` preflight, and `batch collect`
  recovery without resubmitting.
- `session evidence` recovery and ownership/state-verified `session cleanup`.
- Job Execution request-version snapshots and non-accepted wait failures.
- Auth status readiness split, current-user check, explicit-group cache isolation,
  token/expiry source pairing, and CA coverage for OAuth plus API calls.
- Visual Analytics `changeData` template derivation, structured binding checks,
  `plan --check`, and pending async preview references.
- Exclusive/atomic output writes for workflow, Studio, reports, and skill install.
- Synthetic workflow SAS inputs, schemas, README/SKILL/llms updates, and
  binary-level exit/JSON tests.
- Read-only official `sas-viya` profile cache, `auth status`, endpoint/auth
  grouping, expiry and cross-environment checks.
- Read-only Compute context discovery with priority/ambiguity rules and verified
  session reuse where the deployment exposes a context link.
- Batch return-code semantics, timeout/unknown-state file-set retention, expected
  ODS file collection with hashes, and separate deliverable status.
- Local workflow `validate`/`check`/`run`, path-boundary checks, output conflict
  detection, and shared/isolated session semantics.
- Job Execution request submission (`jobs execute --request-id`), state update
  cancellation, `logLocation` reads, and request/job/log artifacts.
- Studio `export-code` that never executes or deploys.
- Visual Analytics `reports plan/create/preview`: atomic `changeData` template
  derivation, structured binding read-back, limited from-scratch objects,
  `plan --check`, and pending PNG/PDF preview.
- Embedded self-contained `clinical-stats` skill with references, project/user
  installation, idempotency, and conflict protection.
- Versioned CLI packaging with SHA-256, smoke test, and a non-publishing CI
  artifact workflow.
- Batch/file/deliverable, workflow preflight, Studio export, and dashboard tests.

## Remaining

- Target-environment verification for the matrix in `README.md` (official cache
  layout, Compute/Job Execution media types, Batch file-set layout,
  `getGeneratedCode`, Visual Analytics operations and async PDF, OpenCode
  discovery).
- Module-mode release packaging after the matching SDK version is published:
  `MODE=module SDK_VERSION=vX.Y.Z`.
- Model management CLI (AutoML projects, model repository, MAS modules/scoring).
- Optional richer dashboard layouts beyond the approved barChart/pieChart/
  listTable subset, only after target-version verification.

## Constraints

- Keep the runtime Go-only and the CLI agent-safe.
- Add root client methods with `context.Context`, typed responses, and
  operation-specific errors.
- Do not print or store credentials, tokens, tenant URLs, PHI, study data, or
  production logs.
- Keep `README.md`, `README.zh.md`, `SKILLS.md`, `llms.txt`, schemas, and the
  embedded skill aligned when commands or fields change.
