# Where plans, applies and destroys run

A plan, apply or destroy runs the repository's code: providers, `external` data sources, `local-exec`,
Terragrunt hooks and `run_cmd`. TowerCrane runs the engines as subprocesses of its server, in the server's
clone of the repository and as the server's OS user. It works the same in both setups:

| Setup | The engines |
|---|---|
| On a machine (`go run ./cmd`) | The ones installed on the server's `PATH` |
| In a container (docker compose) | The ones the backend's image was built with |

The clone keeps `.terraform` between operations, so `init` doesn't download again the providers a directory
already has. Commit `.terraform.lock.hcl` so every run gets exactly the same, checksum-verified providers.

## No isolation

**Only connect repositories whose merges you trust.** TowerCrane limits what the code gets:

- it strips the server's secrets from the engines' environment: only the operation's credentials are passed;
- it marks the server process non-dumpable: its memory and environment can't be read through `/proc`;
- it stops each command after `TOWERCRANE_RUN_TIMEOUT`.

But the code can read and change whatever the server's user can:

- the workspaces of other repositories, their local states and the saved plans;
- a local `backend/.env`, and a key file given in `GITHUB_APP_PRIVATE_KEY_PATH`;
- what the server's network reaches: the database (it needs its password: [change the default one](#database-password)), other
  services and, on a cloud VM, the instance metadata.

In a container it is kept from the rest of the machine, not from TowerCrane. In `docker-compose.yml` the backend
runs as an unprivileged user, without Linux capabilities and without access to Docker. Floci does have access to
Docker, and the backend reaches Floci: that compose file is for development.

Workers that isolate each operation are planned as an option
([#31](https://github.com/JESUSLUG/TowerCrane/issues/31)). Running without them will still be supported.

## Database password

`docker-compose.yml` creates the database with the password `towercrane`, which anyone can guess. Before the first
start, set `DB_PASSWORD` in `backend/.env` to another one (`openssl rand -hex 24`).

Postgres only reads the variable when it creates the database. To change the password of an existing one, set it
in Postgres too, then in `backend/.env`, and start again with `docker compose --env-file backend/.env up -d`:

```bash
docker compose exec postgres psql -U towercrane -c '\password towercrane'
```

## Settings

| Variable | Default | |
|---|---|---|
| `TOWERCRANE_ENGINES` | `opentofu,terragrunt` | Engines this TowerCrane offers: see [below](#engines-and-versions) |
| `TOWERCRANE_RUN_TIMEOUT` | `2h` | How long one command may run |
| `TOWERCRANE_BIND_ADDR` | all interfaces | Where the API listens |
| `TOWERCRANE_TOFU_BIN`, `TOWERCRANE_TERRAGRUNT_BIN` | from the `PATH` | Path of each binary |
| `WORKSPACE_DIR` | a temporary folder | Where repositories are cloned and local states are kept (`/workspaces`, a volume, with compose) |

`TOWERCRANE_RUNNER` isn't needed. With a value other than `local` the server doesn't start.

## Engines and versions

`TOWERCRANE_ENGINES` is a comma-separated list of what this installation offers: `opentofu` and
`terragrunt`. An Application can only use what is in it (see [Engines](./MANIFESTS.md#engines)).

Set it in `backend/.env`:

- **On a machine**, install the binaries too. The versions are the machine's.
- **With docker compose**, rebuild, since the image is built with that list:

```bash
docker compose --env-file backend/.env up -d --build
```

The image's versions are the `TOFU_VERSION` (1.13.9) and `TERRAGRUNT_VERSION` (v1.2.1) build arguments of
`backend/Dockerfile`. Keep them at least as new as your code needs: with an older OpenTofu, `init` fails on newer
arguments (S3 `use_lockfile`, for example, needs 1.10). Declaring `required_version` in your code turns a mismatch
into a clear message.

- An unknown name, or `terragrunt` alone (it runs on top of OpenTofu), stops the server at startup, and fails the
  build of the image.
- An Application that needs an engine that isn't enabled fails before running anything, even if the binary is
  installed. If it is enabled but not installed, the server also warns at startup.
- Before removing an engine, make sure no Application still uses it: it couldn't be planned or destroyed.

## The engine's own variables

This section collects variables that don't belong to TowerCrane: they are from the engines TowerCrane is tested with.
The ones set for the server reach the engine, except credentials and `TF_VAR_*`.

If `init` fails with `could not query provider registry` on a slow network, these
[OpenTofu variables](https://opentofu.org/docs/cli/config/environment-variables/) help:

| OpenTofu variable | OpenTofu's default | |
|---|---|---|
| `TF_REGISTRY_CLIENT_TIMEOUT` | `10` | Seconds it waits for each request to the registry |
| `TF_REGISTRY_DISCOVERY_RETRY` | `1` | Times it tries again when such a request fails |

- **On a machine**, set them in `backend/.env`.
- **With docker compose**, set them in a `docker-compose.override.yml` next to `docker-compose.yml`, which compose
  reads on its own:

```yaml
services:
  backend:
    environment:
      TF_REGISTRY_CLIENT_TIMEOUT: 60
      TF_REGISTRY_DISCOVERY_RETRY: 3
```

## Cloud endpoints

A cloud account with an endpoint (Floci) must use an address the server reaches: `http://localhost:4566` on a
machine, `http://floci:4566` with docker compose. With Terragrunt creating the state bucket in S3, use the
container's IP with compose instead (`http://172.18.0.x:4566`): S3 clients put the bucket in the host name, and
`<bucket>.floci` doesn't resolve.
