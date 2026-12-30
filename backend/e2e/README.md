# End-to-end tests with OpenTofu and Floci

A real TowerCrane (server, Postgres and OpenTofu) that deploys a Lambda to [Floci](https://floci.io), a local AWS
emulator. The only fake thing is GitHub: its API is answered from git repositories on disk, so no account, token or
secret is needed.

```bash
backend/e2e/run.sh                      # every scenario
backend/e2e/run.sh -run TestSimple -v   # any flag of "go test"
backend/e2e/run.sh web                  # the web interface, with Playwright
backend/e2e/run.sh floci                # the backend's own tests that need Floci (and Terragrunt)
```

It needs docker, go and tofu (and node for `web`). It starts its own Postgres and Floci on free ports and removes them
at the end. OpenTofu downloads the AWS provider for every plan: to download it only once, set
[`TF_PLUGIN_CACHE_DIR`](https://opentofu.org/docs/cli/config/config-file/#provider-plugin-cache) to an existing folder.

## Scenarios

Each folder of [`scenarios`](scenarios) is the `.towercrane` folder of a project. All of them deploy the same code,
[`scenarios/lambda`](scenarios/lambda).

| Scenario     | What it has                                      | What it checks |
| ------------ | ------------------------------------------------ | -------------- |
| `simple`     | `editScope: all`, `syncPolicy` auto               | After the first "yes", a merge is applied on its own |
| `manual`     | `editScope: all`, `syncPolicy` manual             | Every merge waits for a "yes" |
| `edit-scope` | `editScope` with files, blocks and attributes     | What is allowed is applied; the rest is blocked |
| `both`       | `editScope` and `syncPolicy` with rules           | The same resource is applied, waits or is rejected depending on what changes |
| `groups`     | Two groups in two accounts, `prod` after `sandbox` | `prod` is applied only after `sandbox` |
| `job`        | A Job that creates and destroys an Application    | Run now, destroy now and the schedule |

Each test merges changes to that code, or to the manifests, and then looks in Floci at whether the Lambda changed.
What is blocked or rejected must also leave it as it was. All of them but `job` start with a first deploy, which always
waits for a "yes".

| Scenario     | Change                                             | Result |
| ------------ | -------------------------------------------------- | ------ |
| `simple`     | An environment variable                            | Applied |
|              | Remove one function, then all the code             | Destroyed |
| `manual`     | An environment variable                            | Waits: applied with a "yes", unchanged with a "no" |
| `edit-scope` | An allowed attribute                               | Applied |
|              | Another attribute, directly or through a local     | Blocked |
|              | That attribute in a file whose rule allows it      | Applied |
| `both`       | An attribute with `apply: auto`                    | Applied |
|              | The same, with another that is manual              | Waits: the strictest rule wins |
|              | An attribute with `apply: reject`, or a new name (it replaces the function) | Rejected |
|              | The IAM role, outside the `editScope`              | Blocked |
| `groups`     | An environment variable                            | Applied in `sandbox`, then in `prod` |
|              | An attribute with `apply: reject`                  | Rejected in `sandbox`, skipped in `prod` |

The Job is run and destroyed by hand first, with a schedule that is a year apart. Then a merge changes the schedule to
every minute, and the test waits for it to run on its own. Its automatic destroy (`destroy.after`) isn't tested: the
minimum is 5 minutes.

To add one: a folder with its manifests, and a test in [`scenarios_test.go`](scenarios_test.go).

In CI they run in [`e2e.yml`](../../.github/workflows/e2e.yml), each in its own job.
