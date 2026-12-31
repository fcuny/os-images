# Setting up the blog's infrastructure

The commands that created what the blog runs on, in the order they ran in December 2026. Read them to see how things are set up. Run them again to rebuild after a loss, or to set up a copy with your own names. Nothing here is secret: private keys go straight to GitHub secrets and a password manager, never to this repository.

| What | Where |
|---|---|
| Google Cloud project | `fcuny-blog`, number `396377749638`, billing account `personal` |
| Region and zone | `us-west1`, `us-west1-a` (e2-micro free tier) |
| Website images | bucket `gs://fcuny-blog-site`, public |
| Disk uploads for imports | bucket `gs://fcuny-blog-images`, private, deleted after 7 days |
| OS images for the VM | Artifact Registry `us-west1-docker.pkg.dev/fcuny-blog/os/blog`, public |
| Network | VPC `blog`, dual-stack subnet `blog-dual`, firewall rules `blog-allow-http` (IPv6) and `blog-allow-http-ipv4` |
| VM addresses | reserved IPv4 `blog-ipv4` and IPv6 `/96` `blog-ipv6` |
| CI access | workload identity pool `github`, providers `fcuny-net`, `cheeseboard`, `cpuids` and `os-images` |
| Tailscale | device `blog`, tag `tag:blog` |
| Signing keys | site key (fcuny.net, `site-signing`); Secure Boot and PCR keys (os-images, `blog-secureboot`) |

Run everything from a shell with these set:

```sh
export PROJECT=fcuny-blog REGION=us-west1
```

## 1. The project

```sh
gcloud projects create $PROJECT --name blog
gcloud billing projects link $PROJECT --billing-account 002E51-7CE9E1-FF5AD8
gcloud services enable storage.googleapis.com iam.googleapis.com iamcredentials.googleapis.com sts.googleapis.com \
    compute.googleapis.com artifactregistry.googleapis.com --project $PROJECT
```

A new project takes a minute or two to grant its owner every permission. A command that fails with `PERMISSION_DENIED` right after this works when run again.

## 2. The network

Enabling Compute Engine makes a `default` network that lets in SSH, RDP and ICMP from anywhere. The blog doesn't use it:

```sh
gcloud compute firewall-rules delete default-allow-icmp default-allow-internal default-allow-rdp default-allow-ssh \
    --project $PROJECT --quiet
gcloud compute networks delete default --project $PROJECT --quiet
```

The blog's own network has IPv4 and IPv6. A firewall rule takes only one of them, so there are two, which let in the same: ports 80 and 443, and ICMP (protocol 58 for IPv6), which path MTU discovery needs. The reserved addresses keep the VM's addresses when it's recreated. Static IPv6 addresses were in Preview: if `addresses create` fails, `gcloud beta` has it.

```sh
gcloud compute networks create blog --project $PROJECT --subnet-mode custom
gcloud compute networks subnets create blog-dual --project $PROJECT --network blog --region $REGION \
    --stack-type IPV4_IPV6 --range 10.0.0.0/24 --ipv6-access-type EXTERNAL
gcloud compute firewall-rules create blog-allow-http --project $PROJECT --network blog --direction INGRESS \
    --allow tcp:80,tcp:443,58 --source-ranges ::/0 --target-tags blog
gcloud compute firewall-rules create blog-allow-http-ipv4 --project $PROJECT --network blog --direction INGRESS \
    --allow tcp:80,tcp:443,icmp --source-ranges 0.0.0.0/0 --target-tags blog
gcloud compute addresses create blog-ipv4 --project $PROJECT --region $REGION
gcloud compute addresses create blog-ipv6 --project $PROJECT --region $REGION --subnet blog-dual \
    --ip-version IPV6 --endpoint-type VM
```

The IPv4 address costs about $3.65 a month, and IPv6 is free. The VM started with only IPv6, in a subnet named `blog`, but readers without IPv6 couldn't reach it. Google Cloud can't add IPv4 to an IPv6-only subnet or VM, so the VM was recreated in a new subnet. The copy of the OS image in Artifact Registry is from that time: ghcr.io has no IPv6 address.

