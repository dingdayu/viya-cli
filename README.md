# viya-cli

[![中文文档](https://img.shields.io/badge/docs-中文-blue)](README.zh.md)

`viya-cli` is a SAS Viya CLI for clinical statistical programming. It supports
three paths with one binary:

- **Statisticians** run and debug SAS programs in an explicit Viya environment
  and Compute context, then collect logs, listings, ODS files, and evidence.
- **CI and schedulers** run unattended with injected credentials, versioned
  machine-readable output, QC gates, and non-overwriting run directories.
- **Agents** (for example OpenCode with the embedded `clinical-stats` skill)
  inspect bounded summaries, query preserved IDs, and plan/verify artifacts
  without pretending a completed job is a QC pass.

The CLI reuses the `github.com/dingdayu/go-viya` typed client, context
handling, pagination, typed errors, and same-origin hyperlink checks. It does not
replace SAS Studio as the flow editor or Viya Job Execution as the scheduler.

[Install](#install) · [Quick start](#quick-start) · [Choose a command](#choose-a-command) · [Agent guide](SKILLS.md) · [Contribute](CONTRIBUTING.md)

## Install

Follow the [installation and sign-in guide](https://github.com/dingdayu/viya-cli/blob/main/docs/install.md)
for version checks, signed archives, Windows/Linux source builds, upgrades, and
authentication. Published archives, when available, are listed under
[GitHub Releases](https://github.com/dingdayu/viya-cli/releases).
The project is preparing its first release. Current packaging targets Linux
amd64; see the guide for a Windows source build and the verification matrix for
deployment-specific capabilities.

**Setting up with an Agent?** Copy this prompt:

```text
Read https://github.com/dingdayu/viya-cli/blob/main/docs/install.md. Check this machine for viya-cli, install it for my user if missing, and verify the executable. Keep a working installation unless I request an upgrade. Check SAS Viya sign-in readiness and guide me through any required login without asking for secrets in chat.
```

## Quick start

Start in a disposable working directory. The first two commands are local. Use
an authorized SAS Viya environment for the remaining commands; replace
`clinical` with the profile you set up in the installation guide and
`YOUR_COMPUTE_CONTEXT` with a context from the third command.

```text
viya-cli version -o json
viya-cli auth status --profile clinical -o json
viya-cli compute contexts --profile clinical -o json
viya-cli run --profile clinical --context-name YOUR_COMPUTE_CONTEXT --code "data _null_; put 'viya-cli synthetic smoke'; run;" --artifact-dir ./artifacts/smoke-001 -o json
```

The last command submits SAS code that only emits a synthetic log message. For
context names containing spaces, quote the name. Inspect `status`, `qc.status`,
and `evidence.log.status`, then `result.json`, `manifest.json`, and any collected
`log.txt` in the artifact directory. Use a new directory for another attempt.
An execution or log-gate pass does not establish that TFL files were collected
or that their numbers passed independent statistical review.

If the local wait ends early, keep the IDs and use
`viya-cli recover --run-record <artifact-dir>` for read-only recovery bound to
the original environment. `session evidence`, `batch collect`, and
`job status/log` remain explicit by-ID manual entry points. Do not resubmit just
to find out whether an earlier job ran. See [Agent operation](SKILLS.md) for setup and
recovery guidance that also works without a source checkout.

## Authentication and environment

Complete the official login in your own terminal. Use `auth loginCode` for
browser authorization when supported by your deployment:

```bash
sas-viya --profile clinical auth loginCode
viya-cli auth status --profile clinical
```

For CI, inject a token or client credentials from a managed secret store.
The CLI reads the official `~/.sas` cache read-only and never refreshes, repairs,
or logs out the cache. It does not claim SSO or automatic refresh.

```bash
viya-cli auth status --profile clinical --check  # one read-only current-user request
viya-cli auth status --profile clinical --sas-config-dir /managed/sas -o json
viya-cli --ca-cert /etc/pki/enterprise-ca.pem run --file program.sas
```

`auth status` validates the endpoint URL, CA bundle, and credential group
locally without making a network request. It reports `configParseable`, `ready`,
and `remoteVerified` separately. A missing endpoint or credential set is parseable but not ready and
returns a non-zero authentication exit. `--check` calls the documented
`/identities/users/@currentUser` resource; it does not treat the first directory
user as the caller and does not require a directory listing permission. `ok` is
not a claim that the token was accepted remotely unless `remoteVerified` is
true.

Endpoint and authentication are selected as one group. A profile token is never
sent to a different explicit endpoint. Ambiguous profiles, missing profiles,
corrupt cache files, and expired tokens fail with redacted, actionable errors.
A profile/endpoint mismatch diagnostic omits the raw endpoint URL (including
user info, credentials, query strings, and fragments) before any request.
When the endpoint and credentials are both supplied explicitly, the official
`~/.sas` cache is not read, so an unrelated corrupt cache cannot override the
explicit group. Cached tokens and expiry are taken from the same source; a
legacy-layout token does not borrow an official profile's expiry. Password grant
depends on the deployment's SAS Logon policy. TLS verification is always enabled,
and `--ca-cert` applies to both the OAuth token request and Viya API calls.

Discover Compute contexts without creating a session:

```bash
viya-cli compute contexts -o json
```

Resolution priority is flags, the plan/project run defaults, environment, then
profile. An explicit `--context-name` is not overridden by a lower-priority
ID. Ambiguous names stop and list candidates. With no selector and several
contexts, the CLI stops instead of choosing the first one.

## Choose a command

| Task | Command | Execution model |
| --- | --- | --- |
| Run one SAS program now | `run` | Synchronous Compute job in a session |
| Deliver all SAS steps from one reviewed file | `workflow run` | Only public multi-step SAS orchestrator; one file, one Compute job per step, optional target subset |
| Inspect a project and NAS mapping | `project check` | Offline manifest + storage resolution |
| Submit ad hoc asynchronous code | `job submit` | Job Execution service |
| Run an already deployed Studio flow | `job execute --request-id <id>` | Persisted Job Execution request |
| Isolated launcher + file set | `batch run` | Batch context, file set, STDOUT/STDERR/files |
| Recover from a run record | `recover --run-record <dir-or-file>` | Read-only recovery bound to original environment/project/backend |
| Recover Batch files | `batch collect` | Existing file set; never resubmits; formal gate requires job/log/files |
| Recover Compute evidence | `session evidence` | Manual by-ID entry point; not bound to original environment |
| Review Studio-generated code | `studio export-code` | Writes code only; never executes |
| Create a report from an approved template | `va plan` / `va create` | Visual Analytics report operations |
| Render a report | `va preview` | PNG/PDF, optional object scope |
| Call another authenticated Viya REST endpoint | `api <endpoint>` | Single HTTP exchange or serial GET pagination; not job/QC/delivery evidence |

`run` and `workflow run` use Compute sessions. `job` uses Job Execution.
`batch` needs a Batch context and file set and cannot share WORK or macros. `va`
writes SAS Visual Analytics reports, not ODS TFL files. `workflow check/run` is
the only public multi-step SAS orchestration entry. `api` is an escape hatch
for Viya REST endpoints not covered by a dedicated command.

## Authenticated REST requests (`api`)

`viya-cli api <endpoint>` sends an authenticated request using the same profile,
endpoint, OAuth token provider, CA bundle, timeout, and exit-code conventions as
the other commands. It does not require a Compute context, write run records or
evidence, or register `-o`; stdout is the service response or the explicit
formatting output. A successful `api` call proves only that the HTTP exchange
and selected output mode succeeded, not that a SAS job completed, QC passed, or
a deliverable was produced.

```bash
# Query with an explicit method; fields become query parameters for -X GET
viya-cli api reports/reports --profile demo -X GET \
  -F limit=20 -f 'filter=eq(name,"Example report")'

# Inspect status and headers without printing the body
viya-cli api files/files/example-id -i --silent

# Stream raw bytes unchanged; check the exit code in scripts
viya-cli api files/files/example-id/content > example.bin

# Follow Viya rel=next links and format each page with built-in jq
viya-cli api reports/reports -X GET -F limit=50 --paginate --jq '.items[].name'

# Wrap complete collection pages in one array instead of merging items
viya-cli api reports/reports -X GET --paginate --slurp

# Format with a Go template
viya-cli api reports/reports -X GET --paginate \
  --template '{{range .items}}{{.name}}{{"\n"}}{{end}}'
```

- The endpoint is a service path (leading `/` optional); full URLs, `//host`,
  fragments, and path traversal are rejected. A gateway path prefix in
  `--base-url` is prepended and the same normalized base URL is used for OAuth
  token requests and service requests, with or without a trailing `/`. Request
  fields without an explicit `-X` infer
  `POST`, so query examples always state `-X GET`; non-GET fields without
  `--input` become a JSON body, while `--input FILE`/`-` streams the exact body
  and puts any fields in the query. `-F` supports `true`/`false`/`null`/JSON
  integer types, `@file`/`@-` text, `key[sub]=value`, repeated `key[]=value`,
  and explicit empty `key[]`; duplicate/conflicting structures fail before any
  request. `--include` filters sensitive response headers and `--silent` keeps
  errors and exit codes. `--silent` still streams and discards response bodies
  under the command timeout/cancellation so stalls or truncated bodies fail;
  legal bodyless responses (HEAD/204) succeed. HTTP 401/403 keeps exit code 3
  and reports both the status and body read failure; error diagnostics use the
  numeric status and local standard phrase, never a server-provided reason
  phrase (`--include` still prints the response status line). Terminal finish
  diagnostics (for example a trailing incomplete UTF-8 sequence) are appended
  and never replace an earlier HTTP/read error or its exit code; a finish-only
  failure returns 1.
- Service and OAuth requests never follow redirects, and write requests are not
  retried. Pagination is GET-only, follows body `links` `rel=next` (`href`, then
  `uri`) or HTTP `Link` `rel="next"`, validates same-origin and configured-path
  prefix targets before the next request, rejects loops/multiple targets, and
  enforces `--max-pages` (default 1000) and a 32 MiB page limit. Each page keeps
  the complete Viya collection object; `--slurp` wraps pages without merging
  `items`. Partial page output on a later failure is possible; check the exit
  code.
- Terminal protection applies only to an actual TTY, not every character
  device. Output is validated across the entire stream (raw bodies, `--jq`
  string results, template output, and `--include` server fields) with UTF-8
  handled across read boundaries; unsafe binary/terminal control content is
  refused instead of written, while files, pipes, and empty devices keep exact
  bytes. Streaming errors distinguish response read timeout, cancellation,
  truncation, and stdout write failure.
- `--jq` (built-in gojq, no external `jq` process) and `--template` (Go
  `text/template`, no GitHub-specific helpers) format only successful JSON
  responses, per page when paginating, and validate syntax before the request.
  `--jq` evaluation uses the command timeout/cancellation context. Templates
  classify JSON numbers by numeric value (`2.0`/`2e0` are integers): values that
  are integers in the signed 64-bit range become `int64`; ordinary non-integer
  decimals use `float64` semantics when finite and not underflowing to zero.
  Out-of-range integers (including exponent forms) and overflowing/underflowing
  decimals stay exact original text and fail numeric comparisons instead of
  silently rounding (jq and raw output number semantics are unchanged). They are
  mutually exclusive and cannot be
  combined with `--include`, `--silent`, or `--slurp`. Empty/HEAD/204 responses
  skip formatting. Caching, automatic redirect following, and complex
  object-array field shorthand are out of scope.

## Run, QC, and evidence

```bash
viya-cli run --file program.sas --artifact-dir ./artifacts/run-001 -o json
viya-cli run --file program.sas --qc strict --print-log
```

The result separates execution, QC, and evidence:

- `status`: `succeeded`, `warning`, `failed`, `canceled`, `timedOut`, `unknown`
- `qc.status`: `passed`, `failed`, `incomplete`, `not_run`
- `evidence.log.status`: `complete`, `partial`, `empty`, `missing`, `not_requested`
- `jobConditionKnown` and `syscc`: unknown SYSCC is not reported as 0;
SYSCC=4 is a warning and SYSCC=8/12 is an error
- `diagnostics`, `warnings`, `resume`, `artifactDir`, `errorCode`, `phase`

`run` omits raw log and listing text from JSON unless `--include-output` is
set. `--print-log` prints the collected log/listing in text mode, including
when the run fails; the artifact directory retains the same evidence.

Default QC is `errors`: a Compute job that reports `completed` but whose log has
a SAS `ERROR` fails. `--qc warnings` (or the legacy `--fail-on-warning`) also
fails on warnings. Remote warnings (SYSCC=4 or 1, or a Compute warning state) follow
the same gate: `errors` reports them without failing, while `warnings` and
`strict` fail. `--qc strict` requires complete log evidence and a reported
`jobConditionCode`; an absent SYSCC is unknown, not zero. `--qc off` records
diagnostics without gating.

Logs are read from the documented typed collection with pagination, with a
verified text fallback. The result distinguishes empty, missing, partial, and
complete evidence. An official `type:error` or `type:warning` line is diagnosed
even when the text has no `ERROR`/`WARNING` prefix; the text fallback parses
prefixes separately. Duplicate, misaligned, short, interrupted, or
unsupported-media-type responses are partial or missing, never complete. A
missing or truncated log never passes strict QC.

`--artifact-dir` must be new or empty. The CLI creates a unique run directory,
takes an exclusive lock, and refuses concurrent or reused output. A failed run
still preserves the program, collected evidence, result, manifest, and IDs.
`manifest.json` records schema version, run ID, actual context, session/job IDs,
relative paths, SHA-256 hashes, evidence status, QC, and errors. A missing log is
recorded as missing, not written as an empty complete log. Hashes verify content;
they are not a tamper-proof audit system or a regulatory release approval.

## Batch and expected ODS files

```bash
viya-cli batch run --file tlf.sas --context-name "SAS Batch" \
  --artifact-dir ./artifacts/tlf-001 \
  --expect-file output/ae.rtf --expect-file output/ae.pdf -o json
```

Formal Batch delivery is distinct from an ordinary download. When expected
files (`--expect-file` or `--expect-nas`) are declared, the run is a formal
delivery: the CLI verifies that the Batch job record's `fileSetId` matches the
file set it created, discovers and preserves the independent SAS log that Batch
naturally produces, and validates every required file (non-empty; complete
PDF/RTF signatures; name/size/SHA-256). Log discovery uses verified server
metadata: the job record's `logFile` when present, otherwise a unique `.log`
member in the Batch file set (the expected `<program>.log` is preferred). An
ambiguous or missing log fails formal delivery and keeps the self-created file
set. `logDiscovery` records `selected`, `reference_only`, `missing`, or
`ambiguous`, the channel, candidates, and whether bytes were verified.
STDOUT/STDERR are not a substitute for the SAS log. If the association is
unverified, the log is missing/ambiguous, or any expected file is
missing/unreadable/invalid, the result fails with the accurate stage and the
file set is kept. Duplicate names, invalid names, and `--expect-file` without
`--artifact-dir` are rejected before submission.

`batch run` creates the file set, uploads the program, submits a Batch request,
and records a run record before any remote resource is created. The default
request is Batch REST v1; `--batch-adapter auto` selects v1 unless a v2-native
field is used, while `rest-v1`/`rest-v2` are explicit. v1 requests never carry
non-empty v2-only fields; `auto`/`rest-v2` use Batch v2 for `--rem-log-path`,
`--list-file`, and `--output-dir`. Before the job POST the run record persists
`submissionStatus=submitting`; a pre-POST write failure prevents the POST, and a
process killed after the server received the POST leaves `submitting`, which
read-only recovery reports conservatively as `submission_unknown` without
guessing or retrying. An explicit 4xx rejection is `submission_rejected`; a
lost response or timeout is never treated as `not_submitted`. `manifest.json`,
checkpoints, and `result.json` record the actual created `fileSetId` and
`jobId`. Timeout/cancellation is a local wait stop, not proof of remote
cancellation. The CLI never switches adapters or backends after a failure.

`--rem-log-path` is the only public Batch-native log write-path option. An
absolute Pod path such as `/pubdata/project/.../program.log` is accepted without
a project mount (no local mapping is required to submit); bytes are collected
only through a mapped project storage or another verified channel, otherwise the
result records an explicit `reference` only. A bare filename such as
`program.log` is relative to the remote Batch output directory (`--output-dir`
when given) and does not by itself promise the log appears in the file set.
The old run-side log-file override and public NAS log options were removed from
the new surfaces; historical run records with NAS log references still recover
read-only with `recover`. `--list-file` and `--output-dir` are Batch v2 native remote
placement fields; their actual pod placement and permissions remain deployment
acceptance items. When the CLI is built against the candidate SDK through a
temporary `go.work`, strict versioned request media types, typed submission
receipts, and bounded Compute file reads are used automatically; the repository
keeps `go-viya v1.1.0` without a committed `replace`.

`batch run --project examples/project.yaml --mount shared=/mnt/...` reuses the
project's `runs.batch` context defaults, binds declared Raw snapshots as
SAS-side `VIYA_INPUT_<RAW>` paths (never uploads raw data), and binds per-run
SAS-side `VIYA_PROGRAM_PATH`/`VIYA_PROGRAM_DIR` (plus `VIYA_PROJECT_ROOT` and
output bindings) only from segment-based client-to-Pod resolution through an
explicit mount. Git-checkout or stdin programs still receive SAS-side
project/input bindings but never a guessed Pod program path or local client
path. The CLI does not override `_SASPROGRAMFILE` or run arbitrary autoexec.
Program source records keep the locally submitted code hash, any derived Pod
path, and the actual Pod-read source/file-set member separate; a derived path or
preflight existence is not byte verification. Existing `.sas` files retain their
own path initialization and `%include` logic. Destinations mix file set
(`--expect-file`) and NAS (`--expect-nas storage:path`); NAS outputs use the
project manifest and a per-run isolated directory. Nested storage aliases, local
mount aliases, log/output collisions, declared prefixes, and outputs overwriting
project programs/macros/raw/shells are rejected in offline preflight. NAS
program direct start is still rejected.

To recover a formal collection after a local timeout without resubmitting:

```bash
viya-cli batch collect --file-set fs-123 --job job-123 \
  --artifact-dir ./artifacts/tlf-001-recovery \
  --log-file output/program.log \
  --expect-file output/ae.rtf --expect-file output/ae.pdf -o json
```

`batch collect` only reads the job record and file set; it never creates a job,
deletes a file set, or claims the original run succeeded. `--log-file` selects
an existing file name inside the Batch file set only (never a Pod/NAS path or a
write request); when omitted, a job-record `logFile` may select the log. Formal
collection requires a recorded job ID whose `fileSetId` matches `--file-set`, a
byte-verified independent SAS log, and all expected files; a mismatch is
rejected before any download, and missing/ambiguous association/log/download
keeps the status non-zero. `--download-only` performs an ordinary download
without claiming a verified job association or formal SAS log.
`--expect-nas` uses a project manifest and local mount; without a mount it is
reference-only and does not pass formal delivery. Prefer starting recovery from
the persisted run record with `viya-cli recover --run-record <artifact-dir>`
(below). The by-ID `session evidence`, `job status/log`, and `batch collect`
commands remain manual entry points; unlike `recover`, they are not bound to the
original environment identity.
## Shared project and NAS paths

`examples/project.yaml` is a versioned clinical project manifest
(`kind: clinical-project`, `version: 1`). It records logical storage names and
their SAS-side roots (`/pubdata/project/cm000/00000/demo`), program, macro, raw
snapshot, and TFL shell references, expected outputs, run defaults, and review
rules. It contains no credentials, tenant URL, client mount, or study rows.

The same project has different local views:

| Client | Example mapping |
| --- | --- |
| Linux NFS | `--mount shared=/mnt/sas/project/cm000/00000/demo` |
| Windows SMB | `--mount shared=K:/project/cm000/00000/demo` |
| UNC | `--mount shared=//fileserver/share/project/cm000/00000/demo` |
| No mount | omit the mount; only server references are reported |

`VIYA_CLI_STORAGE_MOUNTS="shared=/mnt/...,tfl=/mnt/..."` and
`VIYA_CLI_MOUNT_SHARED` provide the same machine configuration without flags.
`run`, `workflow`, and `batch` share a segment-based client↔Pod resolver:
Windows drive/SMB, UNC, and Linux NFS mount roots are matched by whole path
segments with case rules for Windows/UNC, preserving spaces, `+`, and non-ASCII
characters; nested roots use the consistent longest match, sibling boundaries
and escaping symlinks are rejected, and overlapping inconsistent aliases are
reported as conflicts. The CLI never guesses that `/pubdata` exists locally.
Storage-relative manifest paths still reject absolute, drive, UNC, and escaping
`..` forms. Source records keep local submitted code/hash, derived Pod path, and
actual Pod-read source separate; a derived path or preflight existence check is
not Pod byte verification.

Path conflicts are checked after resolving project storage roots and mounts to
the actual SAS-side path (and the local path when mapped), not just by
`storage + relativePath`. Multiple readers of one path are allowed; two writers,
a writer overwriting a program/raw/macro/shell/input, case/separator aliases,
nested storage roots, recognized local mapping aliases, and file/directory
prefix conflicts are rejected. Server-path conflicts are detected offline
without any client mount. Local advisory locks are a local safety net only and
are never presented as cross-machine NAS isolation.

Existing `.sas` files keep their own path initialization, `%include`, and write
logic. CLI-managed outputs (`allocation: run`, the default) receive a stable
persisted run ID and are written under a run-specific directory `<dir>/<runId>/`;
the intermediate files and downstream `from: task.output` inputs use that same
resolved path. A rerun creates a new path; recovery reads the recorded old path.
Fixed/external paths must be declared explicitly with `allocation: fixed` and
`verify: reference`; the CLI does not rewrite the SAS body and records them as
references rather than claiming this run produced the file. Temporary programs
receive only SAS-side bindings (`VIYA_PROGRAM_PATH`/`VIYA_PROGRAM_DIR` when
derived from an explicit mount or storage reference, `VIYA_PROJECT_ROOT`,
`VIYA_INPUT_<NAME>`, and per-output
`VIYA_OUTPUT_DIR_<KEY>`/`VIYA_OUTPUT_PATH_<KEY>`/`VIYA_OUTPUT_FILE_<KEY>`;
`VIYA_OUTPUT_DIR` is set only when all outputs share one directory). Reused
sessions explicitly clear stale CLI-owned bindings when a value is not
applicable; `_SASPROGRAMFILE` is never overridden and no autoexec runs. Git
checkout or stdin programs still receive SAS-side project/input bindings but no
injected client path. No Windows drive, UNC, or local path enters SAS code.

`viya-cli project check --file examples/project.yaml -o json` validates the
manifest offline and reports mapped and unmapped storages. Remote path
resolution is separate from data discovery: for locally mapped CSV/XLSX raw
snapshots it reports controlled, row-free field names, inferred types, labels
when present, and missing counts; unmapped or SAS-only formats (for example
`sas7bdat`) are explicitly `uncheckable`. Manifest declaration, local
observation, and uncheckable data are reported separately; row values are never
returned and the offline check makes no network calls or writes.

## Single-file workflows

```bash
viya-cli workflow check --file examples/workflow.yaml --mount root=/mnt/sas/demo -o json
viya-cli workflow run --file examples/workflow.yaml \
  --mount root=K:/project/cm000/00000/demo \
  --artifact-dir ./artifacts/delivery-001 -o json
viya-cli workflow run --file examples/workflow.yaml --target qc \
  --mount root=/mnt/sas/demo --artifact-dir ./artifacts/qc-001 -o json
```

`workflow` is the single public entry for multi-step SAS orchestration. It
reads one versioned file (`kind: sas-workflow`, `version: 1`, schema
[workflow.schema.json](workflow.schema.json)). One file can optionally declare
study metadata, input snapshots, a SAS-side `root`, defaults, steps, named
outputs, local delivery, and top-level acceptance requirements; a short QC
drill can omit study metadata and needs no separate `project.yaml` or
`plan.yaml`. Client mount mappings stay machine configuration (`--mount`,
`VIYA_CLI_STORAGE_MOUNTS`, `VIYA_CLI_MOUNT_<STORAGE>`) and never enter the
shared workflow file.

The tool starts one reviewed batch run and acceptance pass from a local file.
Official Job Flow remains the place for deployed job orchestration, triggers,
and scheduling; this workflow command does not create official job definitions,
deployment objects, or timers. It does not scan directories for `.sas` files:
`workflow run` executes every step explicitly listed in the file, or with
`--target step` only that step and its required upstream steps (shown by
`workflow check`). `check` is offline and read-only, shows programs, dependency
conditions, inputs, named outputs, success conditions, target selection,
declared and effective acceptance, and known channel limits, and `run` repeats
the same preflight before any remote change. `workflow --help` stays a short
purpose/input/command/example summary.

Dependencies are explicit and bounded. `depends: [prepare]` means `prepare`
satisfied its success condition; `prepare.Succeeded` is the explicit form;
`prepare.Failed` can start a diagnostic branch. Multiple conditions are AND;
there is no OR, arbitrary expression evaluator, shell interpolation, loop,
dynamic template, or automatic retry. Step IDs are SAS-safe identifiers without
dots or separators, case-insensitively unique, and must keep generated SAS
macro names valid and within SAS limits; `step.output` references and status
bindings stay unambiguous. `inputs.from: prepare.analysis` automatically adds
the producer edge and required handoff, without repeating the same edge in
`depends`; no dependency is inferred from array order, coincident file names, or
directory scanning. `depends: [A]` and `inputs.from` enforce the same success
and handoff contract. A `.Failed` branch runs only when the upstream is known
failed; when the upstream is confirmed successful the branch is `skipped`
(`workflow.condition_not_triggered`) by design and does not fail the workflow.
An upstream with unknown submission/running state is never treated as failed or
safely satisfied: dependent conditions stay blocked until the state is known. If
a diagnostic branch runs and succeeds after an upstream failure, the original
failed step remains visible and the overall workflow does not become successful.

A step succeeds only when its Compute job reached a verified terminal state
with successful execution, the configured SAS log gate passed, and its declared
required outputs/handoffs were satisfied. Warnings are allowed or rejected by
the explicit `qc` policy (`errors` allows warnings, `warnings`/`strict` fail
them). Execution status, log gate, artifact/handoff status, formal delivery,
and independent QC stay separate; accepted, unknown, partial, or path-only
results cannot masquerade as success. A reference with no trusted existence
evidence cannot release a dependent success step or satisfy required
acceptance; a confirmed existence-checked reference can be an internal handoff
and is still recorded as reference-only, not byte delivery. Steps use isolated
Compute sessions by default; an explicit `session` group runs one job at a time
and must be totally ordered by dependencies. Success, condition not triggered,
blocked by upstream failure or missing required input
(`workflow.condition_unmet`, `workflow.input_missing`), not dispatched,
submission unknown, and execution failure are reported distinctly; independent
branches continue, a local interrupt stops new dispatch while preserving
submitted IDs, and `recover` only queries/collects without dispatching or
resubmitting.

`--target` runs only the target and required upstream steps. `check`, `run`,
the persisted run record, and `recover` use the same selected scope and
effective acceptance set; check shows both declared acceptance and the effective
scope. Explicit `acceptance.required` items are never silently dropped: if a
condition branch did not run, its explicitly required output is missing and the
workflow fails acceptance. Without `acceptance.required`, non-intermediate
outputs of selected steps are the default acceptance set, excluding condition
branches skipped by design. A verified `verify: bytes` output with
`deliver: local` also requires the exclusive local write to succeed; a write
failure is reported as a failed delivery, not as a saved copy.

For each declared upstream dependency, temporary SAS code receives three
controlled bindings:
`VIYA_STEP_<ID>_EXECUTION` (`succeeded`, `warning`, `failed`, `canceled`,
`timed_out`, `unknown`, `blocked`, `not_started`),
`VIYA_STEP_<ID>_GATE` (`passed`, `failed`, `incomplete`, `not_run`), and
`VIYA_STEP_<ID>_ARTIFACTS` (`satisfied`, `incomplete`, `not_declared`,
`not_evaluated`). Only declared dependencies are bound; unknown references fail
preflight. Bindings do not require a workflow `root`: a rootless script chain
still receives declared upstream status values. Reused sessions clear unbound
workflow status variables; complete logs, arbitrary JSON, client paths, and
secrets are never injected into SAS.

CLI-managed (allocation `run`) output directories are prepared and verified
inside the target Compute job before the program body runs: SAS
`DLCREATEDIR` creates only needed directories below the declared storage root
(parents top-down), then the option is reset so it does not leak into a shared
session. The job verifies the path is a usable directory (rejecting a file
placeholder), writes and removes a unique probe file to confirm writability,
checks `FILEEXIST`, and aborts with an explicit `directory_prepare_failed`
marker on failure instead of a late `Physical file does not exist` error. The
programmer never calculates the run ID; declared fixed or external paths are
never created or rewritten. The same preparation is added to Batch programs
with CLI-managed NAS outputs.

`verify: bytes` reads and validates bytes and computes SHA-256; that is
verification, not necessarily a local delivery package, and for unstructured
CSV/XLSX it is not a statistical or independent-QC pass. Declaring
`deliver: local` also writes the verified bytes exclusively into the new
artifact directory, recording `deliveryStatus: saved`, relative `deliveryPath`,
size, SHA-256, source channel, and source job/session IDs. Verify-only outputs
remain `verified` and are not called downloaded. Recovery re-reads the original
path/resource without submitting; a local delivery is re-saved only for a
verified match, and a changed SHA-256 preserves both original and observed
hashes and fails rather than attributing new bytes to the original job. The
summary distinguishes verified bytes from a saved local copy, including write
failure.

## Workflow recovery and evidence details

Workflow recovery persists the
selected steps, target scope, and effective acceptance set in the run record, so
it does not depend on the original YAML remaining on the recovery machine; an
older workflow record without that scope reports a limitation and cannot be
promoted to whole-workflow success. A partial run (for example a succeeded step
plus a `not_started` step) is never reported as complete, while a diagnostic
branch skipped by design is not turned into a false failure. Explicit
`acceptance.required` items stay in the effective acceptance set: an output of a
condition branch that did not run is missing, not silently dropped. Without
explicit acceptance, non-intermediate outputs of selected steps are expected,
excluding condition branches that were not triggered by design. A trusted
existence-checked reference can satisfy an internal handoff and acceptance with
reference-only verification; it never masquerades as byte delivery. Status
bindings no longer depend on `root`: a rootless script chain still receives
declared upstream status variables, step IDs are case-insensitively unique, and
generated SAS macro names must fit SAS name limits. Preflight rejects duplicate
`program.file` keys, non-string variables, YAML aliases/multiple documents, and
other schema/type divergences before any remote job; CLI-managed directory
preparation resets `DLCREATEDIR`, verifies the directory is a usable directory
(not a file placeholder), and writes/deletes a probe file to confirm
writability. Note that hashes prove byte integrity only; file parseability and
statistical correctness have separate checks and independent QC.

## Studio flows and code review

```bash
viya-cli job requests --limit 20
viya-cli job execute --request-id <id> --artifact-dir ./artifacts/flow-001 -o json
```

`job execute` uses the official “submit the specified job request” operation.
It records the request ID, version/modified time, actual job ID, log evidence,
and artifacts, and persists `submitting` before the job request POST. The pinned
SDK does not expose the provider log media type; the CLI conservatively rejects
obvious HTML/JSON error documents returned as the log and records the remaining
provider-log evidence limitation explicitly rather than treating a GET 200 as a
complete SAS log. When the job response includes a `jobRequest` snapshot, its
version is compared with the pre-submit request; a mismatch is not verified.
Without a snapshot, the result marks `requestVersionSource=pre-submit-read`
instead of pretending the running version was observed. A local timeout,
cancellation, or polling failure is reported as `execute.wait_failed` with the
last state and job ID; `accepted` is never a synchronous success. It never
submits inline code, picks a request by name, replaces a request, or redeploys a
flow. Editing the original `.flw` requires redeployment in Studio before this
command sees the new version.

```bash
viya-cli studio export-code --source content \
  --path "/Users/me/flow.flw" --media-type application/vnd.sas.dataflow \
  --out ./review/generated.sas
```

`studio export-code` writes generated SAS to a user-specified path and does not
execute, deploy, or modify the source. Generated code is for review and
debugging; changing context, session, or external dependencies may make a rerun
non-equivalent.

## Visual Analytics reports (`va`)

```bash
viya-cli va plan --file report.yaml -o json     # zero writes
viya-cli va create --file report.yaml -o json
viya-cli va preview --id <report-id> --format png --out ./preview/report.png
```

`va` is the SAS Visual Analytics report command. "Dashboard" describes a
presentation, not a command or resource: the resource and JSON field stay
`report`/`reportId`. VA output is separate from formal ODS TFL files.

`plan` parses a versioned, declarative spec and prints the target folder, data
source, parameters, object plan, writes, and capability boundaries. Without
`--check` it performs no HTTP requests. `plan --check` adds a bounded read-only
preflight of the template, its original data source, the target folder, and the
replacement CAS table. Template mode rejects `pages`/`objects` instead of
silently ignoring them, and a data source replacement requires
`originalDataSource`.

`create` derives the new report from the approved template with
`resultNameConflict=abort` and `changeData` from the declared original source to
the replacement source in one report-operation request, so the target folder
never exposes a copy with the old binding. It then reads report metadata and
structured content back and compares the actual report ID, name, folder, CAS
server/library/table, and parameter values with the request. A table name in a
title, the same table in another library, a residual template source, or a
different returned report ID is not verified. If the report was created but the
binding is unverified, the result is `partial` with the report ID and a recovery
note; it is never reported “verified usable”.

From-scratch mode is limited to approved summary tables and `barChart`,
`pieChart`, and `listTable` objects. Other object types are rejected as outside
the verified capability boundary. `va preview` supports PNG/PDF and an
optional object label. Unsupported filters and failed renders fail; there is no
silent fallback to an unfiltered or whole-report export. A same-origin
asynchronous export is reported as `pending` with the job location and no file;
a PNG signature without a complete image structure is not rendered. The CLI does
not claim the dashboard is accepted until a bounded download of the expected
media type succeeds and the persisted metadata/content can be verified.

A report is an operational/QC product. It is separate from formal ODS TLF
files.

## Skills

The binary embeds a self-contained `clinical-stats` skill and references:

```bash
viya-cli skills list
viya-cli skills install --project   # ./.opencode/skills
viya-cli skills install --user      # ~/.config/opencode/skills
viya-cli skills install --dir ./skills
```

Installation never overwrites modified files without `--force`, and an identical
reinstall is idempotent. OpenCode discovers directory skills as
`.opencode/skills/clinical-stats/SKILL.md` and loads them with `@clinical-stats`.

## Output contract

- Text is a human summary: status, QC, diagnostics, IDs, artifact location,
  and warnings. For full evidence, use the artifact files when available.
- `-o json` emits one parseable object for main paths even on preflight and
  expected failures. Core action results use `schemaVersion: 1`; the contract
  is [result.schema.json](result.schema.json) and covers `run`, `workflow`
  check/run, Batch run/collect, Job Request execute, `recover`, and project
  check. New fields may be added compatibly; incompatible meaning changes bump
  `schemaVersion`.
- `submissionStatus` distinguishes `not_submitted`, `submitting`,
  `submission_rejected`, `accepted`, `submission_unknown`, and
  `remote_terminated`. `recoveryStatus` distinguishes `query_succeeded`,
  `still_running`, `execution_failed_evidence_complete`, `incomplete`, and
  `submission_unknown`. `ok` is not sufficient on its own: check `status`,
  `qc.status`, `evidence.*.status`, `deliverables`, `sourceVerification`,
  `recoveryStatus`, `limitations`, `errorCode`, and `phase`.
- Diagnostics separate `logLine` from `sourceFile`/`sourceLine`; a later error
  never overwrites an earlier execution or collection reason.
- Exit codes: 0 pass, 1 general failure, 2 usage/preflight, 3 authentication,
  4 QC gate, 5 artifact/evidence.
- Raw file content (for example `files download` and `job log` default) is not
  a structured JSON result. `api` does not use `result.schema.json`; it emits the
  raw response bytes (or `--include` headers and `--jq`/`--template` output).
  Exit codes are 0 for HTTP 2xx, 2 for local usage/input errors, 3 for
  authentication/config failures or HTTP 401/403, and 1 otherwise.

## Run records and read-only recovery

Every main execution path writes a non-secret `run-record.json` before creating
remote resources (in `--artifact-dir`, or in the user state/cache directory
when no artifact directory is given; its `nextStep` contains the concrete
`viya-cli recover --run-record <path>` command) and updates it as soon as
session, job, file set, or request IDs are known. Before any job POST it
persists `submitting`; if that write fails, the POST is not sent. A process
killed after the server received the POST leaves `submitting`, so the next
read-only recovery conservatively reports `submission_unknown` and never
retries, guesses an ID, or converts the state to `not_submitted`. The record
stores the original QC policy and SYSCC/job-condition observations; legacy
records without a policy do not fabricate QC pass/fail (QC remains
`not_run` with an explicit limitation, while SYSCC=8 still cannot become
`succeeded`).

```bash
viya-cli recover --run-record ./artifacts/tlf-001 \
  --artifact-dir ./artifacts/tlf-001-recovery \
  --mount shared=/new/linux/mount -o json
```

`recover` is read-only and validates record schema/version, endpoint,
kind/backend consistency, and applicable project identity before constructing a
client. Missing endpoint, invalid record, wrong environment/project/backend,
and unsupported kind fail with zero network requests and
`environmentVerified=false`. It then only reads existing Compute jobs/logs,
Batch jobs/file sets, or Job Execution jobs/logs; it never submits, cancels,
or deletes. A new local NAS mount may be supplied; the SAS-side paths, run ID,
and original IDs stay unchanged.

Recovery outcomes are explicit: `query_succeeded`, `still_running` (no
in-progress log/output is accepted as final), `execution_failed_evidence_complete`
(OK is false while evidence is complete), `incomplete`, and
`submission_unknown`. Workflow `run` records persist the selected steps, target
scope, and effective acceptance set; recovery uses those recorded values and
does not require the original workflow YAML on the recovery machine. When the
workflow file is present locally its identity is verified; when it is missing a
limitation is reported. Workflow recovery reuses the same task/evidence paths
and never dispatches new steps. An older workflow record without persisted scope
reports a limitation and cannot be promoted to whole-workflow success. A
succeeded task plus a `not_started`/blocked/incomplete task is not reported as
whole-workflow success, while a diagnostic condition branch skipped by design
is not a false failure. Workflow recovery writes each terminal task's actual log and listing
under `<artifact-dir>/tasks/NN-<id>/` with evidence status, path, and SHA-256;
JSON omits raw text unless `--include-output` is passed. Artifact
or result persistence failure sets `artifactError`, keeps the original failure
reason, exits non-zero, and never reports the evidence as preserved. When
re-verifying artifacts, a recorded original SHA-256 is preserved and the new
observed SHA-256 is recorded and compared: a mismatch is reported as
changed/inconsistent and new bytes are not attributed to the original job; a
missing original hash is reported separately as a first read, not as verified
against original evidence. Verify-only outputs are checked without creating a
local delivery copy; `deliver: local` writes a copy only for a verified match
and records its relative location, bytes, hash, source channel, and original
job/session IDs. Fixed or reference-only paths never prove provenance.

## Migration notes

- `run` text output is a summary by default. `--print-log` prints the collected
  log/listing, including on failure; JSON includes raw text only with
  `--include-output`.
- `batch run` JSON no longer includes STDOUT/STDERR by default. Formal Batch
  delivery (declared expected files) requires a verified job/file-set
  association and a byte-verified independent SAS log discovered from job/file
  set metadata; `--rem-log-path` is the only public Batch-native log path option
  (absolute Pod path or bare remote-output-dir filename). Run-side log overrides
  and public NAS log options were removed from new surfaces; historical records
  with NAS log references still recover read-only. `batch collect --log-file`
  only selects an existing file-set log. Use `--download-only` for an ordinary
  download and `recover --run-record` for persisted-ID recovery without
  resubmitting.
- `run` and `batch` accept `--project`/`--mount` for segment-based
  client-to-Pod path bindings; `workflow` accepts `--mount root=/local/path`
  for its single declared SAS root. Per-run SAS-side program path/dir
  variables are refreshed (cleared when not applicable) on reused sessions;
  `_SASPROGRAMFILE` is never overridden and local paths are never injected into
  SAS code. Result `source` separates local code/hash, derived Pod path, and
  actual Pod-read source/file-set member.
- CLI-managed workflow/Batch output directories under the declared storage
  root are prepared and verified before program code writes (SAS `DLCREATEDIR`
  with option reset, directory identity check, writability probe, `FILEEXIST`/
  abort); fixed or external paths are never created or rewritten. Outputs use a
  per-run directory under the declared path; declared templates are not written
  directly. Use `allocation: fixed` + `verify: reference` for externally managed
  fixed paths. `deliver: local` saves verified bytes exclusively into the
  artifact directory; `verify: bytes` without it is verification only.
- `workflow check/run` is the only public multi-step SAS orchestration entry,
  with conditions, `inputs.from` producer edges, status bindings,
  explicit/default acceptance, `--target` scope persistence, and preflight
  rejection of invalid inputs.
- `workflow --help` stays a short purpose/input/command/example summary. The
  distinction from official Job Flow (deployed job orchestration, triggers, and
  scheduling; this CLI does not create job definitions or timers) is documented
  in the READMEs and Skill instead of the help text.
- Default QC now fails a completed Compute job with SAS `ERROR`. Use `--qc off`
  to restore diagnostic-only behavior.
- `job cancel` updates job state (`PUT .../state?value=canceled`) instead of
  deleting the job record.
- `session cleanup` previews by default; only `--apply` deletes.
  `--dry-run=false` alone is an error. Active sessions, other users' sessions,
  and sessions whose ownership cannot be verified are skipped.
- With several visible Compute contexts and no selector, `run` and
  `workflow run` stop and list candidates instead of choosing the first one.
- The top-level `reports` command is now `va`; resource names stay `report`.
- `--artifact-dir` now requires a new or empty directory and takes a lock.
- `auth status` now separates `ready` from `remoteVerified`; a missing endpoint
  or credentials returns a non-zero exit.
- `va` template mode requires `originalDataSource` when changing the data
  source, uses `changeData`, and rejects `pages`/`objects`.

## Target-environment verification matrix

The following are implemented and unit-tested against local HTTP contracts, but
must still be verified on the target SAS Viya version, license, and permissions:

| Area | Local verification | Pending target verification |
| --- | --- | --- |
| Official `sas-viya` cache | Tolerant parser, profiles, expiry, read-only, mismatch tests | Exact path/format for the installed official CLI version |
| Compute context/session | Priority, ambiguity, pair checks, session reuse | Whether the deployment exposes a session→context link |
| Compute log/listing | Typed line types, paging, fallback, empty/missing/partial, duplicate/misaligned/short/interrupted pages | Media types and paging behavior of the target Compute version |
| Job Execution | Request submit, request-version snapshot, state update, `logLocation`, same-origin, bounded wait failure, conservative HTML/JSON error-log rejection; candidate SDK bounded media-type/status reads under temporary `go.work` | Provider log media type and async behavior at the target version; pinned SDK v1.1.0 still lacks media-type metadata |
| Batch | Return-code presence, default independent SAS log discovery, missing/ambiguous formal failure with kept file set, `--rem-log-path` absolute/bare semantics and mapped/reference collection, v1/v2 field separation, adapter preflight rejection, hidden legacy NAS flag plus historical recovery, `batch collect --log-file` selection only, timeout keep, checkpoint IDs, response-loss no-retry, project/NAS path resolution (mocked) | Batch REST v1/v2 native `logFile`/`listFile`/`outputDir` placement, lockdown/permissions, default file-set log layout, mapped Pod log collection, NAS program start support, uploaded program / NAS Raw read / NAS TFL write / independent SAS log mixed handoff |
| Single-file workflow (only public multi-step entry) | Serial/fan-out/join/independent QC, `depends` success, `.Failed` branch triggered/not-triggered (`skipped`), unknown upstream blocked, `inputs.from` auto dependency and shared success/handoff rule, condition/input/artifact-missing blocking with independent branch continuing, ignored skipped branch vs explicit acceptance failure, untrusted reference rejection, status triple bindings including rootless chains plus stale shared-session reset, SAS name/case-collision validation, duplicate-key/non-string variable preflight rejection, `--target` scope/acceptance persistence and recovery without original YAML, partial vs skipped recovery, directory `DLCREATEDIR`/writability probe/failure marker/option reset, `deliver: local` vs verify-only separation and delivery write failure , Compute file full-path/parent+name identity | Real Viya single-file delivery, target-only QC rerun, SAS-side status bindings, real SAS `DLCREATEDIR`/file-placeholder/unwritable-directory behavior, real ODS/QC negative cases, and real Compute file API/lockdown |
| Project/NAS mapping and discovery | Segment-based client↔Pod mapping for Windows drive/UNC/Linux NFS, nested roots, boundaries, symlinks, spaces/`+`/non-ASCII, conflicts, no-mount reference, row-free CSV/XLSX discovery | Actual SMB/NFS mount semantics, Windows case behavior, SAS `sas7bdat` probe on authorized environment |
| Run records and recovery | Pre-POST `submitting` persistence, rejected vs unknown, process kill after POST, durable IDs, missing-endpoint/wrong-backend zero-request validation, running vs failed-complete recovery, SYSCC/policy reuse and legacy no-QC fabrication, per-node log/listing persistence and `--include-output`, NAS original-hash comparison/first-read distinction, artifact write failure, legacy NAS-log record recovery, workflow record/workflow-file identity, verify-only vs `deliver: local` recovery and changed-hash dual observation, candidate-SDK Compute file read/recovery, no second POST on recovery | Recovery against real retained sessions/file sets and target endpoint identity |
| Result contract | JSON schema for run/workflow/Batch/job/recover/project and actual mocked outputs validated, including `source`, `logDiscovery`, `reference`/`ambiguous` evidence, `deliveryStatus`/`deliveryPath`/`sourceSessionId`, `recoveredPath`; preflight error JSON | Any deployment-specific additional media/error fields |
| REST `api` | Method inference/override, query encoding/order, gateway prefix with normalized OAuth/service base URL, JSON field types/conflicts, binary/file/stdin streaming, include/silent header filtering, profile/CA/OAuth reuse, OAuth and service redirect refusal, pagination link sources/loops/limits/partial output, actual-TTY whole-stream protection including split UTF-8 and formatted/include output with pipe/file/empty-device byte preservation, silent body read failures and distinct stream errors, 401/403 body failure exit-code preservation, local standard status diagnostics, built-in `--jq` timeout/cancellation and value-based `--template` number rules, exit codes, local HTTP/TLS/PTY mocks | Viya media types and collection `links` shapes, server redirects/authorization behavior, and endpoint permissions on the target deployment |
| Synthetic study | Actual CSV/XLSX snapshots, expected cells, SAP 4 subjects/8 visits, workflow example binds table/listing/cells and `qc.sas` writes `qc-result.csv` with its PASS/FAIL conclusion while independently recomputing table denominators and listing cells from raw snapshots; denominator source matches raw demographics; Go expected-file checks are auxiliary | Real SAS execution of the ODS and QC programs (including tampered denominator/visit/missing-value negative runs and generated `qc-result.csv`), visual review of ODS output, comparison with official `sas-viya` on the same synthetic task |
| Windows | CI build/vet/test plus path/mount unit tests | Native install and a mounted-drive plan run (deployment matrix; local cross-build is not native CI) |
| Studio code export | Request/response contract, empty-code refusal, no execution | `getGeneratedCode` availability, path semantics, reading-session side effects |
| VA template create | Atomic `changeData` derivation, structured binding read-back, folder/ID/parameter checks | Report operation support, parameter observability, preview/PDF async |
| Skill install | Files, idempotency, conflicts, OpenCode layout | OpenCode discovery in the user's installed version |

## Worked example (synthetic)

This is the intended human/agent sequence on a target environment. All paths are
local synthetic artifacts; never paste real tenant URLs, tokens, or study data.
The repository examples read the actual `examples/raw/visits_2026-01-01.csv` and
`demographics_2026-01-01.xlsx` snapshots, produce ODS TLF plus same-source
structured cells, and the independent SAS `qc.sas` program recomputes table
group denominators from raw demographics and listing cells from raw visits,
checks 4 distinct subjects and 8 visits, and compares them with the actual
table/listing cells; tampering a denominator, visit value, or missing value
must fail. Go tests validating `examples/expected/` are auxiliary only and do
not replace executing SAS. Automated checks cover counts and structured cells
only; SAP interpretation, ODS appearance, and final approval still require
human review.

```bash
# 1. Human terminal: official login, then read-only inspection
sas-viya --profile clinical auth loginCode
viya-cli auth status --profile clinical
viya-cli project check --file examples/project.yaml \
  --mount shared=/mnt/sas/project/cm000/00000/demo -o json

# 2. Choose a Compute context without creating a session
viya-cli compute contexts -o json

# 3a. Offline preflight the single-file workflow (zero remote requests)
viya-cli workflow check --file examples/workflow.yaml \
  --mount root=/mnt/sas/project/cm000/00000/demo -o json
viya-cli workflow run --file examples/workflow.yaml \
  --mount root=/mnt/sas/project/cm000/00000/demo \
  --artifact-dir ./artifacts/workflow-001 -o json

# 4. Negative example: a failing program is evidence, not a pass
viya-cli run --file examples/sas/negative-error.sas \
  --artifact-dir ./artifacts/run-001 -o json

# 5. Fix and rerun into a NEW directory; inspect log, result, manifest
viya-cli run --file examples/sas/negative-error.sas \
  --artifact-dir ./artifacts/run-002 --qc strict -o json

# 6. Run the target-only QC pass into a new scope; check/record/recover keep
#    the same selected steps and effective acceptance set.
viya-cli workflow run --file examples/workflow.yaml --target qc \
  --mount root=/mnt/sas/project/cm000/00000/demo \
  --artifact-dir ./artifacts/qc-001 -o json

# 7. Read-only recovery after a local wait timeout: same environment, optionally
#    a new local mount; never resubmits or dispatches new steps.
viya-cli recover --run-record ./artifacts/workflow-001 \
  --artifact-dir ./artifacts/workflow-001-recovery \
  --mount root=/mnt/sas/project/cm000/00000/demo -o json

# 8. Formal Batch delivery must preserve the independent SAS log too
viya-cli batch run --file tlf.sas --context-name "SAS Batch" \
  --artifact-dir ./artifacts/tlf-001 \
  --expect-file output/ae.rtf --expect-file output/ae.pdf -o json
```

Deployed Studio flow and an approved dashboard template:

```bash
viya-cli job requests --limit 20
viya-cli job execute --request-id <request-id> --artifact-dir ./artifacts/flow-001 -o json
viya-cli va plan --file examples/report.yaml --check -o json
viya-cli va create --file examples/report.yaml -o json
viya-cli va preview --id <new-report-id> --format png --out ./preview/report.png
```

If the flow exits due to a local timeout, use `recover --run-record <dir>` with
the same target environment; `session evidence`, `job status`/`job log`, and
`batch collect` remain explicit by-ID manual entry points but are not bound to
the original environment. If preview returns `pending`, record the job
reference and do not call the dashboard verified.

## Examples

Synthetic data only. No real tenant URLs, credentials, study data, or production
logs belong in this repository.

- `examples/workflow.yaml`: the single-file synthetic delivery workflow with
  optional study metadata, input snapshots, table/listing/cells handoffs,
  independent `qc.sas` generating `qc-result.csv`, `deliver: local` ODS outputs,
  and acceptance requirements.
- `examples/project.yaml`: machine-independent storage roots, references, TFL
  shells, run defaults, and review rules.
- `examples/sap/syn-001-excerpt.md`: synthetic SAP excerpt and denominator rule.
- `examples/shells/`: synthetic TFL shell excerpts for Table 14.1.1 and Listing 14.1.2.
- `examples/raw/`: synthetic raw CSV and Excel (`.xlsx`) snapshots.
- `examples/expected/`: independently derived structured cell expectations for
  Table 14.1.1 and Listing 14.1.2.
- `examples/macros/setup.sas`: synthetic shared macro template.
- `examples/sas/`: synthetic programs used by the diamond and
  `negative-error.sas` for failing/recovery drills.
- `examples/report.yaml`: Visual Analytics template spec
- `workflow.schema.json`, `project.schema.json`, `report.schema.json`,
  `result.schema.json`: versioned input and result schemas
- `skills/clinical-stats/`: embedded agent skill and references

## Help and contributing

- **Installed but not connected?** Check the resolved profile with
  `auth status -o json`. `ready` is local readiness; `remoteVerified` requires
  `--check` against the intended environment. See the [sign-in guide](docs/install.md#4-connect-to-sas-viya).
- **Compute context is ambiguous?** Use `compute contexts` with the same
  profile, then pass the intended `--context-id` or `--context-name`.
- **Need help or found a bug?** Search or open a [GitHub issue](https://github.com/dingdayu/viya-cli/issues).
  Include the CLI version, platform, and a sanitized reproduction using
  synthetic inputs. See [CONTRIBUTING.md](CONTRIBUTING.md) for details.
- **Changing the project?** Start with [CONTRIBUTING.md](CONTRIBUTING.md) and
  [AGENTS.md](AGENTS.md). For an Agent using an installed binary, see
  [SKILLS.md](SKILLS.md) or the compact [llms.txt](llms.txt) index.

Licensed under the [MIT License](LICENSE). See the [Code of Conduct](CODE_OF_CONDUCT.md).
