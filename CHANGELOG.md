# Changelog

## Unreleased

- Converge public SAS multi-step orchestration on single-file `workflow
  check|run` and update bilingual docs, Skill/references, `llms.txt`, result
  schema, examples, and archive smoke.
- Fix workflow success/condition/acceptance semantics: `.Failed` branches are
  `skipped` by design when upstream succeeded, unknown/running upstream never
  triggers `.Failed` or releases a success dependency, untrusted references
  cannot satisfy dependents/acceptance, explicit acceptance is never silently
  dropped, and delivery write failure stays distinct from byte verification.
- Persist workflow selected steps, target scope, and effective acceptance in run
  records; recovery uses them without requiring the original YAML, does not
  promote partial runs to whole-workflow success, treats skipped diagnostic
  branches as non-failures, and reports limitations for old records lacking
  scope. Add rootless status bindings, case-insensitive step-ID/SAS-name
  validation, strict preflight rejection of duplicate keys/non-string
  variables/multi-document YAML, directory writability probe/`DLCREATEDIR`
  option reset, and `qc-result.csv` generation in the synthetic example.
- Add the single-file `workflow check|run` command (`kind: sas-workflow`,
  `version: 1`, `workflow.schema.json`) normalized into the shared DAG
  scheduler. One file can declare optional study metadata, input snapshots, SAS-side root,
  steps, named outputs, acceptance requirements, and `deliver: local`; no
  separate project/plan file is required. Supports AND-only `depends`
  conditions (`step`, `step.Succeeded`, `step.Failed`), automatic
  `inputs.from` producer edges, SAS-safe step IDs, controlled upstream status
  bindings (`VIYA_STEP_<ID>_EXECUTION`/`_GATE`/`_ARTIFACTS` with stale resets),
  distinct condition/input/unknown/execution failures, diagnostic branches that
  never erase the original failure, isolated/shared sessions, `--target`
  selection, and read-only workflow recovery. `workflow --help` stays concise;
  official Job Flow distinction is documented centrally.
- Fix Compute file identity to accept a full reported path or reported parent
  directory plus one safe file name resolving exactly to the declared file;
  wrong/unsafe identities are still rejected. Add go-viya protocol tests for
  both deployment response shapes while preserving raw `Path`/`Name`.
- Prepare and verify CLI-managed run-specific output directories in-job below
  the declared storage root (SAS `DLCREATEDIR` + `FILEEXIST`/abort; Batch NAS
  preamble detection) without touching fixed/external paths. Separate
  `verify: bytes` from `deliver: local` exclusive artifact writes with delivery
  path/status/source job/session IDs; verify-only stays `verified`. Recovery
  re-reads original resources without resubmitting, saves only verified local
  deliveries, and preserves original+observed hashes on change.
- Update result schema (`workflowCheck`/`workflowRun`, delivery identity
  fields), workflow schema, examples (`workflow.yaml`), bilingual
  READMEs, embedded Skill/references, `llms.txt`, and archive smoke checks.

- Converge Batch logging: `batch run` with no log flags discovers Batch's
  naturally produced independent SAS log from verified job/file-set metadata
  (`logFile` or a unique `.log` member) and preserves it; ambiguous/missing logs
  fail formal delivery and keep the file set. Add `logDiscovery` status/channel/
  byte-verification fields. `batch collect --log-file` now only selects an
  existing file-set log.
- Replace the run-side log override with Batch v2 native `--rem-log-path`
  (absolute Pod path or bare filename relative to the remote output directory;
  bare names do not promise file-set inclusion). An absolute `/pubdata/...`
  log path needs no project mount to submit; collection uses a mapped project
  storage or verified channel and otherwise records reference-only. Add
  `--batch-adapter auto|rest-v1|rest-v2`; v1 requests never carry non-empty v2
  fields and `--list-file`/`--output-dir` select v2. Remove the public NAS log option
  from run/collect surfaces; hidden legacy flags reject new use while historical
  run records with NAS log references still recover read-only.
- Add segment-based client/Pod path resolution shared by `run`, `workflow`,
  and `batch` (Windows drive, UNC, Linux NFS; spaces, `+`, non-ASCII, nested
  roots, boundaries, links, conflicts, no guessed `/pubdata`). Bind per-run
  SAS-side `VIYA_PROGRAM_PATH`/`VIYA_PROGRAM_DIR` plus project/input/output
  bindings with stale-value resets on reused sessions; never override
  `_SASPROGRAMFILE` or inject client paths/autoexec. Source records separate
  local submitted code/hash, derived Pod path, and actual Pod-read source or
  file-set member.
- Integrate the candidate `go-viya` protocol helpers when linked through a
  temporary `go.work` (no committed replace, repository still pins `v1.1.0`):
  strict versioned Batch request media types and typed receipts, bounded
  media-type-aware Job Execution log reads, and a read-only Compute file channel
  for no-mount declared-output verification/recovery with scope, size, media
  type, completeness, format, and SHA-256 checks.