### No service account

Enabling Compute Engine also makes a default service account that can edit the whole project, and gives it to each new VM. `gce vm` starts the blog's VM without one. The first VM had it until it was removed, which needs a stop of about a minute:

```sh
gcloud compute instances stop blog --project $PROJECT --zone $REGION-a
gcloud compute instances set-service-account blog --project $PROJECT --zone $REGION-a --no-service-account --no-scopes
gcloud compute instances start blog --project $PROJECT --zone $REGION-a
gcloud projects remove-iam-policy-binding $PROJECT --role roles/editor \
    --member serviceAccount:396377749638-compute@developer.gserviceaccount.com
```

### The names

`fcuny.net` and `vm.fcuny.net` each have an A and an AAAA record in fcuny.net's DNS, on Cloudflare, for the reserved addresses (`gcloud compute addresses list --project $PROJECT`). They must stay DNS only, without Cloudflare's proxy: Let's Encrypt checks the machine itself, and TLS ends on the machine. When the addresses change, update the records before the VM boots, or Let's Encrypt's first checks fail.

## 3. Storage

The website bucket: anyone can read it, and soft delete is off, so each new `SHA256SUMS` doesn't leave a deleted copy behind.

```sh
gcloud storage buckets create gs://fcuny-blog-site --project $PROJECT --location $REGION \
    --uniform-bucket-level-access --soft-delete-duration 0s
gcloud storage buckets add-iam-policy-binding gs://fcuny-blog-site --member allUsers --role roles/storage.objectViewer
```

The bucket of Caddy's configuration. It's apart from the website's, where fcuny.net's CI can write anywhere:

```sh
gcloud storage buckets create gs://fcuny-blog-caddyfile --project $PROJECT --location $REGION \
    --uniform-bucket-level-access --soft-delete-duration 0s
gcloud storage buckets add-iam-policy-binding gs://fcuny-blog-caddyfile --member allUsers --role roles/storage.objectViewer
```

The bucket that `gce image` uploads disks to, for GCE to import. GCE keeps its own copy of an image, so uploads go after 7 days:

```sh
gcloud storage buckets create gs://fcuny-blog-images --project $PROJECT --location $REGION \
    --uniform-bucket-level-access --public-access-prevention --soft-delete-duration 0s
echo '{"rule":[{"action":{"type":"Delete"},"condition":{"age":7}}]}' > lifecycle.json
gcloud storage buckets update gs://fcuny-blog-images --lifecycle-file lifecycle.json
```

The OS images, which the VM pulls without credentials:

```sh
gcloud artifacts repositories create os --project $PROJECT --location $REGION --repository-format docker \
    --description "Blog OS images"
gcloud artifacts repositories add-iam-policy-binding os --project $PROJECT --location $REGION \
    --member allUsers --role roles/artifactregistry.reader
```

## 4. Access for CI, without keys

GitHub Actions jobs trade their OIDC token for a Google Cloud token. No service account key exists anywhere. Each provider accepts only one repository, named by its number so that a deleted and recreated repository with the same name doesn't qualify, and only in one GitHub environment. Each grant covers one bucket or one repository. Find a repository's number with `gh api repos/OWNER/NAME --jq .id`.

```sh
gcloud iam workload-identity-pools create github --project $PROJECT --location global --display-name GitHub
pool=projects/396377749638/locations/global/workloadIdentityPools/github
```

fcuny.net (`1336112762`) uploads the website, from its `site-signing` environment:

