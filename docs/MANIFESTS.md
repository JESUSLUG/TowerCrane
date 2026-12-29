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
every first apply), the `reject` rules, the `editScope` of code changes, and the admins' emergency mode and [locks](#locks).

## Applying

TowerCrane polls GitHub (every 3 minutes by default; **Refresh** checks
right away, see [below](#refresh)). After a new commit on the
default branch it plans the Applications the commit affects (see
[Rollouts](#rollouts-and-dependson)).
Two commits merged between two polls are planned together: a plan compares all the code with the cloud. Then:

| Plan result | What happens |
|---|---|
| No changes | Nothing |
| Blocked by the policy | The plan shows why |
| Every change `auto`, within the edit scope, not the first apply (nor the first after a destroy) | Applied automatically |
| Some change `reject` | Nothing is applied, not even its other changes; its dependents are skipped |
| Otherwise, or while it is [locked](#locks) | Waits in "Waiting for your yes" until an **approver** of that Application confirms |

Confirming applies **exactly the saved plan**. It is refused if something the plan depends on was merged since then
(the same as in [what starts a plan](#rollouts-and-dependson)), and the policy is re-checked first.

**Emergency mode (admins only)** runs plan, apply or destroy on an Application without the
policy. It requires typing the Application name, is recorded as EMERGENCY, and doesn't count as
the policy's baseline: code outside the `editScope` still blocks the next plans until it is allowed or reverted.

It is the only way to apply or destroy by hand. Otherwise, **Plan** and say "yes" to it, and [delete the
code](#removing-things-code-vs-manifests) to destroy an Application.

After any destroy, creating the Application again waits for a "yes", even with `apply: auto`.

### Locks

In an emergency, an admin can lock an Application or a whole group: **Lock**, next to Refresh on its page. An
emergency apply or destroy also offers to lock the Application; it is recommended with a destroy.

| While it is locked | |
|---|---|
| Merges and Refresh | Plan, and wait. Nothing is applied, even with `apply: auto` |
| Saying "yes" | Refused. A plan that waits for a "yes" keeps waiting |
| Jobs | Don't run. A late apply is skipped; a late destroy runs once it is unlocked |
| An apply or destroy that already started changing the cloud | Is left to finish |
| Applications that depend on it | Wait for it |
| Emergency mode | Still works, for admins |

Everyone who sees the Application sees who locked it, when and why. Only an admin unlocks it, and that applies nothing by
itself: what was planned meanwhile waits for a "yes". Moving an Application to another group makes it a new one, so a
lock doesn't follow it.

### Refresh

It reads the manifests and the code now, and plans what changed:

| Where | Plans |
|---|---|
| The project, or any of its groups | Everything that changed in the project |
| An Application | Only that one, followed by the ones that depend on it |

In an Application, the changes of the others wait for the next poll. If it depends on another one that also has changes,
nothing is planned and TowerCrane says so: refresh the project to deploy them in order.

### Planning again

TowerCrane looks at GitHub, not at the cloud. After a change made outside it (someone applied by hand, or fixed
what blocked a plan), nothing happens until there is a new plan:

| How | Who | Plans | If every change is `auto` |
|---|---|---|---|
| **Retry** or **Plan** in the rollout | approver of that Application | That Application, and the ones skipped because of another | Applied |
| **Plan** in the Application | member of that Application | That Application | Waits for a "yes" |
| **Refresh → Plan again** in the project or a group | approver of the whole project | Every Application of the project | Applied |
| **Refresh → Plan again** in the Application | member of that Application | That Application | Waits for a "yes" |
| The next merge with something to deploy | - | What it affects, and what hasn't ended well yet | Applied |

When a rollout is waiting for a "yes" to an Application and you plan it again, the rollout goes on with the new plan:

| The new plan | The rollout |
|---|---|
| Waits for a "yes" | Waits for this one; the older plan can't be approved any more. Once it is applied, the Applications that depend on it start |
| Is discarded | Skips the Applications that depend on it |
| Has no changes | Has nothing to wait for: the older plan is retired and the Applications that depend on it start |
| Fails, or the policy blocks it | Keeps waiting for the older plan, which can still be approved |

If you approve the older plan before the new one is ready, the older one is applied and the new one can't be approved:
it was made before that apply. Plan again to see what is left to change.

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
  commitLocalState: false           # optional: commit local states to git (see State)
  access:                           # optional: what GitHub teams may do (see Roles)
    - team: acme/infra
      role: approver
```

- **Connecting** a repository with a Project manifest creates the project; every new commit of it
  updates it (name, code repositories, team permissions), and deleting the file removes the project (nothing in the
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
  since the last apply) looks at the code's commits, and a confirmed plan is refused if either moved
  (commits with only [local states](#local-state-in-git) don't count).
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

**State per group.** Every instance needs its own state. The code says where, using the group's name: see
[State](#state).

**Promotion.** In a rollout, every instance of a group waits for every instance of the groups in
its `after`. If one of them fails or is rejected, the later group is skipped.

**Groups are policy.** Changing a group (e.g. its cloud account) changes where every one of its
Applications is applied: protect `.towercrane/groups/` like the rest of `.towercrane/`.

## State

Where the state goes is up to your code: its `backend` block, or Terragrunt's `remote_state`. TowerCrane doesn't
configure it, and the manifests don't say where it is.

**The same code in several groups** needs one state per group. TowerCrane passes the group's name:

```hcl
# OpenTofu: declare the variable and use it in the key
variable "towercrane_group" {
  type = string
}

terraform {
  backend "s3" {
    bucket = "acme-tfstate"
    key    = "${var.towercrane_group}/vpc/terraform.tfstate"
    region = "us-east-1"
  }
}
```

```hcl
# Terragrunt: an environment variable
remote_state {
  config = {
    key = "${get_env("TOWERCRANE_GROUP", "default")}/${path_relative_to_include()}/terraform.tfstate"
  }
}
```

- Code that runs in one group, or one directory per environment, needs none of this: write the key as usual.
- Without groups the variable isn't set: give it a `default`.
- TowerCrane also sets `TOWERCRANE_APPLICATION`, `TOWERCRANE_INSTANCE` and `TOWERCRANE_CLOUD_ACCOUNT` in the
  environment.
- Variables in a `backend` block are an OpenTofu feature (1.8 or later). With an engine that doesn't have them, use one
  directory per environment or Terragrunt.
- Settings passed from outside the code (`-backend-config`) aren't supported.

**What TowerCrane refuses.** After `init` it reads where the state really is, and stops before planning when:

| Situation | Why |
|---|---|
| Another Application of the project already uses that state | Each would undo what the other applied |
| The state **moved** since the last apply | It would start from an empty state and plan to create everything again |
| A local state is committed to git, without `commitLocalState` | Updating the repository would replace it with the older one in git |

It records only the place (bucket, key...), never the backend's credentials. For a backend it can't locate (e.g. `pg`)
the log says so, and only a change of backend counts as a move.

**Moving a state.** Migrate it yourself (`tofu init -migrate-state`), then an admin runs an **emergency apply**, which
accepts the new location.

**Local state** works for trying things out: it is a file on the TowerCrane server, not shared or backed up, and the log
warns about it. Its name must end in `.tfstate`. With the docker runner it must also be inside the repository. A
Terragrunt unit must give the full path, because it runs from a cache folder:

```hcl
remote_state {
  backend = "local"
  config  = { path = "${get_terragrunt_dir()}/terraform.tfstate" }
}
```

### Local state in git

Teams that keep the state in the repository can let TowerCrane commit it. It is one choice for the whole project, off by
default:

```yaml
# project.yaml
spec:
  commitLocalState: true
```

After each apply or destroy, even a failed one, TowerCrane opens a pull request in the code repository with the state file
and merges it. If the branch rules require a review or a check, the pull request waits for it.

- The code repository must be connected through the GitHub App, with *Contents: Read and write* and
  *Pull requests: Read and write*. After changing them, accept the change in the installation (see
  [GITHUB_APP_SETUP.md](./GITHUB_APP_SETUP.md)).
- With several groups, put the group in the path, e.g.
  `${get_terragrunt_dir()}/states/${get_env("TOWERCRANE_GROUP")}/terraform.tfstate`: each needs its own file.
- These commits don't start a rollout, and a plan waiting for a "yes" stays valid.
- If the pull request waits or fails, the operation doesn't: TowerCrane keeps its own copy of the state, uses it, and
  tries again on the next operation. The operation's log says so.
- That copy lives in `WORKSPACE_DIR`, next to the clones. The default is a temporary folder, which a restart of the
  machine may empty: set it to a disk that lasts, or a state still waiting to be merged could be lost.
- After a destroy the file stays in the repository, with no resources in it.
- If someone commits a newer version of the same state, TowerCrane takes it. If git and TowerCrane's copy changed
  separately, it stops until someone reverts the one in git or an admin runs an emergency plan, which takes it.
- A `.gitignore` with `*.tfstate` doesn't get in the way.
- A state may contain secrets. Committing it is each team's decision.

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
- One run at a time per Job. "Run now" and "Destroy now" need an approver of its Application.

## Rollouts and `dependsOn`

A merge with something to deploy starts a **rollout**: all Applications of the commit, in an order where each one comes
after its `dependsOn`. Only the ones the commit can affect are planned: an Application is compared
with the last commit where it ended well (applied, no changes or unchanged) and planned when any of its
files changed since then (its directories, modules, Terragrunt includes such as `root.hcl`, or what its
manifests say about the plan), when it never ended well, or when an Application it depends on is planned.
The rest show as **unchanged** (they count as done for their dependents); "Plan" on one plans it anyway,
and [Plan again](#planning-again) in the project plans everything. An Application starts only once its dependencies were applied or had no
changes, so its plan already sees what they created. If a dependency fails, is rejected or
discarded, its dependents are skipped. Admins can reorder Applications that don't depend on each
other, pause and resume them, and approvers can retry theirs; `dependsOn` itself can only be bypassed in emergency mode.
An Application whose code was deleted is destroyed in its place in the rollout ("Code deleted"). Its dependents
wait for the destroy, and removed units that used it are destroyed first (see
[Removing things](#removing-things-code-vs-manifests)).
Cross-repository `dependsOn` is planned (issue #1).

What each change in the manifests does:

| Change | Plans |
|---|---|
| An Application's `source`, `variables` or `destination` | That Application |
| An Application's `groups` | It, in the groups it is added to |
| A Group's `cloudAccount` | The Applications of the group |
| `spec.engine` in `project.yaml` | The Applications that take their engine from it |
| `syncPolicy`, `editScope`, a Group's `after`, the project's `sources` or `cloudAccounts` | Nothing, unless the Application has changes that haven't ended well: then it is planned again, as this may unblock it |
| `spec.access`, descriptions, labels, `display` | Nothing |

A merge that plans nothing starts no rollout: TowerCrane uses the new manifests from then on, and **Refresh** says there is
nothing to deploy. A plan that waits for a "yes" keeps waiting, and one that failed waits for a **Retry** or for a merge with
something to deploy.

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
- A commit that changes the engine in `project.yaml` plans the Applications that take it from there. Other changes in
  that file (such as `access`) plan nothing.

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

A permission says **who** has a **role** and **where**.

| Who | Where their permissions are given |
|---|---|
| GitHub teams | In each project's `project.yaml`, with a pull request |
| People outside those teams (invited, for example) | On the **Team** page, by an admin |
| Admins | `TOWERCRANE_ADMINS` in the server config, or the Team page |

Each role includes the one before:

| Role | Can |
|---|---|
| read-only | View Applications, plans, logs and rollouts |
| member | Refresh, and run plans (they wait for a "yes") |
| approver | Say "yes" (which applies the plan) or discard, retry in the rollout, and run or destroy Jobs |
| admin | Emergency mode (apply and destroy), lock and unlock, reorder and pause rollouts, connect repositories and cloud accounts, project settings, people and their permissions |

### GitHub teams

```yaml
# project.yaml
apiVersion: towercrane.io/v1alpha1
kind: Project
metadata:
  name: platform
spec:
  access:
    - team: acme/infra              # org/team-slug
      role: approver                # the whole project
    - team: acme/developers
      role: approver
      groups: [sandbox, qa]         # everything in these groups
    - team: acme/developers
      role: read-only
      groups: [prod]
    - team: acme/data
      role: member
      applications: [ecr]           # this Application, in all its groups
```

| A rule with | Applies to |
|---|---|
| Neither `groups` nor `applications` | The whole project |
| `groups` | All the Applications of those groups, also the ones added later |
| `applications` | Those Applications, in every group they are in |
| Both | Those Applications, only in those groups |

For all of one group and only some Applications of another, write two rules. To let a team look at everything and approve
in one group, give it `read-only` on the project and `approver` on the group.

- **It applies once merged**, like the rest of the manifests. Removing a rule takes the permission away.
- **Only teams of connected organizations count**: those where an admin installed the GitHub App. A team of any other
  organization gets nothing, and the project's alerts say so. The repository itself can be in another account.
- **Teams and their members are managed in GitHub.** TowerCrane reads who is in them when someone signs in
  with GitHub, and every 15 minutes. Someone who signs in with a password has no teams. If the organization restricts
  OAuth apps, [approve TowerCrane there](./GITHUB_OAUTH_SETUP.md#3-organization-access) first.
- **With an error** (a group that doesn't exist, for example), the pull request's check fails (with
  `TOWERCRANE_PR_CHECKS`). If it is merged anyway,
  the project's alerts show it and the last valid permissions stay.
- **Whoever can merge `project.yaml` can give permissions** on the project: protect it with `CODEOWNERS`.
- The Team page shows what each team has and the file it comes from. Its **Refresh** button reads every `project.yaml` and
  the members of the teams right away, and says what is wrong if a rule can't be applied. It never starts a plan.

**Admins are global**, so a project can't name them. The server config does, with GitHub logins, emails or teams:

```
TOWERCRANE_ADMINS=octocat,ana@example.com,@acme/infra
```

### People

An admin gives a person a role on the Team page, or invites them with one: on everything, a project, or some of its
groups and Applications. Choosing them works like `groups` and `applications` in `spec.access`.

An invitation is a link that works once and expires after 7 days. The permissions it gives don't expire.

Removing a person ends their session, and they can't sign in until they are invited again.

### How permissions work

- **They add up.** Someone in `acme/developers` approves in `sandbox` and only looks at `prod`. No permission takes away
  what another one gives.
- **People only see what they have a permission on.** Other projects, groups and Applications don't show up. A rollout
  counts the ones left out, without their names.
- **Without permissions**, someone can sign in but sees nothing until they get one.
- **A person's permission on something renamed or deleted** gives nothing, and Team marks it.
- **There is always an admin**: the last one can't be removed.

Roles are about TowerCrane. Who can change the manifests and the code is decided in GitHub (branch protection and
CODEOWNERS): a merged change with `apply: auto` is applied without a "yes" here.
