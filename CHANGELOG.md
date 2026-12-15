# Changelog

## v1.0.0-rc.1

- First independent candidate for the SAS Viya CLI. Carries over Compute and
  workflow execution, Batch deliverables, Job Execution, Studio code export,
  Visual Analytics, and the embedded `clinical-stats` skill.
- Batch rejects partial file downloads and preserves the file set and recovery
  IDs. Compute strict QC rejects a typed collection whose reported count
  changes to zero.
- The Linux amd64 archive has a SHA-256 checksum and a Sigstore bundle signed
  by the protected tag's release workflow. Requires go-viya v1.1.0 to build.
