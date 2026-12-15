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

./viya-cli workflow validate --file "$root/examples/workflow.yaml"
./viya-cli workflow check --file "$root/examples/workflow.json"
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
