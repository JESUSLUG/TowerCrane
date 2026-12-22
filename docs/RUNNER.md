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
**runner image** (`backend/runner.Dockerfile`: the engines you chose, git and CA certificates, nothing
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

Containers carry the labels `towercrane.runner=1` and `towercrane.instance=<id>`, a random ID each
TowerCrane keeps in its database. If TowerCrane stops mid-operation, the next start removes the
sandboxes *its own instance* left behind; another TowerCrane on the same Docker host (staging next to
production) is never touched.

**Local state.** A project on local state (`backend "local"`, as in the example repository) keeps
`terraform.tfstate` in its working directory. After every apply or destroy, even a failed one, the
sandbox sends back `terraform.tfstate`, its backup, `terraform.tfstate.d/` and `.terraform.lock.hcl` to
the server's clone, which keeps them between operations. A `path` set in the backend
works too, if it is inside the repository. Only regular files are accepted. A remote backend (S3...) needs none of this and is the recommended setup.

**When a command is killed**, the error says why: `out of memory: the sandbox is limited to 2GiB
(TOWERCRANE_RUNNER_MEMORY)` or `the sandbox container was removed while the command ran`.

The live log of an operation starts with `Running in an isolated docker sandbox`.

### How TowerCrane talks to Docker

The backend never gets the Docker socket. In `docker-compose.yml` it talks to
[docker-socket-proxy](https://github.com/Tecnativa/docker-socket-proxy) (`DOCKER_HOST=tcp://docker-proxy:2375`),
on an internal network only the backend joins. The proxy allows the container, exec, image and network
calls the runner makes, and refuses the rest of the Docker API: builds, swarm, secrets, volumes, system.

The proxy narrows what the backend can call, but it doesn't make container creation safe: see
[Known limitations](#known-limitations).

### Settings

| Variable | Default | |
|---|---|---|
| `TOWERCRANE_RUNNER` | `local` | `docker` or `local` |
| `TOWERCRANE_ENGINES` | `opentofu,terragrunt` | Engines this TowerCrane offers, both runners: see [below](#engines-and-versions) |
| `DOCKER_HOST` | Docker's default socket | e.g. `tcp://docker-proxy:2375` |
| `TOWERCRANE_RUNNER_IMAGE` | `towercrane-runner:latest` | Must exist on the Docker host (TowerCrane never pulls it) |
| `TOWERCRANE_RUNNER_NETWORK` | `towercrane-runner` | Must exist; keep it apart from TowerCrane's own network |
| `TOWERCRANE_RUNNER_USER` | `10001:10001` | Non-root uid:gid; must own `/work` in the image |
| `TOWERCRANE_RUNNER_MEMORY` | `2g` | Per operation, swap included |
| `TOWERCRANE_RUNNER_CPUS` | `2` | Per operation |
| `TOWERCRANE_RUNNER_PIDS` | `1024` | Processes and threads per operation |
| `TOWERCRANE_RUNNER_TMP_SIZE` | `512m` | Size of `/tmp` |
| `TOWERCRANE_RUN_TIMEOUT` | `2h` | Per command, both runners |
| `TOWERCRANE_BIND_ADDR` | all interfaces | Where the API listens. Outside a container with the docker runner, set `127.0.0.1`: sandboxes can reach the host's interfaces (the server warns at startup) |

When the runner is misconfigured (Docker unreachable, image or network missing), the server logs a
warning at startup and every operation fails with the same clear message until it is fixed. An unknown
`TOWERCRANE_RUNNER` stops the server.

### Engines and versions

`TOWERCRANE_ENGINES` is a comma-separated list of what this installation offers: `opentofu` and
`terragrunt`. It defaults to `opentofu,terragrunt`. The runner image is built with that list,
and an Application can only use what is in it (see [Engines](./MANIFESTS.md#engines)).

To change it with docker compose, set it in a `.env` file next to `docker-compose.yml` and rebuild:

```bash
echo 'TOWERCRANE_ENGINES=opentofu' >> .env
docker compose up -d --build
```

If the backend runs outside compose (`go run ./cmd`), it reads `backend/.env`. Build the image from the same
file: `docker compose --env-file backend/.env build runner`.

- An unknown name, or `terragrunt` alone (it runs on top of OpenTofu), stops the server at startup.
- An Application that needs an engine that isn't enabled fails before running anything, even if the binary is
  installed. So does one whose engine is enabled but missing from the image: rebuild it.
- Before removing an engine, make sure no Application still uses it: it couldn't be planned or destroyed.

The engine versions are the runner image's: `TOFU_VERSION` (1.13.9) and `TERRAGRUNT_VERSION` (v1.2.1)
build arguments of `backend/runner.Dockerfile`. Keep them at least as new as your code needs: with an
older OpenTofu, `init` fails on newer arguments (S3 `use_lockfile`, for example, needs 1.10). Declaring
`required_version` in your code turns a mismatch into a clear message. The local runner uses whatever
the machine has installed, so moving from `local` to `docker` can change the version your code runs
with: compare `tofu version` on both.

Every sandbox starts empty, so `init` downloads the providers on every operation (a few seconds each,
more for large providers such as `aws`). That is deliberate: a provider cache shared between projects is
a way for one project's code to tamper with another's providers. Commit `.terraform.lock.hcl` so every
run gets exactly the same, checksum-verified providers.

### Cloud endpoints

A sandbox can't reach the server's `localhost`. A cloud account with an endpoint (Floci) must use an
address the sandbox resolves: `http://floci:4566` in the compose setup (Floci joins the runner network).
With Terragrunt creating the state bucket in S3, use the container's IP on that network instead
(`http://172.18.0.x:4566`): S3 clients put the bucket in the host name, and `<bucket>.floci` doesn't resolve.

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

The binaries must be on the server's `PATH`; `TOWERCRANE_TOFU_BIN` and `TOWERCRANE_TERRAGRUNT_BIN` override
their paths.

## Known limitations

### The Docker proxy allows any container the backend asks for

The runner needs to create containers, so the proxy allows `POST` on the container endpoints
(`POST: 1`, `CONTAINERS: 1` in `docker-compose.yml`). docker-socket-proxy filters **API endpoints, not
request bodies**: it can't tell the locked-down sandbox TowerCrane asks for from any other container.

So if someone takes over the backend process (a bug in TowerCrane or one of its dependencies), they can
ask Docker, through the proxy, for a container with `Privileged: true`, the host's `/` mounted
(`Binds: ["/:/host"]`), or the host's PID and network namespaces. That is root on the Docker host.
The sandbox restrictions described above apply to the containers TowerCrane *chooses* to create; they
don't hold against a backend that is no longer TowerCrane's.

This does **not** come from the code a plan runs: sandboxes are not on the proxy's network and never see
the Docker API. It needs the backend itself to be compromised first.

Status: known, not fixed. Until it is, for a host where it matters:

- Run Docker in [rootless mode](https://docs.docker.com/engine/security/rootless/): a privileged
  container then gets the rootless user's privileges, not the host's root.
- Or give the runner its own host or VM, with nothing else on it worth taking.
- Or put a Docker [authorization plugin](https://docs.docker.com/engine/extend/plugins_authorization/)
  in front of the daemon that rejects privileged containers, host mounts and host namespaces.

The intended fix is a proxy that understands container creation: it would accept only the runner
image, the `towercrane.*` labels and the sandbox's own `HostConfig`, and reject everything else.
