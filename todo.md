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
- Exclusive/atomic output writes for plans, Studio, VA reports, and skill install.
- Synthetic SAS workflow inputs, schemas, README/SKILL/llms updates, and
  binary-level exit/JSON tests.
- Read-only official `sas-viya` profile cache, `auth status`, endpoint/auth
  grouping, expiry and cross-environment checks.
- Read-only Compute context discovery with priority/ambiguity rules and verified
  session reuse where the deployment exposes a context link.
- Batch return-code semantics, timeout/unknown-state file-set retention, expected
  ODS file collection with hashes, and separate deliverable status.
- Versioned single-file workflow DAG with explicit conditions, named inputs,
  offline preflight, isolated/shared sessions, output conflict checks, and
  failure blocking without resubmission.
- Job Execution request submission (`job execute --request-id`), state update
  cancellation, `logLocation` reads, and request/job/log artifacts.
- Studio `export-code` that never executes or deploys.
- Visual Analytics `va plan/create/preview`: atomic `changeData` template
  derivation, structured binding read-back, limited from-scratch objects,
  `plan --check`, and pending PNG/PDF preview.
- Embedded self-contained `clinical-stats` skill with references, project/user
  installation, idempotency, and conflict protection.
- Versioned CLI packaging with SHA-256, smoke test, and a non-publishing CI
  artifact workflow.
- Project manifest and machine NAS mapping with no-mount reference semantics.
- Batch/file/deliverable, plan preflight, Studio export, and VA report tests.
- Windows CI job (build, vet, tests) alongside the Linux race/coverage check.
- Resolved server/local path-conflict preflight, run-ID output namespaces,
  explicit fixed-reference outputs, per-output macro bindings, and
  empty/corrupt PDF/RTF rejection.
- Workflow execution/log-gate/artifact separation, input-contract gating,
  pod existence handoff, recovery-resource retention, and `--include-output`
  without default raw logs; diagnostics `logLine` vs verified source lines.
- Durable run records/checkpoints before and after remote IDs, actual Batch
  `fileSetId` recording, response-loss `submission_unknown`, read-only
  `recover --run-record` with original environment/project/backend checks and
  local NAS-remap support.
- Formal Batch delivery verification (job/file-set association, expected files,
  independent SAS log, file-set retention), ordinary `--download-only`, and
  project/mount/NAS output-input flag wiring.
- Versioned `result.schema.json` validated against actual mocked outputs;
  row-free project CSV/XLSX discovery; synthetic study reading actual CSV/XLSX
  snapshots with independent expected cells, negative denominator/cell checks,
  negative SAS example, and read-only recovery drill.
- Recovery hardening: zero-request record/environment/backend/project
  validation, per-node plan log/listing persistence and `--include-output`,
  running vs failed-complete statuses, SYSCC/QC-policy reuse with legacy
  no-fabrication, original-vs-observed NAS SHA-256 comparison and first-read
  distinction, truthful artifact-write failure handling.
- Crash-window hardening: pre-POST `submitting` persistence, explicit
  `submission_rejected`, lost/unknown response handling, process-kill recovery
  test, actionable default run-record next step.
- Strict in-pod existence marker parsing (source echo/duplicate/conflict/missing/
  incomplete log blocked), Batch NAS output/log/project path conflict preflight,
  HTML/JSON Job Execution log conservative rejection with documented limitation,
  and SAS `qc.sas` independent raw-denominator/cell comparisons.

- Batch logging convergence: default independent SAS log discovery from
  verified job/file-set metadata (`logFile` or unique `.log`), missing/ambiguous
  formal-delivery failure with kept file set, `--rem-log-path` Batch v2 native
  absolute/bare semantics with mapped/reference-only collection, v1/v2 adapter
  separation, hidden/rejected legacy NAS log flag plus read-only historical
  recovery, and `batch collect --log-file` selection-only behavior.
- Shared segment-based client/Pod path resolution (Windows drive/UNC, Linux NFS,
  nested roots, boundaries, links, spaces/`+`/non-ASCII, conflicts, no mount)
  with per-run SAS-side program path/dir bindings, stale-binding resets on
  reused sessions, and separated local-code/derived-Pod/actual-Pod-read source
  records.
- Candidate SDK protocol integration via temporary `go.work` (strict Batch v1/v2
  media types and typed receipts, bounded Job Execution logs, read-only Compute
  file channel for no-mount declared-output verification/recovery) while keeping
  the committed `go-viya v1.1.0` pin and no local replace.

- Single-file `sas-workflow` v1 command (`workflow check/run`, `--target`) is
  the only multi-step SAS orchestration entry. Covers trigger/skip/blocked/unknown conditions,
  automatic `inputs.from`, rootless status bindings with shared-session resets,
  trusted acceptance, persisted target/acceptance recovery, local delivery,
  strict preflight validation, and directory writability checks.
- Compute file identity full-path vs parent-directory+name deployment support
  with go-viya protocol tests; in-job CLI-managed directory preparation and
  verification for Compute and Batch NAS outputs; verify-vs-`deliver: local`
  separation and read-only recovery with dual hash observations.

## Remaining

- Target-environment verification for the matrix in `README.md` including the
  authorized real-Viya single-file workflow acceptance (full delivery + targeted
  QC rerun + deliberate denominator/artifact negative + local-interrupt
  read-only recovery without resubmission), real Compute parent+name/full-path
  file responses, real SAS `DLCREATEDIR`/`FILEEXIST` directory preparation and
  permissions, `deliver: local` write/recovery, and regressions for official
  cache layout, Compute/Job Execution media types, in-pod existence probe,
  Windows SMB vs Linux NFS same snapshot and cross-client run-ID isolation,
  Batch REST v1/v2 native `logFile`/`listFile`/`outputDir` placement,
  permissions/lockdown, default file-set log discovery, mapped Pod log
  collection, no-mount Compute file-channel behavior, `getGeneratedCode`,
  Visual Analytics operations and async PDF, OpenCode discovery, and
  persisted-record recovery against retained remote IDs.
- Real Batch and Compute mixed-storage handoff: upload program, read raw data
  from NAS, write TFL to NAS, keep the SAS log in the file set. The CLI supports
  discovering/collecting the independent SAS log from verified job/file-set
  metadata and mapping `--rem-log-path` Pod paths, but the actual placement and
  NAS/Batch handoff still require deployment acceptance; Batch execution remains
  separate from single-file workflows.
- Real SAS execution of the synthetic ODS programs and comparison of the same
  synthetic task with official `sas-viya` (error localization, no-resubmit
  recovery, traceable TFL evidence). Local mock/Go checks cover only CLI
  scheduling and evidence contracts.
- Windows native CI runs build, vet, and tests; acceptance of installation and
  a mapped-drive plan run on a real Windows client remains in the deployment
  matrix.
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
