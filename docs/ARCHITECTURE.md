# Architecture

TowerCrane is one Go server (API, poller, rollout engine and Job scheduler), a PostgreSQL database and a
React single-page app. Plans and applies run either as child processes of the server or, with
`TOWERCRANE_RUNNER=docker`, in a throwaway container per operation ([RUNNER.md](./RUNNER.md)).

```
            browser (React + TypeScript + Tailwind)
                          │  REST /api/v1, JWT
                          ▼
  ┌──────────────────── Go server (Gin) ─────────────────────┐
  │  poller ──► snapshots ──► project sync                   │
  │               │                                          │
  │               ▼                                          │       GitHub
  │  affected apps ──► rollout engine ──► operations ────────┼──►  (App API, git clone)
  │                          ▲               │               │
  │  Job scheduler ──────────┘               ▼               │
  │                               policy checks + runner ────┼──►  tofu / terragrunt
  │                                                          │
  └───────────────────────────┬──────────────────────────────┘
                              ▼
                          PostgreSQL
```

## From a merge to an apply

1. **Poll.** The poller asks GitHub for new default-branch commits every `TOWERCRANE_POLL_INTERVAL`
   (3 minutes by default; **Refresh** does it on demand). Webhooks are paused on purpose (see
   [Design decisions](#design-decisions)); both paths deduplicate. (`internal/api/poller.go`)
2. **Snapshot.** The files of the commit read (`.tf`, `.hcl` and `.towercrane/` YAML) are stored and every
   page is built from that snapshot, so code and manifests always follow the same commit.
   (`snapshots.go`)
3. **Project sync.** A repository with a `project.yaml` (kind: Project) creates or updates its project:
   name, manifests folder, code repositories and the cloud accounts it requests. (`projectsync.go`)
4. **Affected Applications.** Each Application is compared with the commit where it last ended well. It is
   planned when its code (directories, modules, Terragrunt includes) or what its manifests say about the plan
   changed, when it never ended well, or when something it depends on is planned. The rest is "unchanged". A
   merge with nothing to deploy (`access`, `syncPolicy`, descriptions) starts no rollout. (`affected.go`)
5. **Rollout.** The rollout engine starts Applications in dependency order (`dependsOn`, then the rollout
   order); if a dependency fails or is rejected, its dependents are skipped. If an Application that waits for a
   "yes" is planned again by hand, the rollout follows the new plan. An applied Application whose
   code is gone (nothing left in `source.path`) gets a destroy plan with the code of its last apply; one
   whose manifest was removed is only orphaned (listed in the alerts). (`rollout.go`, `prune.go`)
6. **Policy.** Before planning, the diff is checked against the Application's `editScope` (files and HCL
   blocks, `internal/tfmap`). After planning, the real plan is checked again and `syncPolicy` decides per
   change: apply, wait for a "yes", or reject. (`policy.go`)
7. **Apply.** Confirming applies exactly the saved plan. Output is streamed into the operation log while it
   runs. (`operations.go`, `livelog.go`)
8. **Comment** (optional). The pull request of the merge is told when a plan waits for a "yes" and when the
   rollout ends. (`prcomment.go`)

Open pages ask for the project's rollouts every few seconds and reload what they show when one changes
(`frontend/src/hooks/useRollouts.ts`).

Jobs (`jobs.go`, `internal/schedule`) bring ephemeral Applications up and down on a cron schedule through the
same operations; the merged Job is the authorization, so its runs need no "yes".

## Backend packages (`backend/internal`)

| Package | Responsibility |
|---|---|
| `api` | HTTP handlers, poller, rollout engine, policy, Jobs, PR checks and comments |
| `manifest` | Parsing and validating Project, Application, Group and Job manifests |
| `tfmap` | HCL parsing: resource map, edit scope and plan address matching |
| `iac` | Runs `tofu` / `terragrunt`; `local` and `docker` runners |
| `git` | Clones and updates workspaces, diffs between commits |
| `githubapp` | GitHub App authentication and installation tokens |
| `auth` | Email/password and GitHub sign-in, JWT sessions, permissions (role + where) |
| `cloud` | Turns stored cloud accounts into the credentials a run receives |
| `secrets` | AES-256-GCM encryption of stored credentials (`TOWERCRANE_ENCRYPTION_KEY`) |
| `schedule` | Cron expressions for Jobs |
| `harden` | Makes the server process non-dumpable so code run by plans can't read its memory |
| `db` | PostgreSQL stores; tables are created on startup |

## Security model

- **Merging is the approval.** The policy is what is on the default branch; who may change it is decided in
  GitHub (branch protection, `CODEOWNERS`). TowerCrane reports how well each repository is protected.
- **Credentials.** Cloud keys and GitHub tokens are encrypted at rest. Every run starts from an environment
  with all cloud credential variables removed and receives only the account its Group is allowed to use.
- **Untrusted code.** Plans execute repository code (providers, external data sources, `local-exec`). The
  `docker` runner isolates each run in its own container; with the `local` runner the server process is at
  least made non-dumpable.
- **Known limit: the Docker proxy.** It filters Docker API endpoints, not container options, so a
  compromised backend could create a privileged container that mounts the host. Details and mitigations
  in [RUNNER.md](./RUNNER.md#known-limitations).
- **Sessions.** JWTs signed with `JWT_SECRET` (random, 32+ characters, required), valid for 24 hours. The
  API only accepts browser requests from `FRONTEND_URL` and `TOWERCRANE_CORS_ORIGINS`.

## Design decisions

### Polling GitHub instead of webhooks

For the MVP, TowerCrane polls GitHub for new default-branch commits every `TOWERCRANE_POLL_INTERVAL`
(3 minutes by default, 30 seconds at least) instead of receiving webhooks. This is a deliberate choice:

- **Why.** A self-hosted TowerCrane often runs where GitHub can't reach it (a laptop, a private network).
  Polling needs no public URL, no relay and no webhook secret, and a missed delivery can't leave a merge
  unnoticed.
- **The cost.** A merge can wait up to one interval before its rollout starts (**Refresh** checks right
  away), and every interval makes GitHub API calls for each connected repository, counted against the
  GitHub App's rate limit. Fine for a handful of repositories; it won't scale to hundreds.
- **Later.** The webhook endpoint (`/api/v1/webhooks/github`) is still in the code, paused and untested.
  Turning it back on would make rollouts start immediately, with polling kept as the safety net (both
  paths already deduplicate by commit).

## Stack

Go 1.26, Gin, PostgreSQL 16, go-github, HCL; React 18, TypeScript, Vite, Tailwind CSS, Zustand,
React Router. End-to-end tests use Playwright (`frontend/e2e`).
