# Command reference

Use `-o json` where the installed command's help supports it. Raw file streams
are not structured results. On action results, check `status`, `qc.status`,
evidence and deliverables where present, then `errorCode` and `phase` on failure.
`ok` alone is not proof of completed execution or review.

| Command | Purpose |
| --- | --- |
| `auth status [--check]` | Read-only profile/endpoint/auth/expiry summary; `--check` uses `@currentUser` |
| `compute contexts` | Read-only Compute context discovery |
| `run --file/--code` | One synchronous Compute execution with diagnostics/QC, run record, and artifacts |
| `compute plan check/run` | Versioned offline-checked Compute DAG |
| `project check` | Offline project manifest and storage mapping check |
| `job submit` | Ad-hoc asynchronous Job Execution code |
| `job execute --request-id` | Already deployed Job Execution request / Studio flow |
| `job status/log/cancel` | Job Execution inspection and state update |
| `batch run` | Batch context + file set; formal delivery verifies job/file-set association, expected files, and independent SAS log (`--log-file`/`--log-nas`); `--project`/`--mount` resolve NAS inputs/outputs |
| `batch collect --file-set ... --artifact-dir ... --expect-file ... --job ...` | Formal collection without resubmitting; requires verified `fileSetId` and independent SAS log; `--download-only` is ordinary download |
| `recover --run-record <dir-or-file> [--artifact-dir <new>] [--mount ...]` | Read-only recovery from run-record.json; verifies original endpoint/project/backend/IDs; allows a new local NAS mapping; never submits/cancels/deletes |
| `session evidence --session-id ... --job-id ...` | Manual by-ID Compute log/listing recovery; not bound to the original environment |
| `studio export-code` | Export Studio-generated SAS for review |
| `va list/get` | Inspect existing reports |
| `va plan [--check]/create` | Plan or create an approved Visual Analytics report |
| `va preview` | Render PNG/PDF without filters or fallback |
| `session list/get/delete/cleanup` | Inspect/reclaim Compute sessions |

## Exit codes

| Code | Meaning |
| --- | --- |
| 0 | Requested operation completed as defined by that command; may mean accepted only for a submission |
| 1 | General execution, QC, evidence, or request failure |
| 2 | Usage or preflight failure |
| 3 | Authentication failure |
| 4 | QC gate failure |
| 5 | Artifact or evidence failure |

Main-path results carry `schemaVersion: 1` and are described by
`result.schema.json` (run, compute plan check/run, Batch run/collect, Job Request
execute, recover, project check). JSON mode emits one parseable object on
expected preflight failures. `submissionStatus` is `not_submitted`,
`submitting`, `submission_rejected`, `accepted`, `submission_unknown`, or
`remote_terminated`; `recoveryStatus` is `query_succeeded`, `still_running`,
`execution_failed_evidence_complete`, `incomplete`, or `submission_unknown`.
Diagnostics expose `logLine` and only verified `sourceFile`/`sourceLine`.
Subsequent errors do not overwrite an earlier execution/collection reason.

## Artifacts

`run`, `compute plan run`, `batch run`, `batch collect`, `job execute`,
`va create`, and `session evidence` accept `--artifact-dir`. Use a new or
empty directory. Manifest fields vary by action. `run` and `batch run` omit
raw output from JSON unless requested with `--include-output`. `job log` can
emit raw log content; avoid putting full logs into an Agent transcript.

## Limitations to state explicitly

- Compute session representations may not expose their context; the CLI marks it
  unverified rather than guessing.
- From-scratch reports support only barChart, pieChart, and listTable.
- A same-origin asynchronous preview is pending with a job reference; it is not
  an accepted report.
- Visual Analytics filters are not supported by the preview command.
- Batch, Compute, and compute-plan recovery never resubmit a job.
- `verify: reference` outputs are server references; they are not byte-verified
  deliverables. `allocation: fixed` is reference-only and cannot prove this run
  produced an existing file; downstream consumers require a verified handoff.
- CLI-managed outputs use a per-run NAS directory; a local lock is not
  cross-machine isolation.
- Formal Batch delivery requires a verified job/file-set association and
  independent SAS log; STDOUT/STDERR are not the log. Only SDK Batch REST v1 is
  supported (`rest-v1`); starting a Batch program from NAS is not supported by
  that request and must not be claimed.
- `recover` changes only the local NAS mapping; it refuses to switch
  endpoint/tenant, project identity, backend, or IDs. Old by-ID commands remain
  manual entry points. Running jobs are `still_running` (no in-progress log is
  final); failed executions with complete evidence are distinct; legacy records
  without a QC policy do not fabricate QC; artifact write failures never report
  evidence as preserved; NAS hash mismatch preserves the original SHA-256 and
  records the observed hash, while missing original hashes are only first reads.
- Job Execution log media type is not exposed by the pinned SDK; obvious
  HTML/JSON error responses are conservatively rejected, remaining provider-log
  behavior requires target verification.
- Project `check` data discovery is row-free: manifest declaration, local
  observation, and `uncheckable` (unmapped/SAS-only) are distinct.
- Official CLI cache layout, Compute log media types, Compute in-pod file
  existence checks, Batch `logFile`/`listFile`/`outputDir` placement and
  permissions, Job Execution async behavior, and Visual Analytics operations
  must be verified on the target SAS Viya version, license, and permissions.
- Synthetic study checks cover counts and structured cells only; real SAS ODS
  execution, visual review, SAP interpretation, and comparison with official
  `sas-viya` remain human/deployment work.
