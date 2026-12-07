# Screenshots

Screenshots of the TowerCrane web interface. The interface keeps changing, so every set lives in a
folder named after the day it was taken (`YYYY-MM-DD/`); older sets stay as a history of how it looked.

## Latest set

[`2026-12-02/`](./2026-12-02/)

| | |
|---|---|
| `01-login` | Sign-in |
| `02-dashboard` | Dashboard |

## Sensitive data

Sensitive data is covered with `█` blocks before each screenshot is taken: emails, user IDs (UUIDs),
12-digit AWS account IDs, access keys, the signed-in user's name, GitHub avatars, and any words given in
`SCREENSHOTS_REDACT` (organization, account or people names). Check a new set before committing it.

## Taking a new set

With the backend and the frontend running (see the main README), from `frontend/`:

```bash
E2E_EMAIL=admin@example.com E2E_PASSWORD='...' SCREENSHOTS_REDACT='my-org,my-account' npm run screenshots
```

It signs in as that admin (email and password; see `frontend/e2e/README.md`), takes the login and the
dashboard without saving anything, and writes today's folder (`SCREENSHOTS_DATE=YYYY-MM-DD` to
choose another). Running it twice on the same day replaces that day's set. The script is
`frontend/e2e/screenshots.spec.ts`: add a page there if you need more.
