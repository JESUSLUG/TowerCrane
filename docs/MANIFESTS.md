# TowerCrane manifests reference

TowerCrane decides what it manages, and how, from **manifests**: declarative
YAML files (Applications, Groups, Jobs, Diagrams) in the project's **manifests folder**. By default
that is `.towercrane/` at the root of the repository, next to the code; a repository that only
holds configuration can keep them at its root instead (see [Manifests folder](#manifests-folder)).
The OpenTofu code itself carries no TowerCrane annotations. Paths below use the default
`.towercrane/`.

## Application manifest

```yaml
apiVersion: towercrane.io/v1alpha1
kind: Application
metadata:
  name: example-dev                 # lowercase letters, digits, dashes
spec:
  groups: [sandbox, prod]           # where it is applied (Groups, below); or group: sandbox
  source:
    path: environments/dev          # a root module, or a Terragrunt unit (has terragrunt.hcl)
    engine: opentofu                # the default
  # Without groups, the cloud account is named here instead:
  # destination:
  #   cloudAccount: floci-dev
  syncPolicy:
    apply: manual                   # default for changes no rule matches: auto | manual
    dependsOn: [network]            # roll out after these Applications (same repo)
    rules:                          # per planned change, first match wins
      - when:
          actions: [create]
          resources: ["aws_secretsmanager_secret.*"]
        apply: auto
      - when:
          actions: [delete]
        apply: reject
  editScope:
    rules:
      - files: ["environments/dev/variables.tf"]
        blocks: ["variable.instance_count", "variable.instance_type"]
        dependents: true
      - files: ["modules/compute/*.tf"]
        blocks: ["*"]
  variables:                        # non-secret values, passed as TF_VAR_<name>
    environment: dev
  display:
    showSource: true                # show this Application's HCL on the map
```

Parsing is strict. Unknown or misspelled fields, a wrong `apiVersion` or `kind`, or invalid
values make the manifest invalid, so a typo can never silently widen what TowerCrane may change.
Each Application name must be unique.

## What an Application may change: `editScope`

`editScope` is deny-by-default. Without it, nothing may change. `editScope.all: true` allows
any change and is meant for sandboxes (the plan guard and `syncPolicy` still apply). Narrow rules are
for where the code's owners and the platform's owners are different people. For example, the apps
repository may only change a service's configuration, never its module:

```yaml
editScope:
  rules:
    - files: ["us-east-1/web/terragrunt.hcl"]
      blocks: ["inputs.environment"]   # only this input; "inputs" allows them all
      dependents: true                 # and what it changes in the plan (the instance)
```

Each rule allows:

- **`files`:** repository-relative globs. `*` matches within a directory and `**` matches
  across directories.
- **`blocks`:** which HCL blocks of those files may change. The block addresses are:
  `resource.<type>.<name>`, `data.<type>.<name>`, `module.<name>`, `variable.<name>`,
  `output.<name>`, `local.<name>` (each local separately), `provider.<name>`, `terraform`,
  `moved`, `removed`, `import`. Use `*` as a wildcard. Non-HCL files such as `.tfvars` need
  `blocks: ["*"]`.
- **`dependents: true`:** whatever uses the allowed blocks may also change in the plan,
  directly or through locals, variables, outputs and module calls.
- **`attributes` / `exclude` (optional):** which attributes of the resources the rule allows (its
  blocks and, with `dependents`, what they reach) may change. Without them, any attribute may change.

### Attribute scope: `attributes` and `exclude`

A rule can allow a resource but only some of its attributes:

```yaml
editScope:
  rules:
    - files: ["us-east-1/web/terragrunt.hcl"]
      blocks: ["inputs.environment"]
      dependents: true
      attributes: ["user_data"]        # the instance may change, but only its user_data
    - files: ["modules/web/main.tf"]
      blocks: ["resource.aws_instance.web"]
      exclude: ["ami"]                 # anything of the instance except its AMI
```

- Paths are dot-separated, without list indexes: `instance_type`, `tags.Owner`, `ingress.from_port`. A
  pattern also allows everything below it (`tags` allows `tags.Owner`), and `*` is a wildcard.
- **It is checked on the real plan**, attribute by attribute (`before` against `after` in
  `tofu show -json`). A value usually arrives through a variable or an input, so the attribute's own line
  doesn't change. Only the attributes the code sets count. What the provider computes (`id`, `arn`,
  `public_ip`, unknown after a replace) follows from them. A value only known after apply counts as
  changed.
- **The diff check** sees the attributes written in the block itself. It refuses the ones its rules don't
  allow, and needs an attribute allowed whole to remove it, because the plan only knows the new code.
- A rule that limits attributes allows **updates and replaces** of its resources, not creating or
  deleting them. Whether a replace may be applied is still up to `syncPolicy` (see below).
- When several rules cover a resource, one of them must allow the whole change. A rule without
  `attributes` allows any attribute.

TowerCrane checks every change twice, and both checks must pass:

1. **Against the git diff, before planning.** Every changed file of the Application must match
   a rule. Inside it, every added, changed or removed block must be allowed. Comments and
   whitespace outside blocks don't count. Docs (`*.md`) and other Applications' files are ignored.
2. **Against the real plan (`tofu show -json`), before applying.** Every resource the plan
   changes must belong to an allowed block, or be a dependent of one if `dependents: true`.

The plan check catches what the diff can't see: a `locals` change that ripples into protected
resources, `moved {}` and `removed {}` blocks, or drift in the cloud.

For **Terragrunt** units, the unit's `terragrunt.hcl` blocks are addressed as `inputs`,
`dependency.<name>`, `include.<name>`, `terraform`, `local.<name>`… Its `terraform { source }` module
is the root module (plan addresses have no `module.` prefix), and an included `root.hcl` belongs to
every unit that includes it.

`inputs = { ... }` is split per key: `inputs.<key>` allows one input, and `inputs` all of them. With
`dependents: true` an input is followed into the module as `variable.<key>`, so the plan may change
only what uses that variable. A `dependency.<name>` reaches what its outputs feed through the inputs.
When `inputs` isn't an object literal (`merge(...)`, a local), it can't be split. It is then a single
block that only the `inputs` pattern allows, and with `dependents` it may change the whole module.

When a change is blocked, the message lists every file and block outside the scope, says what the
rules for that file allow, and ends with the rule to merge in the manifest:

```
Changes outside the Application's editScope:
  - us-east-1/web/terragrunt.hcl inputs.name: changed, but the editScope rules for this file only allow inputs.environment
To allow it, merge in test-us-east-1/web.yaml (add the blocks to an existing rule for the same file, if there is one):
  editScope:
    rules:
      - files: ["us-east-1/web/terragrunt.hcl"]
        blocks: ["inputs.name"]
```

## How a plan is applied: `syncPolicy`

`editScope` answers **what** may change (files, blocks, attributes: allowed or blocked). `syncPolicy`
answers **how a change is applied, given its impact**: which actions (`create`, `update`, `delete`,
`replace`) on which resources apply on their own, wait for a "yes" or are rejected. Impact rules belong
here, not in the editScope:

```yaml
syncPolicy:
  apply: auto
  rules:
    - when: {actions: [replace], resources: ["aws_instance.*"]}
      apply: manual        # a new instance (new IP) waits for a "yes"
    - when: {actions: [delete], resources: ["aws_db_instance.*", "aws_s3_bucket.*"]}
      apply: reject        # never
```

After the plan, every planned change is matched against `syncPolicy.rules`. The first matching rule
decides `auto`, `manual` or `reject`. A change no rule matches gets `syncPolicy.apply`, which is
`manual` when omitted. Deletes and replaces are not special: what is merged is applied, so a
resource removed from the code is destroyed as `syncPolicy.apply` says. An Application that must not lose
something declares it beforehand with a rule (`actions: [delete]` or `[replace]`, optionally limited to
some `resources`) and `manual` or `reject`; OpenTofu's `lifecycle { prevent_destroy = true }` still works
too. Remember that a delete in a plan doesn't always mean you removed something: renaming a resource
without a `moved` block, changing a `for_each` key or an argument that forces a new resource also plan
deletes or replaces. The plan as a whole gets the strictest decision:

| Decision | Effect |
|---|---|
| `auto` | Applied without asking (after a merge). It is still planned first: the plan is what the policy checks and what is applied |
| `manual` | Waits for an approver's "yes" |
| `reject` | Never applied, not even with a "yes"; Applications that depend on it are skipped |

The **first apply** of an Application ("onboarding") has nothing to compare against. The edit
scope is skipped, the plan guard still applies, and it always waits for an approver's "yes",
even with `apply: auto`.

### Attribute rules: `when.attributes`

A rule can also say **which attributes** of an update it covers, so parts of the same resource are applied
differently. Example: an App Runner service where environment variables apply on their own, but secrets,
cpu and memory wait for a "yes", and replacing or deleting the service never happens:

```yaml
syncPolicy:
  apply: manual            # whatever no rule covers
  rules:
    - when:
        actions: [update]
        resources: ["aws_apprunner_service.this"]
        attributes: ["*.runtime_environment_variables"]
      apply: auto
    - when:
        actions: [update]
        resources: ["aws_apprunner_service.this"]
        attributes: ["*.runtime_environment_secrets"]
      apply: manual
    - when:
        actions: [update]
        resources: ["aws_apprunner_service.this"]
        attributes: ["instance_configuration.cpu", "instance_configuration.memory"]
      apply: manual
    - when: {resources: ["aws_iam_role_policy.read_secrets"]}
      apply: manual
    - when: {actions: [delete, replace], resources: ["aws_apprunner_service.this"]}
      apply: reject
```

- Attribute paths come from the plan (`tofu show -json`), dot-separated without list indexes
  (`source_configuration.image_repository.image_configuration.runtime_environment_variables.GREETING`).
  A pattern covers its whole subtree, and `*` matches any part of the path. Only attributes you set in the
  code count; computed ones (`id`, `arn`, …) are ignored, and a value known only after apply counts as changed.
- Each changed attribute takes the **first** rule that matches its action, resource and attribute. A rule
  without `attributes` covers every attribute; a rule with `attributes` covers only those. An attribute no
  rule covers gets `syncPolicy.apply`. Rules can be stricter or more permissive than the global value.
- The change, and the whole plan, get the **strictest** decision (`reject` > `manual` > `auto`).
- `attributes` only work with `update` and `replace`; a create or delete has no "changed attributes", so
  those rules are skipped and the change is decided as a whole. If the plan has no attribute values,
  a change an attribute rule could apply to is never decided more leniently than `manual`.

**The plan is never split.** If a PR changes the environment variables (auto) and adds a secret (manual),
the whole plan waits for a "yes": one resource is one API call, and what is approved must be exactly what is
applied. The waiting message lists what needs the "yes" and, separately, what would have applied on its own,
so you can split it into two PRs if you prefer.

### Example: one Lambda, two teams

Developers change the environment variables and the image. The infrastructure team changes the memory, and
applies it outside TowerCrane, so TowerCrane must never apply it:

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

TowerCrane doesn't notice changes made outside it: [plan again](#planning-again) once they are
applied. Both sides must use the same state. Keep the memory allowed in `editScope`: it compares the code with the last
commit TowerCrane applied, so leaving the memory out would block the variable even in the first case.

### Removing things: code vs. manifests

The two layers mean different things, so removing them does different things:

| You remove | It means | TowerCrane |
|---|---|---|
| Resources from the code (a `.tf` file, a block) | "this must not exist" | Plans their deletes; the `syncPolicy` decides as for any change |
| The whole unit (nothing left in `source.path`), manifest still there | "nothing must exist here" | Plans a **destroy** of the Application (see below) |
| The manifest (or a group from `spec.groups`) | "stop managing it" | **Orphans** it: nothing is destroyed, its resources stay in the cloud and the project's alerts list it |

Orphaning works like Argo CD without the resources finalizer, Crossplane's `deletionPolicy: Orphan` or
OpenTofu's `removed { lifecycle { destroy = false } }`. Reorganizing manifests (renaming, moving to another
group) never touches the cloud. To destroy an orphaned Application, restore its manifest and delete its
code.