```sh
gcloud iam workload-identity-pools providers create-oidc fcuny-net --project $PROJECT --location global \
    --workload-identity-pool github --issuer-uri https://token.actions.githubusercontent.com \
    --attribute-mapping 'google.subject=assertion.sub,attribute.repository_id=assertion.repository_id' \
    --attribute-condition "assertion.repository_id == '1336112762' && assertion.environment == 'site-signing'"
gcloud storage buckets add-iam-policy-binding gs://fcuny-blog-site --role roles/storage.objectUser \
    --member "principalSet://iam.googleapis.com/$pool/attribute.repository_id/1336112762"
```

cheeseboard (`1367493770`) and cpuids (`1363435926`) upload their own images, each only to its own directory of the website bucket:

```sh
for site in cheeseboard:1367493770 cpuids:1363435926; do
    name=${site%:*} id=${site#*:}
    gcloud iam workload-identity-pools providers create-oidc "$name" --project $PROJECT --location global \
        --workload-identity-pool github --issuer-uri https://token.actions.githubusercontent.com \
        --attribute-mapping 'google.subject=assertion.sub,attribute.repository_id=assertion.repository_id' \
        --attribute-condition "assertion.repository_id == '$id' && assertion.environment == 'site-signing'"
    gcloud storage managed-folders create "gs://fcuny-blog-site/$name/"
    gcloud storage managed-folders add-iam-policy-binding "gs://fcuny-blog-site/$name/" \
        --role roles/storage.objectUser \
        --member "principalSet://iam.googleapis.com/$pool/attribute.repository_id/$id"
done
```

os-images (`1467977480`) pushes the OS image, from its `blog-secureboot` environment:

```sh
gcloud iam workload-identity-pools providers create-oidc os-images --project $PROJECT --location global \
    --workload-identity-pool github --issuer-uri https://token.actions.githubusercontent.com \
    --attribute-mapping 'google.subject=assertion.sub,attribute.repository_id=assertion.repository_id' \
    --attribute-condition "assertion.repository_id == '1467977480' && assertion.environment == 'blog-secureboot'"
gcloud artifacts repositories add-iam-policy-binding os --project $PROJECT --location $REGION \
    --role roles/artifactregistry.writer \
    --member "principalSet://iam.googleapis.com/$pool/attribute.repository_id/1467977480"
```

os-images also uploads Caddy's configuration, from its `caddyfile-signing` environment. Its attribute has another name, `caddyfile_repository_id`: with `repository_id`, each of the two environments would get the other's access too.

```sh
gcloud iam workload-identity-pools providers create-oidc caddyfile --project $PROJECT --location global \
    --workload-identity-pool github --issuer-uri https://token.actions.githubusercontent.com \
    --attribute-mapping 'google.subject=assertion.sub,attribute.caddyfile_repository_id=assertion.repository_id' \
    --attribute-condition "assertion.repository_id == '1467977480' && assertion.environment == 'caddyfile-signing'"
gcloud storage buckets add-iam-policy-binding gs://fcuny-blog-caddyfile --role roles/storage.objectUser \
    --member "principalSet://iam.googleapis.com/$pool/attribute.caddyfile_repository_id/1467977480"
```

## 5. Signing keys

Six keys, each with its private half in a GitHub environment secret and in 1Password, and its public half committed:

| Key | Signs | Secret | Public half |
|---|---|---|---|
| Site | the website images | fcuny.net `site-signing` / `SITE_SIGNING_KEY` | `images/blog/site-signing.crt` |
| cheeseboard | its images | cheeseboard `site-signing` / `SITE_SIGNING_KEY` | `images/blog/cheeseboard-signing.crt` |
| cpuids | its images | cpuids `site-signing` / `SITE_SIGNING_KEY` | `images/blog/cpuids-signing.crt` |
| caddyfile | Caddy's configuration | os-images `caddyfile-signing` / `CADDYFILE_SIGNING_KEY` | `images/blog/caddyfile-signing.crt` |
| Secure Boot | the UKI and systemd-boot | os-images `blog-secureboot` / `SECUREBOOT_KEY` | `images/blog/secureboot.crt` |
| PCR | the boot measurements that unlock `/var` | os-images `blog-secureboot` / `PCR_SIGNING_KEY` | `images/blog/pcr-signing.pem` |

