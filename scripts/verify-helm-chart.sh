#!/usr/bin/env bash

set -euo pipefail

version="${1#v}"
destination="${2:?usage: verify-helm-chart.sh <version> <destination>}"

if [[ -z "$version" ]]; then
  printf 'chart version is required\n' >&2
  exit 2
fi

archive="backup-server-${version}.tgz"
helm package helm/backup-server --version "$version" --app-version "$version" --destination "$destination"
helm lint --strict "$destination/$archive" \
  --set "image.tag=$version" \
  --set configExistingSecret=chart-lint-config