When an applied Application's code is gone, the rollout's item for it is marked **Code deleted**. Its
destroy runs with the **current manifest** and the **code of its last apply**. Only that code knows what
exists, so TowerCrane checks it out. The policy is the usual one:

- `editScope` must allow deleting those files (`all: true`, or rules covering them);
- the destroy plan goes through `syncPolicy`: with `apply: auto` and no rule about delete it is destroyed
  right away, and a rule decides otherwise:

```yaml
syncPolicy:
  apply: auto
  rules:
    - when:
        actions: [delete]
      apply: manual      # the destroy waits for a "yes" (reject: it is kept)
```

The rule can come in the same pull request: it is the current manifest. Removed units that depended on
another removed unit are destroyed first. A rejected destroy leaves the resources in the cloud. Later
rollouts show it as rejected without planning again, and "Retry" plans it again. If the code comes back,
the Application starts over with a first apply.

With code in another repository, merging there first can delete a unit while its manifest still points to
it. Moving a unit to another directory without updating `source.path` reads as deleting it. Protect
anything that matters with a `delete` rule (`manual` or `reject`), or with OpenTofu's
`lifecycle { prevent_destroy = true }`.

## Merging is the approval

TowerCrane follows GitOps strictly: **what is merged on the default branch is the policy**. There is
no second approval of manifests inside TowerCrane. Who may change `.towercrane/` (Applications,
Groups, Diagrams) is decided where the code lives, in GitHub:

- protect the default branch and require pull requests;
- add a `CODEOWNERS` rule for the manifests, e.g. `/.towercrane/ @your-org/platform` (or
  `* @your-org/platform` when the whole repository is configuration);
- enable "Require review from Code Owners", so that rule is enforced and not just suggested.

The repository page shows whether this is in place ("protection" panel) and warns when anyone who can
push could change the policy. For complete separation, keep the manifests in a repository the
developers can't write to (planned: a configuration repository pointing to code repositories).

What TowerCrane still decides at run time: the approver's "yes" before applying (`apply: manual` and
every first apply), the `reject` rules, the `editScope` of code changes and the admins' emergency mode.

## Applying

TowerCrane polls GitHub (every 3 minutes by default; **Refresh** checks right away). After a new commit on the
default branch it plans the Applications the commit affects (see
[Rollouts](#rollouts-and-dependson)).
Two commits merged between two polls are planned together: a plan compares all the code with the cloud. Then:

| Plan result | What happens |
|---|---|
| No changes | Nothing |
| Blocked by the policy | The plan shows why |
| Every change `auto`, within the edit scope, not the first apply | Applied automatically |
| Some change `reject` | Nothing is applied, not even its other changes; its dependents are skipped |
| Otherwise | Waits in "Waiting for your yes" until an **approver or admin** confirms |

Confirming applies **exactly the saved plan**. It is refused if the branch moved on since the
plan, and the policy is re-checked first.

**Emergency mode (admins only)** runs plan, apply or destroy on an Application without the
policy. It requires typing the Application name, is recorded as EMERGENCY, and doesn't count as
the policy's baseline: code outside the `editScope` still blocks the next plans until it is allowed or reverted. A normal destroy needs `editScope.all: true` and a rule that doesn't reject
delete.

### Planning again

TowerCrane looks at GitHub, not at the cloud. After a change made outside it (someone applied by hand, or fixed
what blocked a plan), nothing happens until there is a new plan:

| How | Who | Plans | If every change is `auto` |
|---|---|---|---|
| **Retry** or **Plan** in the rollout | admin | That Application, and the ones skipped because of another | Applied |
| **Plan** in the Application | member | That Application | Waits for a "yes" |
| **Refresh → Plan again** | member | Every Application of the project | Applied |
| The next merge in the project | - | What it affects, and what hasn't ended well yet | Applied |

### Status of an Application

| Status | Its latest operation |
|---|---|
| Synced | An apply, or a plan without changes |
| Out of sync | A plan with changes that hasn't been applied |
| Running | Is still running |
| Error | Failed |
| Destroyed | A destroy |
| Not applied yet | None |

It is what TowerCrane saw the last time it looked: a change made in the cloud afterwards doesn't show until the
next plan.

## Projects and code repositories

A **project** is where TowerCrane works: groups, Applications, Jobs, rollouts and cloud accounts. It reads
its manifests from a **configuration repository** and runs code from it and from its **code
repositories**. Connected repositories (Repositories) are only the inventory projects pick from.

A project is a manifest too. The configuration repository declares it:

```yaml
# project.yaml
apiVersion: towercrane.io/v1alpha1
kind: Project
metadata:
  name: platform
spec:
  description: Infrastructure and services
  sources:                          # code repositories (owner/name)
    - acme/infra
    - acme/apps
  cloudAccounts: [aws-prod]         # usable once merged (must exist in TowerCrane)
  engine: opentofu                  # optional: default engine of its Applications (see Engines)
```

- **Connecting** a repository with a Project manifest creates the project; every new commit of it
  updates it (name, code repositories), and deleting the file removes the project (nothing in the
  cloud is touched). Its name, folder and code repositories change only through a pull request.
- **The manifests folder is where the file lives**: `project.yaml` at the root means the whole
  repository is configuration; `.towercrane/project.yaml` means `.towercrane/`. A repository has at most
  one Project manifest, at its root, in `.towercrane/` or in any non-hidden folder.
- **Cloud accounts are declared by the manifest and usable once merged.** Credentials are TowerCrane's
  own secrets, so each declared account must exist in TowerCrane (Integrations); the manifest only names
  it. An Application can only use an account the project declares; anything else fails before running,
  unless an admin switches its group to another account as an emergency (see below).
- **Code repositories must be connected.** The project page lists the ones the manifest names that
  aren't, and they are picked up as soon as they are connected.
- Repositories without a Project manifest (like single-repository examples) can still be made a project
  by hand (Projects → Create by hand), with the same settings in the UI.

The code of an Application can live in another repository than its manifest:

```yaml
spec:
  source:
    repo: acme/infra-services        # a code repository of the project
    path: us-east-1/prod/servicio-1
```

- The repository must be one of the project's code repositories (an admin chooses them in the project's
  settings); otherwise the Application fails before running anything.
- Each operation records two commits: the manifests' and the code's. The web interface shows both with their
  repository, linked to GitHub (`code towercrane-infra@a3e7963 · manifests towercrane-platform@202e26b`); a rollout is
  named after the manifests' commit. The policy (editScope, the diff
  since the last apply) looks at the code's commits, and a confirmed plan is refused if either moved.