Make them in an empty directory outside any repository. The firmware and systemd don't check a certificate's dates, so the certificates last 100 years:

```sh
umask 077
openssl req -new -x509 -newkey rsa:2048 -nodes -days 36500 -subj '/CN=fcuny.net site/' \
    -keyout site-signing.key -out site-signing.crt
openssl req -x509 -newkey rsa:2048 -nodes -days 36500 -subj '/CN=fcuny.net blog Secure Boot key/' \
    -keyout secureboot.key -out secureboot.crt
openssl genrsa -out pcr.key 2048 && openssl rsa -in pcr.key -pubout -out pcr-signing.pem
```

The environments. `site-signing` takes no reviewer, so a post goes out without an approval. `blog-secureboot` waits for one before each OS build. Both accept only `main`:

```sh
gh api -X PUT repos/fcuny/fcuny.net/environments/site-signing \
    -F 'deployment_branch_policy[protected_branches]=false' -F 'deployment_branch_policy[custom_branch_policies]=true'
gh api -X POST repos/fcuny/fcuny.net/environments/site-signing/deployment-branch-policies -f name=main
gh secret set SITE_SIGNING_KEY --repo fcuny/fcuny.net --env site-signing < site-signing.key

gh api -X PUT repos/fcuny/os-images/environments/blog-secureboot --input - <<EOF
{"reviewers":[{"type":"User","id":$(gh api user -q .id)}],"prevent_self_review":false,"deployment_branch_policy":{"protected_branches":false,"custom_branch_policies":true}}
EOF
gh api -X POST repos/fcuny/os-images/environments/blog-secureboot/deployment-branch-policies -f name=main -f type=branch
gh secret set SECUREBOOT_KEY --repo fcuny/os-images --env blog-secureboot < secureboot.key
gh secret set PCR_SIGNING_KEY --repo fcuny/os-images --env blog-secureboot < pcr.key
```

The key and the environment of each static site with its own images:

```sh
for name in cheeseboard cpuids; do
    openssl req -new -x509 -newkey rsa:2048 -nodes -days 36500 -subj "/CN=fcuny.net $name/" \
        -keyout "$name-signing.key" -out "$name-signing.crt"
    gh api -X PUT "repos/fcuny/$name/environments/site-signing" \
        -F 'deployment_branch_policy[protected_branches]=false' -F 'deployment_branch_policy[custom_branch_policies]=true'
    gh api -X POST "repos/fcuny/$name/environments/site-signing/deployment-branch-policies" -f name=main
    gh secret set SITE_SIGNING_KEY --repo "fcuny/$name" --env site-signing < "$name-signing.key"
    op document create "$name-signing.key" --title "fcuny.net $name signing key" --vault Private --tags blog
done
```

The key and the environment of Caddy's configuration, which waits for an approval, like an OS build:

```sh
openssl req -new -x509 -newkey rsa:2048 -nodes -days 36500 -subj '/CN=fcuny.net caddyfile/' \
    -keyout caddyfile-signing.key -out caddyfile-signing.crt
gh api -X PUT repos/fcuny/os-images/environments/caddyfile-signing --input - <<EOF
{"reviewers":[{"type":"User","id":$(gh api user -q .id)}],"prevent_self_review":false,"deployment_branch_policy":{"protected_branches":false,"custom_branch_policies":true}}
EOF
gh api -X POST repos/fcuny/os-images/environments/caddyfile-signing/deployment-branch-policies -f name=main -f type=branch
gh secret set CADDYFILE_SIGNING_KEY --repo fcuny/os-images --env caddyfile-signing < caddyfile-signing.key
op document create caddyfile-signing.key --title "fcuny.net caddyfile signing key" --vault Private --tags blog
```

Keep the private keys in 1Password, check that the copy there matches, and delete the files:

