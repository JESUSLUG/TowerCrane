# Connecting GitHub and AWS (local testing with Floci)

This guide takes a fresh TowerCrane to the point where it plans and applies the
TowerCrane-Example repository against [Floci](https://floci.io), a local AWS emulator.

## 1. First run: create the admin

1. Start Postgres and the backend (`cd backend && go run ./cmd`).
2. The backend prints a **one-time setup token**:
   ```
    TowerCrane has no accounts yet. Create the first admin at
      http://localhost:5173/setup
    using this one-time setup token:
      s6Smesq56_LrM2NX3rBweucD
   ```
3. Open that URL, paste the token and create the admin account (email + password, at least 12 characters).

From then on, there is no open registration. People join by:
- signing in with GitHub as a member of an organization where the TowerCrane GitHub App is installed (or as
  the owner of a personal account it is installed on), or
- accepting an invitation from **Team → Invitations**, which already says their role and where it applies.

Someone who signs in with GitHub sees nothing until they, or one of their GitHub teams, have a role: see
[Roles](./MANIFESTS.md#roles).

## 2. Webhooks (paused, skip this step)

Webhooks are paused for now: TowerCrane notices new commits by polling GitHub every 3 minutes
(`TOWERCRANE_POLL_INTERVAL`) or when someone presses **Refresh**, so it needs no public URL and no relay.
Leave the GitHub App's webhook inactive and `GITHUB_WEBHOOK_SECRET` empty. The endpoint
(`/api/v1/webhooks/github`) is still in the code but isn't used or tested at the moment.

## 3. Create the GitHub App

GitHub → **Settings → Developer settings → GitHub Apps → New GitHub App**. For an organization, create it under
the organization's own settings instead. To install the same app in more than one account, choose **Any account** in
"Where can this GitHub App be installed?": a private app only installs where it was created
(an existing one: its settings → **Advanced → Make public**). Installations count only when a TowerCrane admin adds them.

| Field | Value |
|---|---|
| Homepage URL | `http://localhost:5173` |
| Setup URL | `http://localhost:5173/integrations/github/callback` (also tick "Redirect on update") |
| Webhook | untick **Active** (webhooks are paused, see step 2) |

**Repository permissions:** Contents: *Read* (*Read and write* only to [commit local states](./MANIFESTS.md#local-state-in-git)); Metadata: *Read*; Commit statuses: *Read and write*; Pull requests: *Read* (*Read and write* for [comments on pull requests](#comments-on-merged-pull-requests) and to commit local states).
Optional: Administration: *Read*, so the repository page can also check classic branch protection (pull requests and Code Owners reviews required). Rulesets are checked without it.
**Organization permissions:** Members: *Read*. TowerCrane uses this to check whether someone signing in belongs to the org.
**Subscribe to events:** Push, Pull request.

After creating it, note the **App ID** and the URL slug (`github.com/apps/<slug>`), then **Generate a private
key**. Put the key in `GITHUB_APP_PRIVATE_KEY` as a single line with `\n` for line breaks, and delete the
downloaded `.pem`:

```bash
awk 'NF {printf "%s\\n", $0}' ~/Downloads/your-app.*.private-key.pem
```

In the cloud, keep it in a secret store (e.g. AWS Secrets Manager) and expose it to TowerCrane as that
environment variable. `GITHUB_APP_PRIVATE_KEY_PATH` also works if the key is mounted as a file, but prefer the variable: plans run repository code as the same user, and that code could read the file (the server's own environment is protected).

`backend/.env`:

```bash
GITHUB_APP_ID=123456
GITHUB_APP_SLUG=towercrane-yourname
GITHUB_APP_PRIVATE_KEY="-----BEGIN RSA PRIVATE KEY-----\nMIIE...\n-----END RSA PRIVATE KEY-----"
TOWERCRANE_ENCRYPTION_KEY=<openssl rand -base64 32>
```

Restart the backend.

> Sign-in with GitHub still uses the OAuth app (`GITHUB_CLIENT_ID` / `GITHUB_CLIENT_SECRET`, callback
> `http://localhost:8080/api/v1/auth/callback`).

## 4. Connect an organization or specific repositories

1. In TowerCrane go to **Integrations → GitHub → Connect organization or repos**.
2. On GitHub, pick the org or account. Then choose **All repositories** or **Only select repositories**.
   Selecting repositories is how you connect specific repos.
3. GitHub sends you back to TowerCrane, which asks before connecting the account. Connect only the ones you know:
   anyone can install a public app.
4. **Repositories → Connect new** now lists every repo the app can see that isn't connected yet. Connect your project's repositories:
   the one with `project.yaml` (configuration) and its code repositories. The project appears in **Projects**
   on its own.

To change which repos the app can see later, use **Change repos** next to the installation, or on GitHub:
**Settings → Applications → Installed GitHub Apps → your app → Configure → Repository access**. Only the
installation's owner can change it (a CLI token can't).

Teams: each project gives roles to teams of the organizations where the app is installed, in its `project.yaml`: see
[Roles](./MANIFESTS.md#github-teams). Repository access is chosen per installation on GitHub, not per team.

## 5. Require the policy check on PRs

In the repository: **Settings → Branches → Branch protection rule** for the default branch →
**Require status checks to pass before merging** → select `towercrane/policy`. The check only shows up in that list
after TowerCrane has reported it once, so open any PR first.

Results of the check:

| Status | Meaning |
|---|---|
| ✅ success | No policy problems. If the PR changes manifests, the description says how many: merging applies them (merging is the approval) |
| ❌ failure | The PR changes code outside an Application's `editScope`, or a manifest is invalid |

Only declared Applications are checked. The PR check is off by default; enable it with `TOWERCRANE_PR_CHECKS=true`.

### Comments on merged pull requests

With `TOWERCRANE_PR_COMMENTS=true` (off by default), TowerCrane comments on the pull request whose merge it
processed when an Application the merge affects:

- waits for approval (the comment says so when the plan is a destroy);
- fails or isn't applied: blocked, rejected, discarded, or skipped because of one it depends on.

It also comments when all of them ended, applied automatically or after an approval. It doesn't wait for the rest of the rollout.
If one that failed or was discarded is planned again or retried, it comments how that goes too.

The merge affects the Applications whose code or manifest it changed, and the ones that depend on them (`dependsOn`). Others that
were already failing are planned again too, but not mentioned.

A comment lists each Application the merge affects, its result and links to its plan and apply (each operation has its own page). It never includes
the plan or an error, only the project and Application names: anyone who can read the repository reads the comment.

- **Permission**: change the GitHub App's *Pull requests* to **Read and write**, then accept it in the
  installation (GitHub → Settings → Applications → your app → Review request). Without it TowerCrane works the
  same and logs that it can't comment. No restart is needed.
- **If GitHub fails**, the comment is tried again after a minute, then less and less often (at most an hour apart), until a day
  after the rollout ended. Each outcome is commented once per merge, also after a restart.
- A commit pushed without a pull request gets no comment.
- **Links** use `FRONTEND_URL`: it must be an address your team can open.
  Someone who is not signed in reaches the linked page after signing in.
- TowerCrane processes the latest commit of the default branch. If two pull requests are merged between two polls,
  only the last one gets the comment, about what both changed.
- If another merge comes while an Application waits for approval, or after it failed or was discarded, it is planned again and
  the links of the older comments show the plans as they ended. If the new merge affects that Application too, its own pull
  request gets the comments from then on; if not, the older one still does, until it is applied.
- Planning an Application again while it waits for approval doesn't comment again.

## 6. Add the Floci AWS account

1. Start Floci from the TowerCrane repo: `docker compose up -d floci`. It listens on `http://localhost:4566`.
   EC2 instances and RDS databases run as real containers through the Docker socket.
2. Go to **Integrations → Cloud providers → Add AWS account**:
   - Name: `floci-dev`
   - Account ID: `000000000000` (Floci's default account)
   - Access key / secret: `test` / `test` (Floci accepts any non-empty value)
   - Region: `us-east-1`
   - Endpoint URL: `http://localhost:4566`, or `http://floci:4566` if the backend runs inside the same compose.
3. **Save and verify**. TowerCrane calls STS `GetCallerIdentity` on Floci and checks the account ID.
4. Declare it in the project's `project.yaml` (`cloudAccounts: [floci-dev]`) and merge: it is usable at once.
   For a project created by hand, pick it in the project's **Settings**.

To change an account later (its endpoint, region, keys or name), an admin edits it with the pencil next to it. Leave both
keys empty to keep the stored ones. Saving verifies it again. The manifests refer to it by name: after renaming it, update them.

tofu then runs with `AWS_ACCESS_KEY_ID`, `AWS_SECRET_ACCESS_KEY`, `AWS_REGION` and `AWS_ENDPOINT_URL` from that
account. It never inherits the server's own AWS, database, GitHub or TowerCrane variables.

### tofu

With `docker compose`, the backend's image has the engines (OpenTofu and Terragrunt by
default). When running the backend with `go run`, install `git` and OpenTofu locally
(https://opentofu.org/docs/intro/install/). See [RUNNER.md](./RUNNER.md#engines-and-versions).