- TowerCrane watches every repository of a project: a commit in the configuration plans the Applications
  whose manifest or group changed; a commit in a code repository plans the Applications whose code it
  touches.
- Terragrunt `dependency` blocks only reach units of the same repository. Across repositories, share
  data the cloud's way: data sources by tags (recommended), SSM parameters or remote state.
- With Terragrunt, TowerCrane runs with backend bootstrap on, so a remote state bucket (e.g. S3) is
  created the first time a unit uses it.

For complete separation, keep the configuration repository writable only by the platform team.

### Manifests folder

Each project says where its manifests live in the configuration repository: where its `project.yaml` is,
or, for a project created by hand, its **Manifests folder** setting:

| Folder | When | What counts as a manifest |
|---|---|---|
| `.towercrane` (default) | Manifests next to the code in the same repository | Every `.yaml`/`.yml` under `.towercrane/` (an invalid one is an error) |
| `/` (repository root) | A repository that only holds configuration | Every `.yaml`/`.yml` outside hidden folders whose `apiVersion` is `towercrane.io/v1alpha1`; other YAML (CI workflows, docker-compose…) is ignored |
| Any other folder (`config`, `deploy/tc`…) | Your own convention | Like `.towercrane` |

A configuration-only repository at the root looks like:

```
groups/sandbox-us-east-1.yaml
sandbox-us-east-1/servicio-1.yaml
jobs/lambda-job.yaml
.github/CODEOWNERS          * @your-org/platform
```

