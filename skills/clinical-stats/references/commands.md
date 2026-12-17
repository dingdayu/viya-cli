# Command reference

Use `-o json` where the installed command's help supports it. Raw file streams
are not structured results. On action results, check `status`, `qc.status`,
evidence and deliverables where present, then `errorCode` and `phase` on failure.
`ok` alone is not proof of completed execution or review.

| Command | Purpose |
| --- | --- |
| `auth status [--check]` | Read-only profile/endpoint/auth/expiry summary; `--check` uses `@currentUser` |
| `api <endpoint>` | Authenticated REST escape hatch for endpoints without a dedicated command; raw bytes/`--include`/`--silent` or built-in `--jq`/`--template`; GET pagination (`--paginate`, `--slurp`, `--max-pages`) follows validated same-origin prefix `rel=next` links; never follows redirects or retries writes; same normalized base URL for OAuth/service including gateway prefixes; terminal output checked across the entire stream; `--silent` still reads bodies; success is not job/QC/delivery evidence |
| `compute contexts` | Read-only Compute context discovery |
| `run --file/--code` | One synchronous Compute execution with diagnostics/QC, run record, and artifacts |
| `workflow check/run --file workflow.yaml` | Only public multi-step SAS orchestrator: single-file `sas-workflow` version 1 offline preflight or full delivery; `--target` selects one step plus required upstream; `workflow --help` stays short |
| `project check` | Offline project manifest and storage mapping check |
| `job submit` | Ad-hoc asynchronous Job Execution code |
| `job execute --request-id` | Already deployed Job Execution request / Studio flow |
| `job status/log/cancel` | Job Execution inspection and state update |
| `batch run` | Batch context + file set; formal delivery verifies job/file-set association, expected files, and an independent SAS log discovered from job/file-set metadata; `--rem-log-path` is the Batch-native write path (absolute Pod path or bare remote-output-dir filename); `--project`/`--mount` resolve NAS inputs/outputs and mapped Pod logs |
| `batch collect --file-set ... --artifact-dir ... --expect-file ... --job ...` | Formal collection without resubmitting; requires verified `fileSetId` and byte-verified independent SAS log; `--log-file` only selects an existing file-set member; `--download-only` is ordinary download |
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
`result.schema.json` (run, workflow check/run, Batch run/collect, Job Request
execute, recover, project check). JSON mode emits one parseable object on
expected preflight failures. `submissionStatus` is `not_submitted`,
`submitting`, `submission_rejected`, `accepted`, `submission_unknown`, or
`remote_terminated`; `recoveryStatus` is `query_succeeded`, `still_running`,
`execution_failed_evidence_complete`, `incomplete`, or `submission_unknown`
(task recovery also reports `not_run`/`not_triggered`).
Diagnostics expose `logLine` and only verified `sourceFile`/`sourceLine`.
Subsequent errors do not overwrite an earlier execution/collection reason.

## Artifacts

`run`, `workflow run`, `batch run`, `batch collect`, `job execute`, `va create`,
and `session evidence` accept `--artifact-dir`. Use a new or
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
- `api` is not a workflow/orchestration substitute: its success only means the
  HTTP exchange and selected output mode succeeded. Query examples must use
  explicit `-X GET`; fields infer `POST`. `--jq`/`--template` are built in
  (gojq / Go `text/template`), validate syntax before requesting, format only
  successful JSON (per page when paginating), and cannot be combined with
  `--include`, `--silent`, or `--slurp`. `--jq` honors command timeout and
  cancellation. Templates classify numbers by value (`2.0`/`2e0` are integers):
  signed 64-bit integers become `int64`, ordinary non-integer decimals use
  `float64` when finite and not underflowing to zero, and out-of-range or
  underflowing values stay exact text with explicit comparison failure rather
  than rounding. `--silent` still reads response bodies so read failures are
  reported; HTTP 401/403 keeps exit code 3 with both status and body failure.
  Terminal finish diagnostics append to and never replace an earlier HTTP/read
  error or exit code. stderr uses local standard status phrases, never server
  reason phrases (`--include` still prints the status line). Terminal protection
  applies only to an actual TTY; files, pipes, and empty devices keep exact
  bytes. Pagination
  can emit partial pages before a later failure; scripts must check the exit
  code. No cache, redirect following, or complex object-array shorthand.
- Batch, Compute, and workflow recovery never resubmit a job or dispatch an
  unrun workflow step.
