# TowerCrane
<img width="1024" alt="TowerCrane — GitOps for Infrastructure as Code" src="docs/assets/towercrane-logo.png" />

TowerCrane is an early, open-source and self-hosted project that aims to bring a GitOps workflow to infrastructure as code.

This project is a labor of love, made with passion and because I enjoy this kind of thing. I work on it in the little free
time I have. I know there are similar tools, and I probably didn't search well enough to find one that worked the way I
wanted. So I decided to build it, with a lot of AI, a bit of my own handiwork and a lot of testing, around the needs I
keep running into while using it for my own projects.

> **Before you start reading, read this:** [About this project and how I used AI](#about-this-project-and-how-i-used-ai)

The idea is to keep your OpenTofu or Terragrunt code as it is, and add a few YAML manifests that describe what TowerCrane should manage, where to apply it, in which order and when a person should say "yes". Those manifests can live next to the code (in `.towercrane/`) or in a configuration repository of their own. After a merge on the default branch, TowerCrane tries to plan only what the merge affects, checks the plan against that policy, and then applies it or waits for an approver.

Many tools plan and apply from the pull request. TowerCrane explores a different path: the merge is what starts the work, and the policy lives in git as YAML instead of being spread across pipelines. It doesn't replace your CI.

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

**Small teams**: allow everything, and let pull requests and their reviewers be the control:

```yaml
editScope:
  all: true                    # any change to the code is allowed
syncPolicy:
  apply: auto                  # what is merged is applied, deletes included
```

**Large teams**: two teams can share the same Lambda. Developers change the environment variables and the image.
The infrastructure team changes the memory, and applies it outside TowerCrane. `editScope` says what the code may
change; `syncPolicy` says how each planned change is applied:

```yaml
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
```

To block the memory instead of asking, see [the full example](./docs/MANIFESTS.md#example-one-lambda-two-teams).

## Features

- **Policy as code**: `syncPolicy` decides per change, down to single attributes (`auto`, `manual`, `reject`; the strictest wins, the plan is applied whole), and `editScope` limits which files and HCL blocks an Application may change (down to
  one Terragrunt input or one attribute of a resource, checked on the plan's values), checked on the diff and again on the real plan; a blocked
  change says which rule to add. The first apply always waits for a "yes". Code removed from git is
  destroyed as the policy says; a removed manifest only stops managing its Application (its resources stay).
- **Groups and promotion**: one instance per group (`vpc@sandbox`, `vpc@prod`), each with its own cloud
  account, state, history and approvals; `dependsOn` and `after:` set the order.
- **Your state, your code**: the code says where the state goes, as usual (`backend`, or Terragrunt's `remote_state`).
  TowerCrane refuses to run when two Applications use the same state or when it moved. Local states can be committed
  to git for you (off by default). **Careful**: a state can hold passwords, keys and other sensitive data in plain text,
  a common risk of local states. Once in git, anyone who can read the repository can read them, and they stay in its
  history. If you're not sure what yours holds, use a remote state. See [Local state in git](./docs/MANIFESTS.md#local-state-in-git).
- **Rollouts**: only what a commit affects is planned; confirming applies exactly the saved plan.
- **Jobs**: ephemeral Applications brought up and destroyed on a schedule.
- **Engines**: whoever installs TowerCrane chooses which engines it offers (`TOWERCRANE_ENGINES`). A project
  sets its engine in `project.yaml` (`spec.engine`), and an Application can set its own (`spec.source.engine`).
  A `terragrunt.hcl` in the path runs it through Terragrunt. See [Engines](#engines).
- **Pull request comments** (optional): a merged pull request says when something it changed waits for approval,
  fails or is blocked, and when it finished, with links. See [docs/GITHUB_APP_SETUP.md](./docs/GITHUB_APP_SETUP.md#comments-on-merged-pull-requests).
- **Access**: email/password or GitHub sign-in; roles (read-only, member, approver, admin) on projects, groups or
  Applications: GitHub teams get them in `project.yaml`, invited people on the Team page ([Roles](./docs/MANIFESTS.md#roles)); credentials encrypted
  at rest. Admin-only emergency mode is recorded as EMERGENCY, and admins can lock an Application or a group.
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

Create the configuration and fill in the variables below:

```bash
cp backend/.env.example backend/.env
```

**With Docker Compose** (nothing else to install):

```bash
docker compose --env-file backend/.env up -d --build
```

**Or with Go and npm** (Go 1.26+, Node.js 20+, and the engines you use, `tofu` and `terragrunt`, on the `PATH`):

```bash
docker compose --env-file backend/.env up -d postgres floci   # PostgreSQL + Floci (local AWS emulator)
(cd backend && go run ./cmd)                                  # API on http://localhost:8080
(cd frontend && npm install && npm run dev)                   # UI, in another terminal
```

Either way, open http://localhost:5173. Both use the same ports: stop one before starting the other.

| Variable | Value |
|---|---|
| `JWT_SECRET` | `openssl rand -base64 48` |
| `DB_PASSWORD` | `towercrane` by default: [change it](./docs/RUNNER.md#database-password) for anything but trying it out |
| `TOWERCRANE_ENCRYPTION_KEY` | `openssl rand -base64 32` |
| `TOWERCRANE_ADMINS` | your GitHub login or email, or a team (`@org/team-slug`) |
| `GITHUB_APP_*` | [docs/GITHUB_APP_SETUP.md](./docs/GITHUB_APP_SETUP.md) |
| `GITHUB_CLIENT_*` (optional) | [docs/GITHUB_OAUTH_SETUP.md](./docs/GITHUB_OAUTH_SETUP.md) |

On the first run the backend logs a one-time token to create the first admin at `/setup` (with Docker Compose,
`docker compose logs backend`). Then:

1. **Integrations → Cloud providers**: add Floci as `floci-dev` (account `000000000000`, keys `test`/`test`,
   region `us-east-1`, endpoint `http://floci:4566` with Docker Compose, `http://localhost:4566` with Go).
2. Add `project.yaml` (with `cloudAccounts: [floci-dev]`) and the manifests to your repository.
3. **Repositories**: connect it through the GitHub App. The project appears in **Projects**.

Example repositories: [docs/EXAMPLE_REPO_SETUP.md](./docs/EXAMPLE_REPO_SETUP.md).

## Known limitations

- **Plans and applies aren't isolated.** They run as the server's user, on a machine or in the backend's
  container, so the code can read other workspaces. Only connect repositories whose merges you trust. Workers
  that isolate them are planned as an option ([#31](https://github.com/JESUSLUG/TowerCrane/issues/31)); running
  without them will still be supported. See [docs/RUNNER.md](./docs/RUNNER.md#no-isolation).
- **Only AWS for now.** AWS is the only cloud provider you can connect in **Integrations → Cloud providers**.
  Support for others is planned.
- **AWS accounts connect only with static keys.** You give TowerCrane an access key and its secret (stored encrypted),
  not an IAM role. These keys don't expire on their own: use a user that is only for TowerCrane, with just the
  permissions it needs, and rotate them.
- **Polling, not webhooks.** TowerCrane checks GitHub every 3 minutes (`TOWERCRANE_POLL_INTERVAL`) instead
  of receiving webhooks, so it needs no public URL. The cost is up to one interval of delay after a merge
  (**Refresh** skips it). The webhook endpoint exists but is paused and untested.

## Documentation

- [Manifests reference](./docs/MANIFESTS.md)
- [Where plans and applies run](./docs/RUNNER.md)
- [Architecture](./docs/ARCHITECTURE.md)
- [Screenshots](./docs/SCREENSHOTS.md)
- [Documentation index](./docs/INDEX.md)

Built with Go, Gin, PostgreSQL, React, TypeScript and Tailwind; developed and tested continuously with
[OpenTofu](https://opentofu.org) and [Floci](https://floci.io).

## License

[MIT](./LICENSE)

TowerCrane is an independent project, not affiliated with or endorsed by the projects it works with.

## About this project and how I used AI

It's obvious when you see thousands of lines in a few days: **almost all of TowerCrane is written by AI**, although I
tend to step in myself.

- **What I do.** I decide what gets built and how it should behave, and I test it hard myself. Then the AI does another
  round of QA, in the hope that it sees something I didn't. I ask for changes when something isn't right, and I merge every
  change. I try to read the code it generates and change what doesn't convince me, but there is a lot of it and I don't
  get to every line. The mistakes that get through are my responsibility, not the AI's.
- **What that means for you.** There may be bugs that neither the AI, the tests nor I have seen. I do part of the QA
  myself, by using TowerCrane and with an AWS account that is only for testing this project. The AI does another round,
  when I ask for it, against an AWS emulator.
- **What AI doesn't do.** TowerCrane has no AI in it when it runs: it doesn't read your code or your plans, and it doesn't
  decide what is applied. Your manifests, your policy and your people do.

If you find something wrong, or something that needs a human review, please
[open an issue](https://github.com/JESUSLUG/TowerCrane/issues).