The protection check (project page) verifies that `CODEOWNERS` covers the configured folder, and every
subfolder of it.

## Groups and cloud accounts

A **Group** says where Applications are applied: its cloud account, where their state goes, and the
groups it comes after.
Group manifests live in `.towercrane/` too (any file, `.towercrane/groups/` by convention):

```yaml
apiVersion: towercrane.io/v1alpha1
kind: Group
metadata:
  name: prod
spec:
  cloudAccount: aws-prod            # declared in project.yaml (spec.cloudAccounts)
  after: [sandbox]                  # promotion: prod starts once sandbox applied cleanly
  description: Production
  state:                            # where its instances keep their state, see "State" below
    backend: s3
    config:
      bucket: acme-tfstate-prod
      region: us-east-1
      use_lockfile: true
```

An Application lists its groups and TowerCrane runs **one instance per group**, named
`<application>@<group>` (`servicio-1@sandbox`, `servicio-1@prod`). Every instance has its own
history, approvals and baseline, and runs with its group's cloud account. `dependsOn` is resolved
inside the same group: `servicio-1@prod` waits for `vpc@prod`. To depend on an Application of
another group, name its instance: `dependsOn: [vpc@general-us-east-1, ecr]` (here `ecr` is the
one of the same group). An Application without groups can be a dependency of any group.

