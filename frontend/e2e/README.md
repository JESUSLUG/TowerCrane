# End-to-end QA (Playwright)

Browser tests that drive a running TowerCrane like a person would: sign in, open the alerts bell,
Settings, the emergency cloud account switch, an operation's page, tabs, confirmations and toasts.

## Once per machine

```bash
cd frontend
npm install
npx playwright install chromium
sudo env "PATH=$PATH" npx playwright install-deps chromium   # system libraries (Linux / WSL)
```

## Run

Start Postgres, the backend and the frontend (see the main README), then:

```bash
cd frontend
E2E_EMAIL=admin@example.com E2E_PASSWORD='...' npm run e2e
```

- The user must be an **admin that signs in with email and password**: GitHub OAuth can't be
  automated. Create one with an invitation (Team → Invitations).
- `E2E_BASE_URL` changes the target (default `http://localhost:5173`).
- `npm run e2e:report` opens the HTML report; failures keep a screenshot and a trace.

## Without starting anything

```bash
backend/e2e/run.sh web                    # all of them; needs docker, go and tofu
backend/e2e/run.sh web -g "alerts bell"   # any flag of "playwright test"
```

It starts a TowerCrane of its own, with example projects, and removes it at the end. This is what CI runs, and the
only way to run `floci.spec.ts`, which creates and destroys real Lambdas in Floci. See
[backend/e2e](../../backend/e2e/README.md).

## Screenshots

`npm run screenshots` takes a dated set of screenshots of the interface for
[docs/screenshots](../../docs/screenshots/README.md), with sensitive data covered. It only reads.

## What it changes

The tests read everything, except `override.spec.ts`: it switches one group of the first project
to another cloud account for a few seconds and always switches it back (no plan or apply is
started). It is skipped when there is only one cloud account. The delete-account and
edit-account tests, and the one that invites someone, only open their dialog and cancel.

The saved session (`e2e/.auth/`), reports and traces are git-ignored.
