#!/usr/bin/env bash

set -euo pipefail

install_dir="${1:?usage: setup-helm.sh <install-directory>}"
helm_version="4.3.3"
helm_sha256="6cdf79e68da335e67f615c89c9ff090ff4733dbfef5ee8fd5f93ffbdd7460656"
archive="helm-v${helm_version}-linux-amd64.tar.gz"

mkdir -p "$install_dir"
curl --fail --silent --show-error --location --retry 3 \
  "https://get.helm.sh/$archive" --output "$install_dir/$archive"
printf '%s  %s\n' "$helm_sha256" "$install_dir/$archive" | sha256sum --check
tar --extract --gzip --file "$install_dir/$archive" --directory "$install_dir" \
  --strip-components=1 linux-amd64/helm
rm "$install_dir/$archive"

if [[ -n "${GITHUB_PATH:-}" ]]; then
  printf '%s\n' "$install_dir" >> "$GITHUB_PATH"
fi
"$install_dir/helm" version --short