- `verify: reference` outputs are server references; they are not byte-verified
  deliverables. `allocation: fixed` is reference-only and cannot prove this run
  produced an existing file; downstream consumers require a verified handoff.
- CLI-managed outputs use a per-run NAS directory; a local lock is not
  cross-machine isolation. Needed directories below the declared storage root
  are prepared/verified by the SAS job before program code; fixed paths are
  never created or rewritten. `verify: bytes` is verification only unless
  `deliver: local` is declared, which saves verified bytes exclusively into the
  artifact directory and records delivery status/path/bytes/hash/source/job/
  session IDs. Verify-only outputs stay `verified`, not downloaded.
- Single-file workflows are the only public multi-step SAS orchestration entry.
  They support only explicit `depends` conditions (`step`, `step.Succeeded`,
  `step.Failed`, AND only) and automatic producer edges from `inputs.from`; no
  OR, arbitrary expression, shell interpolation, loop, template, directory scan,
  or automatic retry. Step IDs are SAS-safe, case-insensitively unique, without
  dots/separators, and generated SAS names stay valid/within length limits.
  Upstream status bindings are `VIYA_STEP_<ID>_EXECUTION`/`_GATE`/`_ARTIFACTS`
  with controlled enum values and work without a declared `root`; reused
  sessions clear unbound values. A successful diagnostic branch does not erase
  the original failure; a `.Failed` branch when upstream succeeded is `skipped`
  by design (`workflow.condition_not_triggered`), while an unknown upstream
  keeps dependents blocked. Explicit `acceptance.required` items are never
  silently dropped (a skipped branch's explicitly required output is missing);
  default acceptance excludes skipped condition branches. Untrusted references
  cannot satisfy dependents or acceptance. Preflight rejects duplicate keys,
  non-string variables, multiple YAML documents, and schema/type divergences
  before any remote job. CLI-managed run directories reset `DLCREATEDIR`, reject
  file placeholders, and verify writability with a probe before program code.
  Workflow run records persist selected steps, target scope, and effective
  acceptance; recovery never promotes a partial run (for example
  `not_started` steps) to whole-workflow success, and older records without
  persisted scope report a limitation. Local delivery write failure is reported
  separately from byte verification.
- Formal Batch delivery requires a verified job/file-set association and a
  byte-verified independent SAS log; STDOUT/STDERR are not the log. `--rem-log-path`
  is the only public Batch-native log path option; absolute Pod paths need no
  mount to submit but are reference-only unless mapped/verified, and bare names
  are relative to the remote output directory without promising file-set
  inclusion. `--batch-adapter auto` uses v1 unless a v2 field is present;
  `rest-v1`/`rest-v2` are explicit and v1 requests never carry v2 fields.
  Starting a Batch program from NAS is not supported by the verified request.
  New surfaces do not expose the legacy NAS log option; historical records with
  NAS log references still recover read-only.
- `recover` changes only the local NAS mapping; it refuses to switch
  endpoint/tenant, project identity, backend, or IDs. Old by-ID commands remain
  manual entry points. Running jobs are `still_running` (no in-progress log is
  final); failed executions with complete evidence are distinct; legacy records
  without a QC policy do not fabricate QC; artifact write failures never report
  evidence as preserved; NAS hash mismatch preserves the original SHA-256 and
  records the observed hash, while missing original hashes are only first reads.
- Job Execution log media type is not exposed by the pinned SDK v1.1.0; obvious
  HTML/JSON error responses are conservatively rejected. The candidate SDK
  (validated through temporary `go.work`, not a committed replace) adds bounded
  media-type/status reads, strict versioned Batch requests/typed receipts, and
  the read-only Compute file channel used for no-mount `verify: bytes` checks and
  recovery. Remaining provider behavior requires target verification.
- Project `check` data discovery is row-free: manifest declaration, local
  observation, and `uncheckable` (unmapped/SAS-only) are distinct.
- Official CLI cache layout, Compute log media types, Compute in-pod file
  existence checks, Batch REST v1/v2 native `logFile`/`listFile`/`outputDir`
  placement and permissions, mapped Pod log collection, Job Execution async
  behavior, and Visual Analytics operations must be verified on the target SAS
  Viya version, license, and permissions.
- Synthetic study checks cover counts and structured cells only; real SAS ODS
  execution, visual review, SAP interpretation, and comparison with official
  `sas-viya` remain human/deployment work.
