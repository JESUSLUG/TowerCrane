# Contributing to TowerCrane

The conventions every change follows: branch names, commits, pull requests and code format.
Code, comments, docs, commits and pull requests are written in English.

## Branches

```
<initials>/<topic>
```

- `<initials>`: the author's initials, lowercase (`js`).
- `<topic>`: what the branch does, in lowercase words joined by hyphens, short (2 to 4 words).
- Start from the latest `main`; one topic per branch. A new topic gets a new branch, even if the last one
  was just merged.

| ✅ | ❌ |
|---|---|
| `js/docker-runner` | `js/Docker_Runner` |
| `js/docs-screenshots` | `js/changes` |
| `js/fix-plan-hash` | `fix-plan-hash` (no initials) |

## Commits

[Conventional Commits](https://www.conventionalcommits.org):

```
<type>: <summary>

<optional body: why, not what>
```

| Type | For |
|---|---|
| `feat` | A new capability |
| `fix` | A bug fix |
| `security` | A security fix or hardening |
| `docs` | Documentation only |
| `refactor` | Code changes that don't change behavior |
| `test` | Tests only |
| `chore` | Build, dependencies, tooling |
| `ci` | Pipelines |

- The summary is in the imperative, lowercase, with no final period, and 72 characters at most:
  `feat: run each operation in an isolated docker sandbox`.
- An optional scope names the area: `fix(runner): keep local state after a failed apply`.
- A breaking change (a manifest field, an API or an environment variable) adds `!` and says so in the
  body: `feat(manifest)!: rename syncPolicy.mode to apply`.

## Pull requests

- Pull requests are **squash merged**: the PR title becomes the commit on `main`, so it follows the
  commit format above. Not `Js/e2e playwright`, but `test: add playwright e2e suite`.
- The description says what changes and why, and how it was tested.
- A change in behavior updates its docs (`README.md`, `docs/`) in the same pull request.
- A visible UI change can add a new dated set of screenshots ([docs/screenshots](./docs/screenshots/README.md)).

## Code format

### Backend (Go)

- Formatted with `gofmt` (tabs, the standard Go style). Run it before every commit.
- `go vet ./...` and `go test ./...` pass.
- Errors are wrapped with context (`fmt.Errorf("clone %s: %w", repo, err)`) and never ignored silently.
- Exported names and non-obvious code have comments that explain why.
- Tests live next to the code (`*_test.go`). Tests that need Docker or a real service are guarded by an
  environment variable (e.g. `TOWERCRANE_DOCKER_TESTS=1`).

### Frontend (React + TypeScript)

- TypeScript in `strict` mode; no `any` unless there is no other way, with a comment saying why.
- Style: 2 spaces, single quotes, **no semicolons**, trailing commas in multi-line lists.
- Function components and hooks; one component per file, named like the file (`ProjectAlerts.tsx`).
- Folders: `pages/` (routes), `components/` (feature components), `components/ui/` (shared primitives),
  `hooks/`, `store/` (zustand), `api/`, `lib/`.
- Use the shared UI pieces instead of new ones: `Button`, `Dialog`, `ConfirmDialog`, `Alert`, `Tabs`,
  toasts (`lib/toast`)... Colors come from the design tokens (Tailwind classes), never hard-coded hex values.
- `npm run type-check` and `npm run lint` pass.

### Before opening a pull request

```bash
cd backend  && gofmt -l . && go vet ./... && go test ./...   # gofmt -l prints nothing
cd frontend && npm run type-check && npm run lint && npm run build
```

UI changes: run the end-to-end suite too (`npm run e2e`, see [frontend/e2e](./frontend/e2e/README.md)).