The same name can be used by different manifests in different groups, e.g. `.towercrane/sandbox/ecr.yaml`
(`groups: [sandbox]`, `path: us-east-1/sandbox/ecr`) and `.towercrane/prod/ecr.yaml`; only the same
name twice in one group is a duplicate.

This works for both layouts:

- **Shared code**: one `vpc/`, `lambda/`... for every environment, listed in several groups. Only
  the cloud account (and the state) changes.
- **One directory per environment**: `sandbox/vpc`, `prod/vpc`..., each Application in its own group.

**Cloud accounts per project (GitOps).** A project declares the cloud accounts it uses in its
`project.yaml` (`spec.cloudAccounts`), as many as it needs. They are usable as soon as they are merged:
nobody approves them in TowerCrane. The only requirement is that each one exists in TowerCrane
(Integrations), because that is where the credentials live; manifests never carry them. Who may change
`project.yaml` is decided in GitHub (branch protection, `CODEOWNERS`); the project's alerts warn when
that isn't in place, but never block.

Groups and Applications name accounts exactly. An instance whose account isn't declared in
`spec.cloudAccounts`, or doesn't exist in TowerCrane, fails before running anything. An Application
without groups and without `destination.cloudAccount` uses the project's account if it declares exactly
one. A project created by hand has no `project.yaml`: its accounts are the ones an admin picks in its
Settings.

**Emergency account switch.** Running a group with an account its manifest doesn't name is always an
emergency. An admin does it from the group's page (or the project's Settings → Groups): they pick any
account that exists in TowerCrane, write why, and type the group's name to confirm. It is recorded with
who, when and why, shown in the project's alerts (the bell) and at the top of every operation log that
uses it (`⚠ EMERGENCY cloud account override ...`). It ends when an admin goes back, or by itself as
soon as the group's manifest names a different account: the manifest is the truth again.

**State per group.** Every instance needs its own state. Set `spec.state` on the Group (see
[State](#state)); for Terragrunt units, key `remote_state` by group instead, with the
`TOWERCRANE_GROUP` TowerCrane sets (along with `TOWERCRANE_APPLICATION`, `TOWERCRANE_INSTANCE` and
`TOWERCRANE_CLOUD_ACCOUNT`):

```hcl
remote_state {
  config = {
    key = "${get_env("TOWERCRANE_GROUP", "default")}/${path_relative_to_include()}/terraform.tfstate"
  }
}
```

**Promotion.** In a rollout, every instance of a group waits for every instance of the groups in
its `after`. If one of them fails or is rejected, the later group is skipped.

**Groups are policy.** Changing a group (e.g. its cloud account) changes where every one of its
Applications is applied: protect `.towercrane/groups/` like the rest of `.towercrane/`.

## State

TowerCrane doesn't store OpenTofu state. The **code declares the backend**, with its location
left out, and the **manifest says where** the state of each instance goes:

```hcl
# network/vpc/backend.tf
terraform {
  backend "s3" {}        # TowerCrane fills in bucket, key... per instance
}
```

```yaml
# .towercrane/groups/prod.yaml (spec)
state:
  backend: s3                       # must match the backend block in the code
  config:                           # passed to init as -backend-config=<name>=<value>
    bucket: acme-tfstate-prod
    region: us-east-1
    use_lockfile: true
    key: "{project}/{group}/{app}/terraform.tfstate"   # optional: the s3 default
```

- `spec.state` on a **Group** applies to all its instances; an **Application** can set its own
  `spec.state`, which wins (e.g. for a state that already lives under another key). An Application
  without groups sets it there.
- Leave `key` out and every instance gets its own state from the default template. Set it only for
  another layout (`key: "{group}/network/{app}.tfstate"`, e.g. states that already exist) or to share
  a state on purpose (below).
- Values may use `{project}`, `{repo}` (the code repository), `{group}`, `{app}` and `{instance}`.
  Without groups, a `{group}/` path segment is dropped.
- Values are strings, numbers or booleans (nested settings such as `assume_role { }` aren't supported
  yet). Credentials are refused (`access_key`, `secret_key`, `token`...): the manifest is in git and
  every `init` is in the operation log; the cloud account provides them.
- The backend block must be in a `.tf` file of the root module (an `override.tf` / `*_override.tf`
  replaces it, as in OpenTofu). TowerCrane doesn't read `.tf.json` files.
- `{project}` is the project's name (the repository's name for a repository connected without a
  project). Renaming the project changes the default key, so TowerCrane sees the state as moved (see
  below).
- `state` is part of the Group's (or Application's) manifest, so changing where state goes is a
  policy change like any other.