- Add cross-platform path, Batch logging/flag/v2/legacy-recovery, source/hash
  separation, reused-session refresh, and candidate Compute-channel tests; sync
  `result.schema.json` (`reference`/`ambiguous` evidence, `source`,
  `logDiscovery`), bilingual READMEs, embedded Skill references, and `llms.txt`.

- Use an explicit DAG with named inputs, isolated sessions by default, ordered
  shared session groups, offline preflight, and a run that refuses invalid
  graphs or unverifiable required deliveries before submitting.
- Add `internal/plan` and `internal/project`, plus `project check` and
  `project.schema.json`. A project manifest stores
  logical storage names and SAS server roots, never client mounts. Machine
  mappings use `--mount`, `VIYA_CLI_STORAGE_MOUNTS`, or
  `VIYA_CLI_MOUNT_<STORAGE>`; unmapped paths are never probed as `/pubdata`.
- Rename the top-level `reports` command to `va` ("SAS Visual Analytics
  reports"). Resource names and JSON stay `report`/`reportId`.
- Treat SYSCC=4 as a warning instead of a failure; SYSCC=8/12 remains an error.
- Print collected log/listing text on a failed `run` when `--print-log` (or an
  output option that retains it) is active.
- Add a synthetic `prepare -> {table, listing} -> qc` diamond, a no-mount
  reference variant, project/plan schemas, and synthetic SAP/shell/raw/macro
  samples.
- Batch preserves the independent SAS log from the file set as `log.txt`
  (STDOUT/STDERR are not a substitute); `batch collect --job` verifies the job's
  `fileSetId` and records `sourceVerification`.
- Check path conflicts after project/mount resolution on actual SAS-side paths
  and recognized local mount aliases (multiple readers allowed; writers,
  overwrites, case/separator aliases, nested roots, and file/directory prefixes
  rejected). Add per-run output namespaces for CLI-managed plan and Batch
  outputs, explicit `allocation: fixed` reference semantics, per-output macro
  bindings, and empty/corrupt PDF/RTF rejection.
- Separate workflow execution, log gate, and artifact status; block
  consumers on missing/unreadable/invalid/unverified inputs while independent
  branches continue; support verified in-pod existence handoff without calling
  it formal byte delivery; keep sessions with recovery value and preserve the
  original failure reason; include raw logs only with `--include-output`.
- Distinguish diagnostics `logLine` from verified `sourceFile`/`sourceLine`.
- Add durable `run-record.json` before remote resource creation, immediate ID
  updates/checkpoints (including actual created Batch `fileSetId`), response-loss
  `submission_unknown` handling without retry, and read-only
  `recover --run-record` with original environment/project/backend verification
  and optional new local NAS mapping. Formal Batch delivery requires verified
  job/file-set association, expected files, and independent SAS log; add
  `--download-only`, `--project`/`--mount`, `--expect-nas`, and explicit NAS
  log destinations in historical records.
- Add `result.schema.json` versioned result contracts with actual-output tests,
  parseable JSON failure objects, row-free project CSV/XLSX discovery separate
  from path resolution, and a synthetic study using actual snapshots/expected
  structured cells plus negative and recovery drills.
- Harden read-only recovery: validate record version/environment/kind/backend
  and applicable project identity with zero network requests; persist per-node
  plan logs/listings with paths and hashes; honor `--include-output`; separate
  `query_succeeded`/`still_running`/`execution_failed_evidence_complete`/
  `incomplete`/`submission_unknown`; reuse recorded QC policy and SYSCC
  semantics without fabricating legacy QC; preserve original NAS SHA-256 and
  record/compare observed bytes; report artifact write failures truthfully.
- Persist `submitting` before job POSTs for run, workflow steps, Batch run,
  and deployed job execute; classify explicit `submission_rejected` separately
  from `submission_unknown`; keep recovery actionable for default run records.
- Make synthetic `qc.sas` independently recompute table denominators and
  listing cells from raw snapshots and compare actual cells (tamper negatives
  documented); harden no-mount existence markers against source echo,
  duplicate/conflicting/missing markers, and incomplete logs; reject Batch NAS
  output/log path conflicts offline; conservatively reject obvious HTML/JSON
  Job Execution logs and document the pinned-SDK media-type limitation.
- `job execute` records an immediate submission checkpoint and explicit
  `accepted` field; `auth status` adds machine-readable `reason`/`nextStep`.

## v1.0.0-rc.1

- First independent candidate for the SAS Viya CLI. Carries over Compute and
  workflow execution, Batch deliverables, Job Execution, Studio code export,
  Visual Analytics, and the embedded `clinical-stats` skill.
- Batch rejects partial file downloads and preserves the file set and recovery
  IDs. Compute strict QC rejects a typed collection whose reported count
  changes to zero.
- The Linux amd64 archive has a SHA-256 checksum and a Sigstore bundle signed
  by the protected tag's release workflow. Requires go-viya v1.1.0 to build.
