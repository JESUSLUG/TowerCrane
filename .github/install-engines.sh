#!/usr/bin/env bash
# Installs engines at the versions of backend/Dockerfile, for the workflows:
#
#   .github/install-engines.sh opentofu terragrunt
set -euo pipefail
dockerfile="$(dirname "$0")/../backend/Dockerfile"
version() { sed -n "s/^ARG $1=//p" "$dockerfile"; }
bin="${ENGINES_DIR:-/usr/local/bin}"
sudo=
[ -w "$bin" ] || sudo=sudo
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

for engine in "$@"; do
  case "$engine" in
    opentofu)
      image="ghcr.io/opentofu/opentofu:$(version TOFU_VERSION)-minimal"
      container=$(docker create "$image")
      docker cp "$container:/usr/local/bin/tofu" "$tmp/tofu"
      docker rm "$container" >/dev/null
      $sudo install -m 0755 "$tmp/tofu" "$bin/tofu"
      "$bin/tofu" version ;;
    terragrunt)
      url="https://github.com/gruntwork-io/terragrunt/releases/download/$(version TERRAGRUNT_VERSION)"
      file=terragrunt_linux_amd64
      (cd "$tmp" && curl -fsSLO --retry 5 --retry-all-errors "$url/$file" &&
        curl -fsSLO --retry 5 --retry-all-errors "$url/SHA256SUMS" &&
        grep " $file\$" SHA256SUMS | sha256sum -c -)
      $sudo install -m 0755 "$tmp/$file" "$bin/terragrunt"
      "$bin/terragrunt" --version ;;
    *) echo "unknown engine: $engine" >&2; exit 1 ;;
  esac
done
