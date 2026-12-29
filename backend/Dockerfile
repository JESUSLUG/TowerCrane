# TowerCrane's server, with the engines it runs (see docs/RUNNER.md).

# Comma-separated: opentofu, terragrunt (which runs on top of it). docker
# compose takes it from TOWERCRANE_ENGINES.
ARG ENGINES=opentofu,terragrunt
ARG TOFU_VERSION=1.13.9
ARG TERRAGRUNT_VERSION=v1.2.1

FROM golang:1.26-alpine AS builder

WORKDIR /app
COPY go.mod go.sum ./
RUN go mod download

COPY . .
RUN CGO_ENABLED=0 GOOS=linux go build -o towercrane ./cmd

# OpenTofu binary from the official "minimal" image: since 1.10 the regular
# image refuses to be a base for other images. Keep this version in line
# with what the repositories need (e.g. S3 use_lockfile needs >= 1.10).
FROM ghcr.io/opentofu/opentofu:${TOFU_VERSION}-minimal AS tofu

# The chosen engines, in /engines. Downloads are verified against the release
# checksums. An unknown name fails the build.
FROM alpine:3.20 AS engines
ARG ENGINES
ARG TERRAGRUNT_VERSION
ARG TARGETARCH
RUN apk --no-cache add curl
COPY --from=tofu /usr/local/bin/tofu /tmp/tofu
RUN set -eu; mkdir -p /engines; cd /tmp; \
    for engine in $(echo "$ENGINES" | tr 'A-Z,' 'a-z '); do \
      case "$engine" in \
        opentofu) \
          install -m 0755 tofu /engines/tofu ;; \
        terragrunt) \
          url="https://github.com/gruntwork-io/terragrunt/releases/download/${TERRAGRUNT_VERSION}"; \
          file="terragrunt_linux_${TARGETARCH:-amd64}"; \
          curl -fsSLO --retry 5 --retry-all-errors "$url/$file"; \
          curl -fsSLO --retry 5 --retry-all-errors "$url/SHA256SUMS"; \
          grep " $file\$" SHA256SUMS | sha256sum -c -; \
          install -m 0755 "$file" /engines/terragrunt ;; \
        *) \
          echo "ENGINES: unknown engine '$engine' (this image has opentofu, terragrunt)" >&2; exit 1 ;; \
      esac; \
    done; \
    ls /engines | grep -qvx terragrunt || { echo "ENGINES: opentofu is needed" >&2; exit 1; }

FROM alpine:3.20
# git: clones repositories. git, openssh-client: module sources such as
# git::https://... or git@...
RUN apk --no-cache add ca-certificates git openssh-client
WORKDIR /app
COPY --from=engines /engines/ /usr/local/bin/
COPY --from=builder /app/towercrane .
# Run as an unprivileged user.
RUN addgroup -S towercrane && adduser -S -G towercrane -h /home/towercrane towercrane \
 && mkdir -p /workspaces && chown towercrane:towercrane /workspaces
USER towercrane

# What this image offers is what it was built with.
ARG ENGINES
ENV TOWERCRANE_ENGINES=${ENGINES}

EXPOSE 8080
CMD ["./towercrane"]
