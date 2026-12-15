#!/usr/bin/env bash
set -euo pipefail

archive="${1:?archive path required}"
tag="${2:?expected tag required}"
commit="${3:?expected commit required}"
[[ "$tag" =~ ^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(-rc\.[1-9][0-9]*)?$ ]]
[[ "$commit" =~ ^[0-9a-f]{40}$ ]]
test "$(basename -- "$archive")" = "viya-cli_${tag}_linux_amd64.tar.gz"

cosign verify-blob \
  --bundle "$archive.sigstore.json" \
  --certificate-identity "https://github.com/dingdayu/viya-cli/.github/workflows/release.yml@refs/tags/$tag" \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com \
  "$archive"

bash "$(dirname "${BASH_SOURCE[0]}")/smoke-archive.sh" "$archive" "$tag" "$commit"
