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

## Install

**Release status:** The standalone CLI is preparing its first RC. Source
builds require go-viya `v1.1.0`; the download commands apply once the signed
RC is published.

Use the Linux amd64 archive from [GitHub Releases](https://github.com/dingdayu/viya-cli/releases).
In an empty directory, use `gh` and Cosign v3.0.5 to verify the signature and
checksum before extraction. The first candidate tag is shown below.

```bash
(
  set -eu
  tag=v1.0.0-rc.1
  archive="viya-cli_${tag}_linux_amd64.tar.gz"
  gh release download "$tag" --repo dingdayu/viya-cli \
    --pattern "$archive" --pattern "$archive.sha256" --pattern "$archive.sigstore.json"
  cosign verify-blob --bundle "$archive.sigstore.json" \
    --certificate-oidc-issuer https://token.actions.githubusercontent.com \
    --certificate-identity "https://github.com/dingdayu/viya-cli/.github/workflows/release.yml@refs/tags/$tag" \
    "$archive"
  test "$(sha256sum -- "$archive")" = "$(cat -- "$archive.sha256")"
  tar -xzf "$archive"
  ./viya-cli --version
  ./viya-cli skills install --project
)
```

Once the CLI tag is available, source installation is also supported:

```bash
GOWORK=off go install github.com/dingdayu/viya-cli@v1.0.0-rc.1
```

From a checkout, use `GOWORK=off go build .` (requires published SDK v1.1.0).
See the [release runbook](docs/release.md) for draft acceptance and recovery.

## Authentication and environment

Humans should complete the official login in their own terminal:

```bash
sas-viya auth login --profile clinical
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

Resolution priority is flags, workflow project config, user config, environment,
then profile. An explicit `--context-name` is not overridden by a lower-priority
ID. Ambiguous names stop and list candidates. With no selector and several
contexts, the CLI stops instead of choosing the first one.

## Choose a command

| Task | Command | Execution model |
| --- | --- | --- |
| Run one SAS program now | `run` | Synchronous Compute job in a session |
| Run Git-managed SAS steps | `workflow` | Local YAML/JSON plan, one Compute job per step |
| Submit ad hoc asynchronous code | `jobs submit` | Job Execution service |
| Run an already deployed Studio flow | `jobs execute --request-id <id>` | Persisted Job Execution request |
| Isolated launcher + file set | `batch run` | Batch context, file set, STDOUT/STDERR/files |
| Recover Batch files | `batch collect` | Existing file set; never resubmits |
| Recover Compute evidence | `session evidence` | Existing session/job ID; never resubmits |
| Review Studio-generated code | `studio export-code` | Writes code only; never executes |
| Create a dashboard from an approved template | `reports plan` / `reports create` | Visual Analytics report operations |
| Render a dashboard | `reports preview` | PNG/PDF, optional object scope |

`run`/`workflow` use Compute sessions. `jobs` uses Job Execution. `batch` needs a
Batch context and file set and cannot share WORK or macros. `reports` writes
Visual Analytics reports, not ODS TLF files.

## Run, QC, and evidence

```bash
viya-cli run --file program.sas --artifact-dir ./artifacts/run-001 -o json
viya-cli run --file program.sas --qc strict --print-log
```

The result separates execution, QC, and evidence:

- `status`: `succeeded`, `warning`, `failed`, `canceled`, `timedOut`, `unknown`
- `qc.status`: `passed`, `failed`, `incomplete`, `not_run`
- `evidence.log.status`: `complete`, `partial`, `empty`, `missing`, `not_requested`
- `jobConditionKnown` and `syscc`: unknown SYSCC is not reported as 0
- `diagnostics`, `warnings`, `resume`, `artifactDir`, `errorCode`, `phase`

JSON is bounded by default: raw log and listing text are collected for QC and
artifacts but included only with `--include-output` (or printed in text mode
with `--print-log`).

Default QC is `errors`: a Compute job that reports `completed` but whose log has
a SAS `ERROR` fails. `--qc warnings` (or the legacy `--fail-on-warning`) also
fails on warnings. Remote warnings (SYSCC=1 or a Compute warning state) follow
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

The SAS program generates RTF/PDF with ODS. The CLI collects declared files from
the Batch file set, verifies name/size/hash, and records the source job. Results
separate SAS execution (`status`) from `deliverables` (`collected`, `missing`,
`unreadable`, `incomplete`, `unsupported`). The file set is kept while a job may
still use it, after a timeout or unknown state, and until expected files are
collected. A completed job with missing output is not a deliverable success.
`--expect-file` requires `--artifact-dir` and duplicate names are rejected before
submission. Collection honors `--timeout`, streams with a local byte bound, and
rejects HTML error pages, truncated responses, and invalid RTF/PDF signatures;
such failures keep the file set and recovery IDs. `batch run` does not include
STDOUT/STDERR in JSON unless `--include-output` is passed.

To recover a collection after a local timeout or interruption without
resubmitting, use the file set and job IDs already recorded:

```bash
viya-cli batch collect --file-set fs-123 --job job-123 \
  --artifact-dir ./artifacts/tlf-001-recovery \
  --expect-file output/ae.rtf --expect-file output/ae.pdf -o json
```

`batch collect` only reads the file set. It never creates a job, deletes a file
set, or claims the original run succeeded.

## Workflow plans

```bash
viya-cli workflow validate --file workflow.yaml   # syntax and schema only
viya-cli workflow check --file workflow.yaml      # files, paths, output conflicts
viya-cli workflow run --file workflow.yaml --artifact-dir ./artifacts/wf-001 -o json
```

`workflow` is a local Git-managed Compute plan, not a Studio flow. Serial steps
share the default session; isolated parallel branches get separate sessions.
Shared sessions share WORK and macros. Output paths may not escape the plan
directory, may not already exist, and may not be declared by two steps.
Top-level `outputs` declare required remote files; because the Compute/workflow
collection channel is not verified, the delivery is reported as `unsupported`
and the command returns non-zero rather than claiming the files were collected.
Use `batch run --expect-file` for verified ODS collection.

If a local wait stops, the workflow keeps its sessions and reports their IDs;
`session evidence` can read the job log and listing later without resubmitting.

## Studio flows and code review

```bash
viya-cli jobs requests --limit 20
viya-cli jobs execute --request-id <id> --artifact-dir ./artifacts/flow-001 -o json
```

`jobs execute` uses the official “submit the specified job request” operation.
It records the request ID, version/modified time, actual job ID, log evidence,
and artifacts. When the job response includes a `jobRequest` snapshot, its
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

## Visual Analytics dashboards

```bash
viya-cli reports plan --file dashboard.yaml -o json     # zero writes
viya-cli reports create --file dashboard.yaml -o json
viya-cli reports preview --id <report-id> --format png --out ./preview/dashboard.png
```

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
the verified capability boundary. `reports preview` supports PNG/PDF and an
optional object label. Unsupported filters and failed renders fail; there is no
silent fallback to an unfiltered or whole-report export. A same-origin
asynchronous export is reported as `pending` with the job location and no file;
a PNG signature without a complete image structure is not rendered. The CLI does
not claim the dashboard is accepted until a bounded download of the expected
media type succeeds and the persisted metadata/content can be verified.

A dashboard is an operational/QC product. It is separate from formal ODS TLF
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

- Text is a bounded human summary: status, QC, diagnostics, IDs, artifact
  location, and warnings. `--print-log` prints full log/listing text.
- `-o json` is the stable machine interface. `schemaVersion` is versioned; new
  fields may be added.
- `ok` is not sufficient on its own. Check `status`, `qc.status`,
  `evidence.*.status`, `deliverables`, `errorCode`, and `phase`.
- Exit codes: 0 pass, 1 general failure, 2 usage/preflight, 3 authentication,
  4 QC gate, 5 artifact/evidence.
- Raw file content (for example `files download`) is not a structured JSON
  result.

## Migration notes

- `run` text output is now a summary. Use `--print-log` for the previous full
  log/listing stream; JSON includes raw text only with `--include-output`.
- `batch run` JSON no longer includes STDOUT/STDERR by default. Pass
  `--include-output` for the previous behavior; use `batch collect` to recover
  files without resubmitting.
- Default QC now fails a completed Compute job with SAS `ERROR`. Use `--qc off`
  to restore diagnostic-only behavior.
- `jobs cancel` updates job state (`PUT .../state?value=canceled`) instead of
  deleting the job record.
- `session cleanup` previews by default; only `--apply` deletes.
  `--dry-run=false` alone is an error. Active sessions, other users' sessions,
  and sessions whose ownership cannot be verified are skipped.
- With several visible Compute contexts and no selector, `run`/`workflow` now
  stop and list candidates instead of choosing the first one.
- `--artifact-dir` now requires a new or empty directory and takes a lock.
- `auth status` now separates `ready` from `remoteVerified`; a missing endpoint
  or credentials returns a non-zero exit.
- `reports` template mode requires `originalDataSource` when changing the data
  source, uses `changeData`, and rejects `pages`/`objects`.

## Target-environment verification matrix

The following are implemented and unit-tested against local HTTP contracts, but
must still be verified on the target SAS Viya version, license, and permissions:

| Area | Local verification | Pending target verification |
| --- | --- | --- |
| Official `sas-viya` cache | Tolerant parser, profiles, expiry, read-only, mismatch tests | Exact path/format for the installed official CLI version |
| Compute context/session | Priority, ambiguity, pair checks, session reuse | Whether the deployment exposes a session→context link |
| Compute log/listing | Typed line types, paging, fallback, empty/missing/partial, duplicate/misaligned/short/interrupted pages | Media types and paging behavior of the target Compute version |
| Job Execution | Request submit, request-version snapshot, state update, `logLocation`, same-origin, bounded wait failure | Provider log media type and async behavior |
| Batch | Return-code presence, timeout keep, expected file collection, `batch collect` recovery | File set output layout and permissions |
| Studio code export | Request/response contract, empty-code refusal, no execution | `getGeneratedCode` availability, path semantics, reading-session side effects |
| VA template create | Atomic `changeData` derivation, structured binding read-back, folder/ID/parameter checks | Report operation support, parameter observability, preview/PDF async |
| Skill install | Files, idempotency, conflicts, OpenCode layout | OpenCode discovery in the user's installed version |

## Worked example (synthetic)

This is the intended human/agent sequence on a target environment. All paths are
local synthetic artifacts; never paste real tenant URLs, tokens, or study data.

```bash
# 1. Human terminal: official login, then read-only inspection
sas-viya auth login --profile clinical
viya-cli auth status --profile clinical

# 2. Choose a Compute context without creating a session
viya-cli compute contexts -o json

# 3. A failing program is evidence, not a pass
viya-cli run --file program.sas --artifact-dir ./artifacts/run-001 -o json

# 4. Fix the program and rerun into a new directory
viya-cli run --file program.sas --artifact-dir ./artifacts/run-002 --qc strict -o json

# 5. ODS TLF delivery is collected from a Batch file set
viya-cli batch run --file tlf.sas --context-name "SAS Batch" \
  --artifact-dir ./artifacts/tlf-001 \
  --expect-file output/ae.rtf --expect-file output/ae.pdf -o json

# 6. Human QC inspects the collected files and evidence; the CLI does not
#    approve a submission.
```

Deployed Studio flow and an approved dashboard template:

```bash
viya-cli jobs requests --limit 20
viya-cli jobs execute --request-id <request-id> --artifact-dir ./artifacts/flow-001 -o json
viya-cli reports plan --file examples/dashboard.yaml --check -o json
viya-cli reports create --file examples/dashboard.yaml -o json
viya-cli reports preview --id <new-report-id> --format png --out ./preview/dashboard.png
```

If the flow exits due to a local timeout, use `session evidence` (Compute) or
`jobs status`/`jobs log` (Job Execution) with the preserved IDs; do not
resubmit. If Batch collection is interrupted, use `batch collect` with the
preserved file-set ID. If preview returns `pending`, record the job reference
and do not call the dashboard verified.

## Examples

Synthetic data only. No real tenant URLs, credentials, study data, or production
logs belong in this repository.

- `examples/workflow.yaml`, `examples/workflow.json`: Compute workflow plans
- `examples/dashboard.yaml`: Visual Analytics template spec
- `report.schema.json`: dashboard spec schema
- `workflow.schema.json`, `workflow-user.schema.json`: workflow schemas
- `skills/clinical-stats/`: embedded agent skill and references

See [SKILLS.md](SKILLS.md) for the agent workflow and
[llms.txt](llms.txt) for the compact agent index.
