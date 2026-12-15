# Dashboard plan and template workflow

`reports` creates Visual Analytics reports. It does not generate ODS TLF files;
those come from SAS programs and are collected as execution artifacts.

## Spec (version 1)

```yaml
version: 1
templateReportId: 2f0c7c1e-0000-0000-0000-000000000000
targetFolder: /folders/folders/@myFolder
name: ADAE Overview - QC
originalDataSource:
  server: cas-shared-default
  library: Public
  table: ADAE_TEMPLATE
dataSource:
  server: cas-shared-default
  library: Public
  table: ADAE_SUMMARY
parameters:
  P_VALUE: "0.05"
```

Template mode with a data source change requires `originalDataSource`; the CLI
uses `changeData` from that source to `dataSource`. Template mode rejects
`pages`/`objects` instead of silently ignoring them.

From-scratch mode is deliberately small. Supported object types are
`barChart`, `pieChart`, and `listTable`; anything else is rejected as outside
the verified capability boundary. Pages may be declared with `pages`; objects
may reference a page label and data roles.

## Plan first

```bash
viya-cli reports plan --file dashboard.yaml -o json
viya-cli reports plan --file dashboard.yaml --check -o json
```

`plan` parses, validates, and prints the resolved mode, target folder, data
source, parameters, page/object plan, and write list. By default it performs no
HTTP requests and writes nothing. `--check` adds a bounded read-only preflight of
the template, its original source, the target folder, and the replacement CAS
table.

## Create

```bash
viya-cli reports create --file dashboard.yaml -o json
```

Template mode:

1. Derive a new report with `resultNameConflict=abort` and `changeData` from
   `originalDataSource` to `dataSource` in one operation request.
2. Apply `setParameterValue` in the same request.
3. Read report metadata and structured content back.
4. Compare actual report ID, name, folder, CAS server/library/table, and
   parameter values; report `bindingStatus`, `verified`, `verification`, and
   `previewStatus`.

If the derive conflicts with an existing name, create fails; it never overwrites.
If the content still contains the template source, a table name only appears in
a title, the same table exists in another library, a parameter value differs, or
a different report ID is returned, create does not verify. If the report exists
but verification fails, the result is `partial` with the report ID and recovery
guidance. No step modifies the template.

## Preview

```bash
viya-cli reports preview --id <id> --format png --out ./preview/dashboard.png
viya-cli reports preview --id <id> --format png --object "AE Table" --out ./preview/table.png
```

Requested object scope is passed to the export. A failed render fails the
command; it does not fall back to the whole report. Filters are rejected because
the API path used here cannot apply them. A same-origin asynchronous export is
reported as `pending` with a job location and no file; do not describe the
dashboard as accepted until a bounded download of the expected media type
succeeds.

## Human confirmation

Before `create`, show the user:

- template report ID and last modified/version, when available;
- original and replacement data sources, metric denominator, and applicable filters;
- target folder and new report name;
- parameters and expected changes;
- that the template is derived with changeData, not edited.

After `create`, return the new report ID, actual binding, verification status,
and the preview file path. Confirm the dashboard is an operational/QC product,
separate from formal TLF delivery.
