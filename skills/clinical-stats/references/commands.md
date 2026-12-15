# Command reference

All commands accept `-o json` for structured output. Check `ok` first, then
`errorCode`, `phase`, `status`, and `qc.status`.

| Command | Purpose |
| --- | --- |
| `auth status [--check]` | Read-only profile/endpoint/auth/expiry summary; `--check` uses `@currentUser` |
| `compute contexts` | Read-only Compute context discovery |
| `run --file/--code` | One synchronous Compute execution with diagnostics/QC |
| `workflow validate/check/run` | Local Git-managed Compute plan |
| `jobs submit` | Ad-hoc asynchronous Job Execution code |
| `jobs execute --request-id` | Already deployed Job Execution request / Studio flow |
| `jobs status/log/cancel` | Job Execution inspection and state update |
| `batch run` | Batch context + file set + expected output collection |
| `batch collect` | Recover files from an existing file set without resubmitting |
| `session evidence` | Recover Compute log/listing by session and job ID |
| `studio export-code` | Export Studio-generated SAS for review |
| `reports list/get` | Inspect existing reports |
| `reports plan [--check]/create` | Plan or create an approved Visual Analytics dashboard |
| `reports preview` | Render PNG/PDF without filters or fallback |
| `session list/get/delete/cleanup` | Inspect/reclaim Compute sessions |

## Exit codes

| Code | Meaning |
| --- | --- |
| 0 | Requested operation and its configured gate passed |
| 1 | General execution, QC, evidence, or request failure |
| 2 | Usage or preflight failure |
| 3 | Authentication failure |
| 4 | QC gate failure |
| 5 | Artifact or evidence failure |

The JSON envelope is versioned (`schemaVersion`). New fields may be added; do
not depend on fields that are not documented.

## Artifacts

`run`, `workflow`, `batch`, `jobs execute`, `reports create`, and `session evidence`
accept `--artifact-dir`. The directory must be new or empty. Manifests record
IDs, status, evidence, QC, relative paths, and hashes. Full SAS output is
embedded in JSON only with `--include-output`; text output is a bounded summary
unless `--print-log` is used.

## Limitations to state explicitly

- Compute session representations may not expose their context; the CLI marks it
  unverified rather than guessing.
- From-scratch dashboards support only barChart, pieChart, and listTable.
- A same-origin asynchronous preview is pending with a job reference; it is not
  an accepted dashboard.
- Visual Analytics filters are not supported by the preview command.
- Batch and Compute recovery commands never resubmit a job.
- Official CLI cache layout and real API behavior must be verified on the target
  SAS Viya version, license, and permissions.
