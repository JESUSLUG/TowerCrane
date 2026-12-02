FROM golang:1.26-alpine AS builder

WORKDIR /app
COPY go.mod go.sum ./
RUN go mod download

COPY . .
RUN CGO_ENABLED=0 GOOS=linux go build -o towercrane ./cmd

# The server doesn't run tofu/terragrunt itself: every operation runs in a
# throwaway container from the runner image (runner.Dockerfile,
# TOWERCRANE_RUNNER=docker). For TOWERCRANE_RUNNER=local, run the server
# outside Docker with the engines installed.
FROM alpine:3.20
# git: clones repositories.
RUN apk --no-cache add ca-certificates git
WORKDIR /app
COPY --from=builder /app/towercrane .
# Run as an unprivileged user.
RUN addgroup -S towercrane && adduser -S -G towercrane -h /home/towercrane towercrane \
 && mkdir -p /workspaces && chown towercrane:towercrane /workspaces
USER towercrane

EXPOSE 8080
CMD ["./towercrane"]
