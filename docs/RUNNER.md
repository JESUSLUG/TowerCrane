# Runners: where plans, applies and destroys run

A plan, apply or destroy runs the repository's code: providers, `external` data sources, `local-exec`,
Terragrunt hooks and `run_cmd`. TowerCrane runs that code in a **runner**, chosen with `TOWERCRANE_RUNNER`.

| Runner | What it is | Use it for |
|---|---|---|
| `docker` | A throwaway, locked-down container per operation | Production, and any setup with repositories you don't fully trust |
| `local` (default) | A subprocess of the TowerCrane server | Development without Docker |

`docker-compose.yml` uses `docker`.

## The docker runner

Each operation (a plan, an apply, a destroy, a confirmed apply) gets its own container from the
**runner image** (`backend/runner.Dockerfile`: OpenTofu, Terragrunt, git and CA certificates, nothing
else). Its commands (`init`, `plan`, `show`, `apply`...) run in it one after the other, and the container
is removed, with everything in it, when the operation ends.

What the container gets:

- **A copy of the repository**, never the server's clone: no `.git` (no credentials in remotes, no other
  branches), no `.terraform` or `.terragrunt-cache` left by other runs. It lives in an anonymous volume
  removed with the container.
- **Only the operation's environment**: the cloud account's credentials, `TF_VAR_*` from
  `spec.variables` and `TOWERCRANE_*` facts. Nothing of the server's environment.
- **A saved plan, when it needs one** (to review or apply it), copied in. A plan it makes is copied out to
  the server (readable only by TowerCrane) and checked against its hash before it is applied, as before.

What it is denied:

- **Root**: it runs as uid 10001, with **no Linux capabilities** and `no-new-privileges`.
- **Writing outside its work**: the root filesystem is read-only; only `/work` (the repository copy) and
  a small `/tmp` are writable.
- **The server**: it is on its own network (`towercrane-runner`), apart from the database, the backend
  and the Docker proxy. It can reach the internet (cloud APIs, provider registries, the state backend)
  and, in the compose setup, Floci.
- **Exhausting the machine**: memory, CPU and process limits, and `TOWERCRANE_RUN_TIMEOUT` per command
  (2h by default). A command that times out ends the whole sandbox.

Containers carry the label `towercrane.runner=1`. If TowerCrane stops mid-operation, the next start
removes the ones left behind.

The live log of an operation starts with `Running in an isolated docker sandbox`.

### How TowerCrane talks to Docker

The backend never gets the Docker socket. In `docker-compose.yml` it talks to
[docker-socket-proxy](https://github.com/Tecnativa/docker-socket-proxy) (`DOCKER_HOST=tcp://docker-proxy:2375`),
on an internal network only the backend joins. The proxy allows the container, exec, image and network
calls the runner makes, and refuses the rest of the Docker API: builds, swarm, secrets, volumes, system.

**Know the limit.** The proxy filters API paths, not request bodies: someone who took over the backend
could still ask Docker for a privileged container. For a host where that matters, run Docker in
[rootless mode](https://docs.docker.com/engine/security/rootless/), or give the runner its own host.

### Settings

| Variable | Default | |
|---|---|---|
| `TOWERCRANE_RUNNER` | `local` | `docker` or `local` |
| `DOCKER_HOST` | Docker's default socket | e.g. `tcp://docker-proxy:2375` |
| `TOWERCRANE_RUNNER_IMAGE` | `towercrane-runner:latest` | Must exist on the Docker host (TowerCrane never pulls it) |
| `TOWERCRANE_RUNNER_NETWORK` | `towercrane-runner` | Must exist; keep it apart from TowerCrane's own network |
| `TOWERCRANE_RUNNER_USER` | `10001:10001` | Non-root uid:gid; must own `/work` in the image |
| `TOWERCRANE_RUNNER_MEMORY` | `2g` | Per operation, swap included |
| `TOWERCRANE_RUNNER_CPUS` | `2` | Per operation |
| `TOWERCRANE_RUNNER_PIDS` | `1024` | Processes and threads per operation |
| `TOWERCRANE_RUNNER_TMP_SIZE` | `512m` | Size of `/tmp` |
| `TOWERCRANE_RUN_TIMEOUT` | `2h` | Per command, both runners |

When the runner is misconfigured (Docker unreachable, image or network missing), the server logs a
warning at startup and every operation fails with the same clear message until it is fixed. An unknown
`TOWERCRANE_RUNNER` stops the server.

### Engines and versions

The engine versions are the runner image's: `TOFU_VERSION` and `TERRAGRUNT_VERSION` build arguments of
`backend/runner.Dockerfile`. Terraform (BUSL) isn't included; add its binary to the image to use
`spec.source.engine: terraform`.

Every sandbox starts empty, so `init` downloads the providers on every operation (a few seconds each,
more for large providers such as `aws`). That is deliberate: a provider cache shared between projects is
a way for one project's code to tamper with another's providers. Commit `.terraform.lock.hcl` so every
run gets exactly the same, checksum-verified providers.

### Cloud endpoints

A sandbox can't reach the server's `localhost`. A cloud account with an endpoint (Floci) must use an
address the sandbox resolves: `http://floci:4566` in the compose setup (Floci joins the runner network).

### Running it

```bash
docker compose build runner          # the runner image
docker compose up -d                 # creates the towercrane-runner network and the proxy
```

Integration tests of the runner, against a real Docker:

```bash
cd backend
TOWERCRANE_DOCKER_TESTS=1 go test ./internal/iac -run Docker -v
```

## The local runner

The engines run as subprocesses of the server, in its clone of the repository, as the server's OS user.
TowerCrane strips the server's secrets from their environment (only the operation's credentials are
passed), marks the server process non-dumpable (its memory and environment can't be read through
`/proc`) and stops each command after `TOWERCRANE_RUN_TIMEOUT`. But the code can read whatever that user
can: other repositories' workspaces, a local `backend/.env`, a key file given in
`GITHUB_APP_PRIVATE_KEY_PATH` and, on a cloud VM, the instance metadata. Use it for development, or only
with repositories whose merges you trust.

The binaries must be on the server's `PATH`; `TOWERCRANE_TOFU_BIN`, `TOWERCRANE_TERRAFORM_BIN` and
`TOWERCRANE_TERRAGRUNT_BIN` override their paths.
