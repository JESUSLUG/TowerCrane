# TowerCrane
<img width="1024" alt="TowerCrane — GitOps for Infrastructure as Code" src="docs/assets/towercrane-logo.png" />

TowerCrane is an early, open-source and self-hosted project that aims to bring a GitOps workflow to infrastructure as code.

The idea is to keep your OpenTofu or Terragrunt code as it is, and add a few YAML manifests that describe what TowerCrane should manage, where to apply it, in which order and when a person should say "yes". Those manifests can live next to the code (in `.towercrane/`) or in a configuration repository of their own. After a merge on the default branch, TowerCrane tries to plan only what the merge affects, checks the plan against that policy, and then applies it or waits for an approver.

It is a work in progress and still changing often, so expect rough edges.

## How it works

1. **Declare a project** in `project.yaml`: its code repositories and the cloud accounts it uses.
2. **Describe the policy** next to it: Applications (what to apply), Groups (where and in which order) and
   Jobs (what to bring up and tear down on a schedule).
3. **Connect the repositories** through the TowerCrane GitHub App.
4. **Merge.** TowerCrane polls the default branches (every 3 minutes, or on **Refresh**) and starts a
   rollout: plan in dependency order, check the policy, then apply, wait for a "yes" or reject.
   Polling instead of webhooks is deliberate for now: see [Known limitations](#known-limitations).

```yaml
# .towercrane/vpc.yaml
apiVersion: towercrane.io/v1alpha1
kind: Application
metadata:
  name: vpc
spec:
  groups: [sandbox, prod]
  source:
    path: network/vpc            # a root module or a Terragrunt unit
  syncPolicy:
    apply: manual                # changes no rule matches wait for a "yes"
    rules:
      - when: { actions: [create] }
        apply: auto
  editScope:
    rules:
      - files: ["network/vpc/*.tf"]
        blocks: ["*"]
```

**Merging is the approval.** What is merged on the default branch *is* the policy; who may change it is up to
GitHub (branch protection, `CODEOWNERS`). The cloud accounts `project.yaml` declares are usable once merged.
Using any other one is an admin's emergency switch. Full reference: [docs/MANIFESTS.md](./docs/MANIFESTS.md).

### Keep it as simple as you like

**A small team** can allow everything and rely on the pull request's reviewers. This is a whole manifest for a
Lambda:

```yaml
# .towercrane/lambda.yaml
apiVersion: towercrane.io/v1alpha1
kind: Application
metadata:
  name: lambda
spec:
  groups: [prod]
  source:
    path: lambda
  editScope:
    all: true                    # any change to the code is allowed
  syncPolicy:
    apply: auto                  # what is merged is applied, deletes included
```

Only the first apply waits for a "yes".

**Or two teams can share the same Lambda.** Developers change the environment variables and the image. The
infrastructure team changes the memory, and applies it outside TowerCrane. `editScope` says what the code may
change; `syncPolicy` says how each planned change is applied:

```yaml
# .towercrane/lambda.yaml (spec)
source:
  path: lambda
editScope:
  rules:
    - files: ["lambda/*"]
      blocks: ["resource.aws_lambda_function.this"]   # only the function, memory included
syncPolicy:
  apply: manual                                       # anything else waits for a "yes"
  rules:
    - when:
        actions: [update]
        resources: ["aws_lambda_function.this"]
        attributes: ["environment", "image_uri"]
      apply: auto
    - when:
        resources: ["aws_lambda_function.this"]
        attributes: ["memory_size"]
      apply: reject
    - when:
        actions: [delete, replace]
        resources: ["aws_lambda_function.this"]
      apply: reject
```

`reject` looks at the plan: what still differs between the code and the cloud. So when a developer merges a new
variable after the infrastructure team changed the memory:

| The infrastructure team | The plan has | Result |
|---|---|---|
| Applied and merged it | the variable | Applied |
| Merged it, not applied yet | the variable and the memory | Blocked until they apply it and a new plan runs |
| Applied it, not merged yet | the variable and the memory going back | Blocked until they merge it |

TowerCrane doesn't notice changes made outside it: [plan again](./docs/MANIFESTS.md#planning-again) once they are
applied. Both sides must use the same state. Keep the memory allowed in `editScope`: it compares the code with the last
commit TowerCrane applied, so leaving the memory out would block the variable even in the first case.

## Features

- **Policy as code**: `syncPolicy` decides per change, down to single attributes (`auto`, `manual`, `reject`; the strictest wins, the plan is applied whole), and `editScope` limits which files and HCL blocks an Application may change (down to
  one Terragrunt input or one attribute of a resource, checked on the plan's values), checked on the diff and again on the real plan; a blocked
  change says which rule to add. The first apply always waits for a "yes". Code removed from git is
  destroyed as the policy says; a removed manifest only stops managing its Application (its resources stay).
- **Groups and promotion**: one instance per group (`vpc@sandbox`, `vpc@prod`), each with its own cloud
  account, state, history and approvals; `dependsOn` and `after:` set the order.
- **State where you say**: the code declares an empty backend (`backend "s3" {}`) and the Group says
  where each instance's state goes; TowerCrane refuses anything that would make two instances share
  one state.
- **Rollouts**: only what a commit affects is planned; confirming applies exactly the saved plan.
- **Jobs**: ephemeral Applications brought up and destroyed on a schedule.
- **Isolated runs**: with `TOWERCRANE_RUNNER=docker`, every plan, apply and destroy runs in its own
  throwaway container (non-root, no capabilities, read-only root, resource limits, own network), removed when
  it ends. See [docs/RUNNER.md](./docs/RUNNER.md).
- **Engines**: whoever installs TowerCrane chooses which engines it offers (`TOWERCRANE_ENGINES`). A project
  sets its engine in `project.yaml` (`spec.engine`), and an Application can set its own (`spec.source.engine`).
  A `terragrunt.hcl` in the path runs it through Terragrunt. See [Engines](#engines).
- **Pull request comments** (optional): a merged pull request says when its plan waits for approval and when it
  finished, with links. See [docs/GITHUB_APP_SETUP.md](./docs/GITHUB_APP_SETUP.md#comments-on-merged-pull-requests).
- **Access**: email/password or GitHub sign-in; roles member, approver and admin; credentials encrypted at
  rest. Admin-only emergency mode is recorded as EMERGENCY.
- **Web UI**: groups, Applications (logs, operations, manifest), a page per operation, team, integrations and a
  project alerts bell. Open pages follow new commits, plans and approvals on their own.

## Engines

TowerCrane is designed to work with different infrastructure as code engines. Today it is continuously tested
with **[OpenTofu](https://opentofu.org)**, against **[Floci](https://floci.io)** (a local AWS emulator), and it is
compatible with other engines. It also supports **[Terragrunt](https://terragrunt.gruntwork.io)**.

Whoever installs TowerCrane chooses what it offers. These come with it:

| Tool | In `TOWERCRANE_ENGINES` | By default | License |
|---|---|---|---|
| OpenTofu | `opentofu` | on | MPL 2.0 (open source) |
| Terragrunt | `terragrunt` | on | MIT (open source) |

```bash
TOWERCRANE_ENGINES=opentofu,terragrunt   # the default
TOWERCRANE_ENGINES=opentofu              # only OpenTofu
```

Details: [docs/RUNNER.md](./docs/RUNNER.md#engines-and-versions).

## Quick start (local)

Requires Go 1.26+, Node.js 20+, Docker, and, for the default `local` runner, the binaries of the engines you
use on the `PATH` (`tofu`, `terragrunt`).

```bash
docker compose up -d postgres floci   # PostgreSQL + Floci (local AWS emulator on :4566)

cd backend && cp .env.example .env    # fill in the variables below
go run ./cmd                          # API on http://localhost:8080

cd frontend && npm install && npm run dev   # UI on http://localhost:5173
```

| Variable | Value |
|---|---|
| `JWT_SECRET` | `openssl rand -base64 48` |
| `TOWERCRANE_ENCRYPTION_KEY` | `openssl rand -base64 32` |
| `TOWERCRANE_ADMINS` | your GitHub login or email |
| `GITHUB_APP_*` | [docs/GITHUB_APP_SETUP.md](./docs/GITHUB_APP_SETUP.md) |
| `GITHUB_CLIENT_*` (optional) | [docs/GITHUB_OAUTH_SETUP.md](./docs/GITHUB_OAUTH_SETUP.md) |

On the first run the backend logs a one-time token to create the first admin at `/setup`. Then:

1. **Integrations → Cloud providers**: add Floci as `floci-dev` (account `000000000000`, keys `test`/`test`,
   region `us-east-1`, endpoint `http://localhost:4566`).
2. Add `project.yaml` (with `cloudAccounts: [floci-dev]`) and the manifests to your repository.
3. **Repositories**: connect it through the GitHub App. The project appears in **Projects**.

Example repositories: [docs/EXAMPLE_REPO_SETUP.md](./docs/EXAMPLE_REPO_SETUP.md).

## Known limitations

- **Docker proxy.** With the docker runner, the backend reaches Docker through a proxy that filters API
  endpoints, not container options. A compromised backend could ask for a privileged container that
  mounts the host. See [docs/RUNNER.md](./docs/RUNNER.md#known-limitations) for the mitigations.
- **Polling, not webhooks.** TowerCrane checks GitHub every 3 minutes (`TOWERCRANE_POLL_INTERVAL`) instead
  of receiving webhooks, so it needs no public URL. The cost is up to one interval of delay after a merge
  (**Refresh** skips it). The webhook endpoint exists but is paused and untested.

## Documentation

- [Manifests reference](./docs/MANIFESTS.md)
- [Runners (docker sandboxes)](./docs/RUNNER.md)
- [Architecture](./docs/ARCHITECTURE.md)
- [Screenshots](./docs/SCREENSHOTS.md)
- [Documentation index](./docs/INDEX.md)

Built with Go, Gin, PostgreSQL, React, TypeScript and Tailwind; developed and tested continuously with
[OpenTofu](https://opentofu.org) and [Floci](https://floci.io).

## License

[MIT](./LICENSE)

TowerCrane is an independent project, not affiliated with or endorsed by the projects it works with.
