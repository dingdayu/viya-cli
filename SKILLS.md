---
name: sas-viya-cli-development
description: Find and install the clinical-stats Skill and use viya-cli with an Agent. Repository development instructions are in AGENTS.md.
---

# Use viya-cli with an Agent

The installed binary embeds the [clinical-stats Skill](skills/clinical-stats/SKILL.md)
and its references. The Skill is the user-side operating guide and does not
require a source checkout. [AGENTS.md](AGENTS.md) and
[CONTRIBUTING.md](CONTRIBUTING.md) are for changes to this repository.

## Setup

Follow the [installation and sign-in guide](https://github.com/dingdayu/viya-cli/blob/main/docs/install.md)
to check, install, verify, or upgrade the CLI. From the user's project:

```bash
viya-cli version -o json
viya-cli skills list
viya-cli skills install --project   # ./.opencode/skills
viya-cli skills install --user      # ~/.config/opencode/skills
viya-cli skills install --dir <dir>
```

Choose one installation location. For OpenCode, load the installed
`clinical-stats` Skill; for another Agent, give it the installed `SKILL.md`
and keep the adjacent `references/` directory. Avoid `--force` unless you
intend to replace a locally modified Skill.

Start with offline `auth status -o json`. Confirm the profile before checking
it remotely, and have the user complete any interactive sign-in outside chat.
`auth status` reports machine-readable `reason` and `nextStep` fields so an
Agent can hand off only the required action. Use the installed command's help,
start with a read-only check or plan (`workflow check`, `compute plan check`,
`project check`, or `va plan`), and agree on the target, data, and writes before
running. Single-file workflows use one `sas-workflow` document; `compute plan`
and its versioned schema remain available unchanged. Map NAS
storage with `--mount` (or `VIYA_CLI_STORAGE_MOUNTS`) when the project uses
shared paths. `compute plan check` resolves conflicts on actual SAS-side paths
(and mapped local aliases) offline; `compute plan run` writes CLI-managed
outputs into a per-run namespace, prepares/verifies only CLI-managed directories
under the declared root, and blocks dependent tasks on missing/unverified
inputs. `deliver: local` saves verified bytes into the artifact directory while
verify-only outputs stay `verified`; recovery never resubmits or dispatches new
workflow steps. After a timeout or lost response, preserve the remote IDs and use
`viya-cli recover --run-record <artifact-dir>` for read-only recovery; it
verifies the original endpoint/project identity, allows a new local NAS mapping,
and never resubmits. Formal Batch delivery requires a verified job/file-set
association, all expected files, and an independent SAS log; STDOUT/STDERR are
not a substitute. Full logs and data should remain in the approved environment.
`result.schema.json` defines the versioned result contracts. The
[compact index](llms.txt) is a discovery aid; the installed Skill and its
references describe the shipped commands in detail.

## References

- [Command selection and example flags](skills/clinical-stats/references/commands.md)
- [Authentication and profile selection](skills/clinical-stats/references/auth.md)
- [Evidence, data handling, and human review](skills/clinical-stats/references/safety.md)
- [Approved Visual Analytics report templates](skills/clinical-stats/references/dashboard.md)
- [Target-environment verification matrix](README.md#target-environment-verification-matrix)
