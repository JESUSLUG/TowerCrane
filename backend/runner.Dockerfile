# TowerCrane runner: the image every plan, apply and destroy runs in when
# TOWERCRANE_RUNNER=docker. One throwaway container per operation, created
# and removed by the TowerCrane server (see internal/iac/runner_docker.go).
#
# It holds only the engines chosen with ENGINES and what modules need to download sources. The
# server's code, configuration and secrets are never in it.
#
#   docker build -f runner.Dockerfile -t towercrane-runner:latest .
#   (docker compose builds it as the "runner" service, with ENGINES taken
#   from TOWERCRANE_ENGINES.)

# Comma-separated: opentofu, terragrunt (which runs on top of it).
ARG ENGINES=opentofu,terragrunt
ARG TOFU_VERSION=1.13.9
ARG TERRAGRUNT_VERSION=v1.2.1

# OpenTofu binary from the official "minimal" image: since 1.10 the regular
# image refuses to be a base for other images. Keep this version in line
# with what the repositories need (e.g. S3 use_lockfile needs >= 1.10).
FROM ghcr.io/opentofu/opentofu:${TOFU_VERSION}-minimal AS tofu

# The chosen engines, in /engines. Downloads are verified against the release
# checksums. An unknown name fails the build.
FROM alpine:3.20 AS engines
ARG ENGINES
ARG TERRAGRUNT_VERSION
RUN apk --no-cache add curl
COPY --from=tofu /usr/local/bin/tofu /tmp/tofu
RUN set -eu; mkdir -p /engines; cd /tmp; \
    for engine in $(echo "$ENGINES" | tr 'A-Z,' 'a-z '); do \
      case "$engine" in \
        opentofu) \
          install -m 0755 tofu /engines/tofu ;; \
        terragrunt) \
          url="https://github.com/gruntwork-io/terragrunt/releases/download/${TERRAGRUNT_VERSION}"; \
          curl -fsSLO --retry 5 --retry-all-errors "$url/terragrunt_linux_amd64"; \
          curl -fsSLO --retry 5 --retry-all-errors "$url/SHA256SUMS"; \
          grep " terragrunt_linux_amd64$" SHA256SUMS | sha256sum -c -; \
          install -m 0755 terragrunt_linux_amd64 /engines/terragrunt ;; \
        *) \
          echo "ENGINES: unknown engine '$engine' (this image has opentofu, terragrunt)" >&2; exit 1 ;; \
      esac; \
    done; \
    ls /engines | grep -qvx terragrunt || { echo "ENGINES: opentofu is needed" >&2; exit 1; }

FROM alpine:3.20
LABEL org.opencontainers.image.title="towercrane-runner" \
      org.opencontainers.image.description="Sandbox for TowerCrane plan/apply/destroy operations"
# TowerCrane reads it to tell when the image lacks an engine it needs.
ARG ENGINES
LABEL towercrane.engines="${ENGINES}"

# ca-certificates: provider registries and cloud APIs over TLS.
# git, openssh-client: module sources such as git::https://... or git@...
RUN apk --no-cache add ca-certificates git openssh-client
COPY --from=engines /engines/ /usr/local/bin/

# The unprivileged user operations run as (TOWERCRANE_RUNNER_USER), and the
# /work directory it owns: the anonymous volume mounted there per operation
# takes this owner.
RUN addgroup -S -g 10001 runner && adduser -S -D -H -u 10001 -G runner -h /tmp runner \
 && mkdir -p /work && chown runner:runner /work
USER 10001:10001
WORKDIR /work