- **Terragrunt** units keep using their `remote_state`; `spec.state` on one is an error.
- With an emulator such as Floci, add what its S3 needs, e.g. `use_path_style: true`,
  `skip_credentials_validation: true` and `skip_requesting_account_id: true`. The endpoint comes from
  the cloud account.

**Sharing a state on purpose.** Whether instances share a state is your decision; TowerCrane only
makes sure it is written down. Add `shared: true` to the state of **every** instance that shares it:

```yaml
# both groups/sandbox.yaml and groups/prod.yaml (spec)
state:
  backend: s3
  shared: true
  config:
    bucket: acme-tfstate
    key: vpc.tfstate           # fixed: every instance lands here
```

For a state the code sets (a backend fixed in the code, or local state), put `state: {shared: true}`
alone on the Applications or Groups; on an Application it keeps its group's `spec.state` and only
allows sharing it. Every operation of a shared state says so in its log
(`State shared on purpose (spec.state.shared) with vpc@sandbox`).

**What TowerCrane refuses**, before running anything:

| Situation | Why |
|---|---|
| `spec.state` but no `backend` block (or another type) in the code | The settings would have nowhere to go |
| An empty `backend "s3" {}` in the code but no `spec.state` | Nothing would say where the state goes |
| Two instances resolving to the same state (e.g. a fixed `key` in a Group used by one Application in two groups) | They would overwrite each other; reported when the manifests are loaded. Allowed with `shared: true` on all of them |
| One directory run by several instances (an Application in several groups) on **local state**, or on a backend **fixed in the code**, without `spec.state` | They would share one state. Allowed with `state: {shared: true}` on all of them |
| An instance whose state **moved** since its last apply | It would start from an empty state and plan to create everything again |

When an instance's state has to move: migrate it yourself (`tofu init -migrate-state`), then an admin
runs an **emergency apply**, which accepts the new location. Adding `spec.state` to an instance whose
backend was fully written in the code counts as a move too, even if it points to the same place.

An instance alone in its directory, without a backend, still runs on **local state** (a file in
TowerCrane's clone of the repository on the server), with a warning in the operation log: it isn't
shared or backed up, so use it only to try things out.

## Diagrams (switched off)

> **Switched off for now.** `kind: Diagram` was too early to be useful, so TowerCrane ignores Diagram
> manifests (no error, no warning: repositories that have them keep working) and a group's page shows
> its Applications as cards instead. The code is kept; it comes back by setting
> `manifest.DiagramsEnabled = true` in the backend and rendering `GroupDiagram` on the group page.
> What follows describes how it worked.

The first thing a group's page showed was its **diagram**, drawn from TowerCrane's own data (not by
parsing the OpenTofu code): the group's Applications, their `dependsOn` as solid arrows (the real
apply order) and, live, the latest rollout. A running Application shows a spinning clock, and one
waiting for a "yes" shows a speech bubble. Clicking an Application opens its page.

A `kind: Diagram` manifest styles it:

```yaml
apiVersion: towercrane.io/v1alpha1
kind: Diagram
metadata:
  name: sandbox
spec:
  group: sandbox                    # whose Applications it draws ("" = without group)
  sections:
    - name: Foundation
      color: blue
      apps: [vpc, ecr]
  nodes:
    vpc: {color: green, label: VPC}
    ecr: {color: red}
  links:                            # dashed, visual only: never changes the apply order
    - {from: secrets, to: servicio-1, label: reads the secret}
```

Colors: red, orange, yellow, green, teal, blue, purple, pink, gray. Names that aren't Applications
of the group are reported as warnings and ignored.

A Diagram is TowerCrane YAML: what is merged is what is drawn, and who may change it is up to the
repository's protection in GitHub, like the rest of `.towercrane/`.

## Jobs

A **Job** keeps an ephemeral Application up only when it's needed: TowerCrane applies it at scheduled
times (or on demand) and destroys it later, always through the usual plan/apply/destroy Operations
(logs, history, policy checks). For anything that should exist for a while and then go away: an EC2
that runs an automation, a test environment during office hours, a temporary database for a report.

