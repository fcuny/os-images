# Setting up Renovate

The **renovate** workflow (`workflows/renovate.yml`) runs every Saturday, with a token of a GitHub App that only this repository uses. Do this once.

**1. Make the app.** [This link](https://github.com/settings/apps/new?name=fcuny-renovate&url=https://github.com/fcuny/os-images&public=false&webhook_active=false&checks=read&contents=write&issues=write&pull_requests=write&statuses=write&vulnerability_alerts=read&workflows=write) fills in the form. Before you create it, check that it's private, has no webhook, and has these repository permissions:

| Permission | Access | For |
| --- | --- | --- |
| Checks | read | the state of the tests |
| Commit statuses | read and write | the wait for a new release to age |
| Contents | read and write | the branches |
| Dependabot alerts | read | the known vulnerabilities |
| Issues | read and write | the dashboard |
| Pull requests | read and write | the updates |
| Workflows | read and write | the versions in the workflows |

Then, on the app's page, note its client ID, generate a private key, and install the app on this repository only.

**2. Make the environment.** Only `main` can use it. It has no reviewer, since the workflow runs by itself:

```sh
gh api -X PUT repos/fcuny/os-images/environments/renovate --input - <<JSON
{"deployment_branch_policy":{"protected_branches":false,"custom_branch_policies":true}}
JSON
gh api -X POST repos/fcuny/os-images/environments/renovate/deployment-branch-policies -f name=main -f type=branch
gh variable set RENOVATE_CLIENT_ID --repo fcuny/os-images --env renovate --body CLIENT_ID
gh secret set RENOVATE_PRIVATE_KEY --repo fcuny/os-images --env renovate < KEY.pem
```

Delete `KEY.pem` afterwards. If the key is lost, make another one on the app's page.

**3. Try it.** The first run only logs what it would do:

```sh
gh workflow run renovate.yml --repo fcuny/os-images -f dry_run=true
gh workflow run renovate.yml --repo fcuny/os-images
```

The app can write to every branch, `main` included, unless a branch rule stops it.

GitHub turns the schedule off after 60 days without activity in the repository. Turn it on again in the Actions tab.