```sh
op document create site-signing.key --title "fcuny.net site signing key" --vault Private --tags blog
op document create secureboot.key --title "fcuny.net blog Secure Boot key" --vault Private --tags blog
op document create pcr.key --title "fcuny.net blog PCR signing key" --vault Private --tags blog
[ "$(op document get 'fcuny.net site signing key' | openssl pkey -pubout | shasum -a 256)" = \
  "$(openssl x509 -in site-signing.crt -noout -pubkey | shasum -a 256)" ] && echo match
for name in cheeseboard cpuids caddyfile; do
    [ "$(op document get "fcuny.net $name signing key" | openssl pkey -pubout | shasum -a 256)" = \
      "$(openssl x509 -in "$name-signing.crt" -noout -pubkey | shasum -a 256)" ] && echo "$name match"
done
rm site-signing.key secureboot.key pcr.key cheeseboard-signing.key cpuids-signing.key caddyfile-signing.key
```

Commit the public halves to `images/blog`. Never make a new certificate for an existing key: its serial number and fingerprint change, and what trusts the old one refuses it. Changing a key means a new OS image, and for the Secure Boot key a new GCE image too, since the firmware's keys come from the image.

## 6. The first run

1. Publish the blog: `gh workflow run bootc-sealed-image.yml -f version=M`, and approve the build in `blog-secureboot`. It pushes to ghcr.io and Artifact Registry, and keeps the installed disk as the `blog-M-amd64` artifact for 7 days.
2. Push to fcuny.net's `main`: its deploy workflow uploads the first website image.
3. Make the VM, as in [Run it on GCE](README.md#run-it-on-gce): `go tool gce image M`, then `go tool gce vm M`.

## 7. The agent's tailnet

The agent answers questions about the machine over Tailscale ([README.md](README.md#looking-into-the-machine)). In the [policy of the tailnet](https://login.tailscale.com/admin/acls/file), **before** the machine joins:

```jsonc
{
	"tagOwners": {"tag:blog": ["autogroup:admin"]},
	"grants": [
		// People's own devices reach everything. A new tailnet has "*" as the source here, which
		// includes the blog's machine: it could connect to all your devices.
		{"src": ["autogroup:member"], "dst": ["*"], "ip": ["*"]},
		// Who can ask the agent. Without this, it answers nobody.
		{"src": ["autogroup:admin"], "dst": ["tag:blog"], "ip": ["tcp:80"],
		 "app": {"fcuny.net/cap/blog-agent": [{}]}},
	],
}
```

This is only a part of a policy: keep the rest of yours. With `autogroup:member`, other devices that have a tag lose the access that `*` gave them, so give those their own grant. An older policy can have `acls` instead of the first grant. The same `*` is there.

Then let the machine join. This prints the link, which the agent logs once:

```sh
gcloud compute instances get-serial-port-output blog --project $PROJECT --zone us-west1-a 2>/dev/null |
    grep -aoE 'https://login\.tailscale\.com/a/[A-Za-z0-9]+' | tail -1
```

Open it, log in, and check that the device `blog` has `tag:blog` on the [Machines page](https://login.tailscale.com/admin/machines). Its login doesn't expire, because it has a tag. The agent keeps its identity in `/var`, so a recreated machine has to join again: remove the old device first, or the new one is called `blog-1`, and the agent only answers to `blog`, its full name and its addresses.

## Checking it

```sh
gcloud compute networks subnets describe blog-dual --project $PROJECT --region $REGION --format='value(stackType,ipv6AccessType)'
gcloud compute addresses list --project $PROJECT --format='value(name,address,prefixLength,status)'
gcloud iam workload-identity-pools providers list --project $PROJECT --location global \
    --workload-identity-pool github --format='value(name.basename(),attributeCondition)'
gcloud storage buckets get-iam-policy gs://fcuny-blog-site --format=json
gcloud artifacts repositories get-iam-policy os --project $PROJECT --location $REGION --format=json
curl -fsS https://storage.googleapis.com/fcuny-blog-site/SHA256SUMS
```