```yaml
apiVersion: towercrane.io/v1alpha1
kind: Job
metadata:
  name: lambda-job
spec:
  application: lambda-job
  group: prod-us-east-1
  timezone: America/Mexico_City     # IANA zone (default UTC)
  apply:
    schedule: "0 9 * * 1-5"         # cron: minute hour day-of-month month day-of-week
  destroy:
    after: 1h                       # or schedule: "0 18 * * 1-5"
  manual: true                      # Run now / Destroy now (default true)
```

- The Application must declare `spec.lifecycle: job`. Merges never apply it (rollouts skip it), only
  its Job may destroy it, and no other Application may depend on it.
- The merged Job is the authorization: its runs need no "yes". Applies are still checked against the
  Application's policy (editScope, reject rules).
- Whether it is up comes from its latest successful apply or destroy, whoever ran it.
- Times fire once. If TowerCrane was down: a late apply (more than 10 minutes) is skipped and recorded
  as missed; a late destroy always runs ("catch-up"), so nothing stays up longer than intended.
- One run at a time per Job. "Run now" and "Destroy now" need an approver or admin.

## Rollouts and `dependsOn`

Every merge starts a **rollout**: all Applications of the commit, in an order where each one comes
after its `dependsOn`. Only the ones the commit can affect are planned: an Application is compared
with the last commit where it ended well (applied, no changes or unchanged) and planned when any of its
files changed since then (its directories, modules, Terragrunt includes such as `root.hcl`, its
manifest or its Group's), when it never ended well, or when an Application it depends on is planned.
The rest show as **unchanged** (they count as done for their dependents); "Plan" on one plans it anyway,
and a forced Refresh plans everything. An Application starts only once its dependencies were applied or had no
changes, so its plan already sees what they created. If a dependency fails, is rejected or
discarded, its dependents are skipped. Admins can reorder Applications that don't depend on each
other, pause, resume or retry them; `dependsOn` itself can only be bypassed in emergency mode.
An Application whose code was deleted is destroyed in its place in the rollout ("Code deleted"). Its dependents
wait for the destroy, and removed units that used it are destroyed first (see
[Removing things](#removing-things-code-vs-manifests)).
Cross-repository `dependsOn` is planned (issue #1).

## Engines

TowerCrane works with different infrastructure as code engines: it is continuously tested with OpenTofu and
compatible with others. It also supports Terragrunt.

Applications run with **OpenTofu** by default. The engine can be set for a whole project and for one
Application; the most specific wins:

| Where | Field | Applies to |
|---|---|---|
| Application | `spec.source.engine` | That Application |
| Project (`project.yaml`) | `spec.engine` | Its Applications that don't set their own |
| Neither | | `opentofu` |

- **Terragrunt isn't a value of these fields**: a `source.path` with a `terragrunt.hcl` runs through
  **Terragrunt** driving that engine.
- An invalid `spec.engine` never falls back to the default: the Applications that take their engine from it
  are refused until it is fixed.
- A commit that changes `project.yaml` plans the Applications that take their engine from it.

They run in a sandbox container per operation or,
with the `local` runner, from the server's `PATH`.

The engine must be one this TowerCrane offers (`TOWERCRANE_ENGINES`, by default OpenTofu and Terragrunt); see
[RUNNER.md](./RUNNER.md#engines-and-versions).

## Variables and secrets

TowerCrane does not store application variables or secrets. It orchestrates **what** is applied, **in which
order** and **whether it needs a "yes"**. Infrastructure that needs a secret reads it from the cloud itself,
for example with a `data "aws_secretsmanager_secret_version"` lookup, and the secret is created in AWS by
whoever owns it. `spec.variables` in a manifest can pass plain, non-secret values (as `TF_VAR_<name>`). tofu
runs with the Application's cloud account credentials and never inherits the server's own.

## Roles

| Role | Can |
|---|---|
| member | View everything, run plans |
| approver | Member + confirm plans (the "yes"), Run now / Destroy now on Jobs |
| admin | Approver + connect repositories, manage cloud accounts, destroy, emergency mode and emergency account switch, manage users and integrations |

A user's effective role is the **highest** of:

1. the role assigned in TowerCrane (Team page);
2. the role of a mapped GitHub team (`org/team-slug`);
3. `TOWERCRANE_ADMINS` in the server config (GitHub logins or emails).

The last admin can't be demoted.
