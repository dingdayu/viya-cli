#!/usr/bin/env bash
set -euo pipefail

tag="${1:?expected tag required}"
commit="${2:?expected commit required}"
package="${3:?signed asset directory required}"
repo=dingdayu/viya-cli
archive="viya-cli_${tag}_linux_amd64.tar.gz"
assets=("$archive" "$archive.sha256" "$archive.sigstore.json")
work="$(mktemp -d)"
trap 'rm -rf -- "$work"' EXIT

[[ "$tag" =~ ^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(-rc\.[1-9][0-9]*)?$ ]]
[[ "$commit" =~ ^[0-9a-f]{40}$ ]]
# Verify the remote tag, including the peeled commit for annotated tags.
refs=$(git ls-remote "https://github.com/$repo.git" "refs/tags/$tag" "refs/tags/$tag^{}")
tag_commit=$(awk -v ref="refs/tags/$tag" '$2 == ref { tag = $1 } $2 == ref "^{}" { peeled = $1 } END { print (peeled ? peeled : tag) }' <<< "$refs")
test "$tag_commit" = "$commit"
env -u GH_TOKEN -u GITHUB_TOKEN bash scripts/verify-release.sh "$package/$archive" "$tag" "$commit"

prerelease=false
release_flags=()
if [[ "$tag" == *-rc.* ]]; then
  prerelease=true
  release_flags=(--prerelease --latest=false)
fi

# Extract the release notes for a tag from either the release-please format
# (## [1.0.0](https://...)) or a legacy manual heading (## v1.0.0).
extract_notes() {
  local tag="$1" version="${1#v}" out="$2"
  awk -v tag="$tag" -v version="$version" '
    /^## / {
      if (found) exit
      if ($0 == "## " tag || $0 == "## " version ||
          $0 == "## [" tag "]" || $0 == "## [" version "]" ||
          index($0, "## [" tag "](") == 1 || index($0, "## [" version "](") == 1) {
        found = 1
        next
      }
    }
    found { print }
  ' CHANGELOG.md >"$out"
}

release_view=(gh release view "$tag" --repo "$repo" --json tagName,isDraft,isPrerelease,assets,url)
if ! state=$("${release_view[@]}"); then
  extract_notes "$tag" "$work/notes.md"
  grep -q '[^[:space:]]' "$work/notes.md"
  # The tag must already exist, and a duplicate release is rejected by GitHub.
  gh release create "$tag" --repo "$repo" --verify-tag --draft "${release_flags[@]}" \
    --title "$tag" --notes-file "$work/notes.md"
  state=$("${release_view[@]}")
fi
jq -e --arg tag "$tag" --argjson rc "$prerelease" --arg archive "$archive" '
  .tagName == $tag and .isDraft and .isPrerelease == $rc and
  ([.assets[].name] - [$archive, ($archive + ".sha256"), ($archive + ".sigstore.json")] | length == 0)
' <<< "$state" >/dev/null

mkdir "$work/existing" "$work/draft"
missing=()
for asset in "${assets[@]}"; do
  if jq -e --arg name "$asset" 'any(.assets[]; .name == $name)' <<< "$state" >/dev/null; then
    gh release download "$tag" --repo "$repo" --pattern "$asset" --dir "$work/existing"
    cmp -- "$package/$asset" "$work/existing/$asset"
  else
    missing+=("$package/$asset")
  fi
done
if ((${#missing[@]})); then
  gh release upload "$tag" --repo "$repo" "${missing[@]}"
fi

# Verify exactly the bytes GitHub is serving from its draft.
gh release download "$tag" --repo "$repo" --pattern "$archive" --pattern "$archive.sha256" \
  --pattern "$archive.sigstore.json" --dir "$work/draft"
for asset in "${assets[@]}"; do
  cmp -- "$package/$asset" "$work/draft/$asset"
done
env -u GH_TOKEN -u GITHUB_TOKEN bash scripts/verify-release.sh "$work/draft/$archive" "$tag" "$commit"
jq -r '.url' <<< "$state"
