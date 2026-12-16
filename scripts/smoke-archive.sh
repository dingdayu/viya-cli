#!/usr/bin/env bash
set -euo pipefail

archive="$(realpath "${1:?archive path required}")"
version="${2:?expected version required}"
commit="${3:?expected commit required}"
root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
work="$(mktemp -d)"
trap 'rm -rf -- "$work"' EXIT

# Check that the checksum describes exactly the selected archive.
(
  cd "$(dirname "$archive")"
  name="$(basename "$archive")"
  test "$(sha256sum -- "$name")" = "$(cat -- "$name.sha256")"
)
test "$(tar -tzf "$archive" | LC_ALL=C sort)" = $'LICENSE\nREADME.md\nREADME.zh.md\nviya-cli'
tar -xzf "$archive" -C "$work"
cd "$work"
test -x ./viya-cli
./viya-cli --version | grep -F "viya-cli $version"
./viya-cli version -o json | jq -e --arg version "$version" --arg commit "$commit" \
  '.version == $version and .commit == $commit and .platform == "linux/amd64" and
   (.buildDate | test("^[0-9]{4}-[0-9]{2}-[0-9]{2}T.*Z$"))'

jq -e '.["$defs"].run and .["$defs"].workflowRun and .["$defs"].workflowCheck and .["$defs"].computePlanRun and .["$defs"].batchRun and .["$defs"].batchCollect and .["$defs"].jobExecute and .["$defs"].recover and .["$defs"].projectCheck' "$root/result.schema.json" >/dev/null
./viya-cli compute plan check --file "$root/examples/plan-reference.yaml" -o json | jq -e '.ok and (.schemaVersion == 1)'
./viya-cli workflow check --file "$root/examples/workflow.yaml" --mount root="$root/examples" -o json | jq -e '.ok and (.kind == "sas-workflow") and (.schemaVersion == 1)'
./viya-cli workflow --help > workflow-help.txt
grep -F "workflow check" workflow-help.txt >/dev/null
grep -F "workflow run" workflow-help.txt >/dev/null
if grep -E "Job Flow|Studio Flow|Argo" workflow-help.txt >/dev/null; then
  echo 'workflow --help must not mention official orchestrators' >&2
  exit 1
fi
./viya-cli project check --file "$root/examples/project.yaml" -o json | jq -e '.ok and (.raw[0].discovery.status == "uncheckable")'
./viya-cli recover --help | grep -F "collect existing Compute"
./viya-cli batch collect --help | grep -F "download-only"
./viya-cli batch run --help | grep -F -- "--rem-log-path"
if ./viya-cli batch run --help | grep -q -- "--log-nas"; then
  echo 'legacy --log-nas must stay hidden' >&2
  exit 1
fi
./viya-cli va --help | grep -F "SAS Visual Analytics reports"
./viya-cli skills list
./viya-cli skills install --project
./viya-cli skills install --project | grep -F 'no files changed'
skill=.opencode/skills/clinical-stats/SKILL.md
cmp "$skill" "$root/skills/clinical-stats/SKILL.md"
diff -r .opencode/skills/clinical-stats/references "$root/skills/clinical-stats/references"
printf '\nlocal change\n' >> "$skill"
cp "$skill" edited-skill.md
if ./viya-cli skills install --project; then
  echo 'Expected skill installation to reject the conflicting file' >&2
  exit 1
fi
cmp edited-skill.md "$skill"
