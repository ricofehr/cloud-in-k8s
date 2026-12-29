# cloud-in-k8s

A private cloud that speaks the **Google Cloud API** on top of a Kubernetes cluster. Point
`gcloud` or the Terraform Google provider at it with endpoint overrides and they work
unmodified; behind the API, resources become Kubernetes objects.

**Status: foundation, resource hierarchy, networking, disks, instances, Cloud SQL and workforce
identity federation.** An organization with nested folders, projects, IAM inherited down that tree, authentication of service accounts and of people federated from an OpenID Connect
identity provider, VPC networks, firewall rules, Cloud NAT, external addresses, private services
access, public images,
persistent disks, virtual machine instances and Cloud SQL (PostgreSQL, on a private address) are
implemented. Browser sign-in for people
(`gcloud auth login --login-config`) is next. Cloud Run, Pub/Sub, load balancers and
Certificate Manager are on the [roadmap](#roadmap).

Not affiliated with or endorsed by Google. Google Cloud, GCP and Compute Engine are trademarks
of Google LLC; they are named here only to say which API the platform is compatible with.

## How it works

```
 gcloud / terraform-provider-google          (endpoint overrides)
              |  REST, Google paths and JSON shapes
              v
 +--------------------------------------------------+
 | gateway        /token, /sts/v1/token             |
 |                /iam/v1/...                       |
 |                /cloudresourcemanager/v1/...      |
 |                /compute/v1/...                   |
 |                /servicenetworking/v1/...         |
 |                /sql/v1beta4/...                  |
 |  authenticate -> authorize (IAM) -> use case     |
 +--------------------------------------------------+
              |  custom resources (the only datastore)
              v
 +--------------------------------------------------+
 | controller     Project -> namespace cloud-<id>     |
 |                         + initial IAM policy     |
 |                networks, subnetworks, firewall   |
 |                rules, routers -> Kube-OVN        |
 |                images, disks -> CDI volumes      |
 |                SQL instances -> CloudNativePG    |
 +--------------------------------------------------+
```

- One binary, four commands: `gateway`, `controller`, `bootstrap`, `sql-proxy`.
- State lives in custom resources of group `cloudk8s.dev` (`Project`, `IAMServiceAccount`,
  `IAMServiceAccountKey`, `IAMPolicy`, `IAMWorkforcePool`, `IAMWorkforcePoolProvider`,
  `ComputeNetwork`, `ComputeSubnetwork`, `ComputeFirewall`, `ComputeRouter`, `ComputeDisk`,
  `ComputeInstance`). No database.
- A Google project is a Kubernetes namespace.
- A VPC network is a Kube-OVN VPC, next to the cluster's own pod network. This part is optional:
  it needs Kube-OVN and Multus on the cluster and is off by default.
- A disk is a volume filled by CDI, blank or copied from a public image that the platform
  downloaded and verified beforehand. This part is optional too: it needs CDI on the cluster and
  is off by default.
- Callers authenticate with ordinary service account key files whose `token_uri` points at
  the platform, or, for people, by exchanging an ID token of their organisation's OpenID Connect
  identity provider through a workforce pool, as with Google's Workforce Identity Federation.
  See [docs/authentication.md](docs/authentication.md).

Supported APIs and their differences from Google Cloud:
[IAM](docs/services/iam.md), [Security Token Service](docs/services/sts.md),
[Resource Manager](docs/services/resource-manager.md),
[Compute Engine networking](docs/services/compute-networking.md),
[Compute Engine images and disks](docs/services/compute-disks.md),
[Cloud SQL](docs/services/cloud-sql.md). How the platform is designed
and how the code implements it: [DEEP.md](DEEP.md).

## Quick start on kind

```sh
docker build -t cloud-in-k8s:dev .
kind create cluster
kind load docker-image cloud-in-k8s:dev

helm install cloud-in-k8s deploy/chart/cloud-in-k8s \
  --namespace cloud-in-k8s --create-namespace \
  --set image.repository=cloud-in-k8s --set image.tag=dev --set image.pullPolicy=Never \
  --set gateway.externalURL=http://127.0.0.1:8080 \
  --wait

kubectl -n cloud-in-k8s get secret cloud-in-k8s-admin-key \
  -o jsonpath='{.data.key\.json}' | base64 --decode > admin.json
kubectl -n cloud-in-k8s port-forward service/cloud-in-k8s-gateway 8080:80 &
```

For a real cluster, see [docs/install.md](docs/install.md): the chart is published as an OCI
artifact for every commit of the default branch whose pipeline completed, and a chart version
runs the image built from the same commit.

## Provision services with gcloud

Every block below runs as written against the quick start above; replace the URL with your
gateway's. These are the commands the end-to-end suite runs with the real `gcloud`, see
[`test/e2e/run.sh`](test/e2e/run.sh). What each service supports and how it differs from Google
Cloud is in [docs/services](docs/services); every REST method is listed in [DEEP.md](DEEP.md).

### Configure gcloud

`gcloud` gets a configuration of its own, so your Google accounts are left alone, and one
endpoint override per service:

```sh
export CLOUDSDK_CONFIG="$PWD/.gcloud"
export CLOUDSDK_API_ENDPOINT_OVERRIDES_CLOUDRESOURCEMANAGER=http://127.0.0.1:8080/cloudresourcemanager/
export CLOUDSDK_API_ENDPOINT_OVERRIDES_IAM=http://127.0.0.1:8080/iam/
export CLOUDSDK_API_ENDPOINT_OVERRIDES_COMPUTE=http://127.0.0.1:8080/compute/v1/
# gcloud adds sql/v1beta4/ to this one itself: it is the gateway root.
export CLOUDSDK_API_ENDPOINT_OVERRIDES_SQL=http://127.0.0.1:8080/

gcloud auth activate-service-account --key-file=admin.json
```

### Projects (Resource Manager)

```sh
gcloud projects create demo-project --name="Demo" --labels=env=dev --no-enable-cloud-apis
gcloud projects describe demo-project
gcloud projects list
```

`--no-enable-cloud-apis` is required: the Service Usage API it would otherwise call is not part
of the platform.

### Organization and folders (Resource Manager)

The installation has one organization, `0` unless the chart values say otherwise. Folders nest
below it, projects go in folders, and a role bound on the organization or on a folder holds in
everything below it:

```sh
gcloud organizations list
gcloud resource-manager folders create --display-name=engineering --organization=0
gcloud resource-manager folders list --organization=0
ENG=$(gcloud resource-manager folders list --organization=0 \
  --filter=displayName=engineering --format='value(name.basename())')
gcloud resource-manager folders create --display-name=platform --folder="$ENG"

gcloud projects create team-project --folder="$ENG" --no-enable-cloud-apis
gcloud projects get-ancestors team-project
gcloud beta projects move team-project --organization=0   # needs the beta component
```

`gcloud resource-manager folders add-iam-policy-binding` and `gcloud organizations
add-iam-policy-binding` grant a role on a folder or on the organization, as
`gcloud projects add-iam-policy-binding` does on a project.

### Service accounts, keys and roles (IAM)

```sh
gcloud iam service-accounts create builder --project=demo-project --display-name="Builder"
gcloud projects add-iam-policy-binding demo-project --role=roles/owner --condition=None \
  --member=serviceAccount:builder@demo-project.iam.gserviceaccount.com
gcloud iam service-accounts keys create builder.json \
  --iam-account=builder@demo-project.iam.gserviceaccount.com
gcloud iam service-accounts list --project=demo-project
gcloud iam service-accounts keys list --iam-account=builder@demo-project.iam.gserviceaccount.com
gcloud iam roles describe roles/compute.networkAdmin

# From here on, work as the project's own account rather than as the platform administrator.
gcloud auth activate-service-account --key-file=builder.json
```

### People: workforce identity federation (IAM, Security Token Service)

People sign in as themselves with an ID token of their organisation's OpenID Connect identity
provider, exchanged through a workforce pool. Here the suite's test identity provider
(`test/e2e/issuer`, run with Go from this repository) stands in for the real one; on a real
installation, declare the pool in the chart values instead ([install](docs/install.md#workforce-identity-federation)).

```sh
# A test identity provider: a signing key, its key set, and an ID token for bob, of group dev.
go run ./test/e2e/issuer key "$PWD/issuer.pem"
go run ./test/e2e/issuer jwks "$PWD/issuer.pem" > jwks.json
go run ./test/e2e/issuer token -key="$PWD/issuer.pem" -issuer=https://idp.example.com/realms/cloud \
  -audience=cloud-portal -subject=bob -groups=dev > partners-bob.jwt

# As the platform administrator: a pool, its provider with the keys inline, and a binding of
# the pool's group dev in the project.
gcloud auth activate-service-account --key-file=admin.json
gcloud iam workforce-pools create partners --location=global --organization=0 \
  --display-name="Partners" --session-duration=3600s
gcloud iam workforce-pools providers create-oidc corp-idp --workforce-pool=partners --location=global \
  --issuer-uri=https://idp.example.com/realms/cloud --client-id=cloud-portal \
  --attribute-mapping=google.subject=assertion.sub,google.groups=assertion.groups \
  --jwk-json-path=jwks.json \
  --web-sso-response-type=id-token --web-sso-assertion-claims-behavior=only-id-token-claims
gcloud projects add-iam-policy-binding demo-project --role=roles/viewer --condition=None \
  --member=principalSet://iam.googleapis.com/locations/global/workforcePools/partners/group/dev

# As bob: a credential configuration whose token addresses are the platform's, then a sign-in.
gcloud iam workforce-pools create-cred-config locations/global/workforcePools/partners/providers/corp-idp \
  --subject-token-type=urn:ietf:params:oauth:token-type:id_token \
  --credential-source-file="$PWD/partners-bob.jwt" \
  --workforce-pool-user-project=demo-project --output-file=partners-bob.json.google
jq --arg token_url http://127.0.0.1:8080/sts/v1/token --arg token_info_url http://127.0.0.1:8080/sts/v1/introspect \
  '.token_url = $token_url | .token_info_url = $token_info_url' partners-bob.json.google > partners-bob.json
gcloud auth login --cred-file=partners-bob.json
gcloud projects list

gcloud auth activate-service-account --key-file=builder.json
```

Browser sign-in (`gcloud auth login --login-config`) is not implemented yet.

### Regions and zones (Compute Engine)

```sh
gcloud compute regions list --project=demo-project
gcloud compute zones list --project=demo-project
```

### VPC networks and subnetworks (Compute Engine)

Networking needs the [network backend](docs/install.md#network-backend); without it these
commands answer that it is not supported.

```sh
gcloud compute networks create demo-net --project=demo-project --subnet-mode=custom
gcloud compute networks subnets create demo-sub --project=demo-project --region=us-central1 \
  --network=demo-net --range=10.10.0.0/24
gcloud compute networks subnets create demo-sub-b --project=demo-project --region=us-central1 \
  --network=demo-net --range=10.10.1.0/24
gcloud compute networks list --project=demo-project
gcloud compute networks subnets list --project=demo-project --network=demo-net
gcloud compute networks subnets describe demo-sub --project=demo-project --region=us-central1

# An auto mode network gets one subnetwork per region by itself.
gcloud compute networks create demo-auto --project=demo-project
```

### Firewall rules (Compute Engine)

```sh
gcloud compute firewall-rules create allow-ssh --project=demo-project --network=demo-net \
  --allow=tcp:22 --source-ranges=10.10.0.0/24
gcloud compute firewall-rules create deny-web --project=demo-project --network=demo-net \
  --action=deny --rules=tcp:80,tcp:8080-8090 --priority=900 --source-tags=batch --target-tags=web
gcloud compute firewall-rules update allow-ssh --project=demo-project --source-ranges=10.20.0.0/24
gcloud compute firewall-rules describe allow-ssh --project=demo-project
gcloud compute firewall-rules list --project=demo-project
```

### Cloud Router and Cloud NAT (Compute Engine)

```sh
gcloud compute routers create demo-router --project=demo-project --region=us-central1 --network=demo-net
gcloud compute routers nats create demo-nat --project=demo-project --region=us-central1 \
  --router=demo-router --auto-allocate-nat-external-ips --nat-all-subnet-ip-ranges
gcloud compute routers nats describe demo-nat --project=demo-project --region=us-central1 --router=demo-router
gcloud compute routers nats update demo-nat --project=demo-project --region=us-central1 \
  --router=demo-router --nat-custom-subnet-ip-ranges=demo-sub
# The address outbound connections leave from.
gcloud compute routers get-status demo-router --project=demo-project --region=us-central1
```

### Static external addresses (Compute Engine)

Addresses come from the installation's external network, the one Cloud NAT uses.

```sh
gcloud compute addresses create demo-ip --project=demo-project --region=us-central1
gcloud compute addresses describe demo-ip --project=demo-project --region=us-central1 --format='value(address,status)'
gcloud compute addresses list --project=demo-project
```

### Images, machine types and disks (Compute Engine)

These need the compute backend (`computeBackend.enabled=true` and CDI on the cluster, see
[docs/install.md](docs/install.md)). Public images live in image projects, as at Google, and
anyone authenticated can read them. `--no-standard-images` keeps `gcloud` from also asking for
Google's other public image projects, which the installation does not have.

```sh
gcloud compute images list --project=debian-cloud --no-standard-images
gcloud compute images describe-from-family debian-12 --project=debian-cloud
gcloud compute machine-types list --project=demo-project --zones=us-central1-a
gcloud compute disk-types list --project=demo-project --zones=us-central1-a

# A blank disk, then one holding the newest image of a family.
gcloud compute disks create demo-data --project=demo-project --zone=us-central1-a --size=10GB --labels=env=demo
gcloud compute disks create demo-boot --project=demo-project --zone=us-central1-a \
  --image-family=debian-12 --image-project=debian-cloud
gcloud compute disks describe demo-boot --project=demo-project --zone=us-central1-a
gcloud compute disks add-labels demo-data --project=demo-project --zone=us-central1-a --labels=team=storage
gcloud compute disks list --project=demo-project

# A disk grows, never shrinks, and only when its disk type is declared expandable.
gcloud compute disks resize demo-data --project=demo-project --zone=us-central1-a --size=20GB
```

### Instances (Compute Engine)

Instances need both backends and KubeVirt on the cluster (see [docs/install.md](docs/install.md)).
An instance boots from a public image, on a subnetwork of its project, and is configured by
cloud-init from its metadata: `ssh-keys`, `startup-script` and `user-data`.

```sh
gcloud compute instances create demo-vm --project=demo-project --zone=us-central1-a \
  --machine-type=e2-small --subnet=demo-sub \
  --image-family=debian-12 --image-project=debian-cloud \
  --tags=web --metadata=startup-script='echo started > /dev/console'
gcloud compute instances describe demo-vm --project=demo-project --zone=us-central1-a
gcloud compute instances list --project=demo-project
gcloud compute instances get-serial-port-output demo-vm --project=demo-project --zone=us-central1-a

# Firewall rules name network tags; a change of tags reaches the running instance.
gcloud compute instances add-tags demo-vm --project=demo-project --zone=us-central1-a --tags=db
gcloud compute instances add-metadata demo-vm --project=demo-project --zone=us-central1-a --metadata=team=compute

# A disk is attached and detached while the instance runs.
gcloud compute instances attach-disk demo-vm --project=demo-project --zone=us-central1-a --disk=demo-data
gcloud compute instances detach-disk demo-vm --project=demo-project --zone=us-central1-a --disk=demo-data

# A stopped instance keeps its disks and its internal address; an ephemeral external one is
# let go, and another taken at the next start.
gcloud compute instances stop demo-vm --project=demo-project --zone=us-central1-a
gcloud compute instances start demo-vm --project=demo-project --zone=us-central1-a
gcloud compute instances reset demo-vm --project=demo-project --zone=us-central1-a

# The external address: ephemeral by default, static instead, or none with --no-address.
gcloud compute instances delete-access-config demo-vm --project=demo-project --zone=us-central1-a
gcloud compute instances add-access-config demo-vm --project=demo-project --zone=us-central1-a \
  --address="$(gcloud compute addresses describe demo-ip --project=demo-project --region=us-central1 --format='value(address)')"
```

What the firewall rules of its network let in reaches an instance on its external address, and
its connections leave from it. See [docs/services/compute-instances.md](docs/services/compute-instances.md).

### Cloud SQL

Cloud SQL needs the [SQL backend](docs/install.md#sql-backend) and CloudNativePG on the cluster;
an instance with a private address also needs the network backend and a private services
connection of its network (see [docs/services/service-networking.md](docs/services/service-networking.md)).

```sh
gcloud sql instances create demo-db --project=demo-project --region=us-central1 \
  --database-version=POSTGRES_17 --tier=db-f1-micro --network=demo-net --no-assign-ip
gcloud sql databases create app --instance=demo-db --project=demo-project
gcloud sql users create app-user --instance=demo-db --project=demo-project --password='s3cret-passw0rd'
gcloud sql instances describe demo-db --project=demo-project \
  --format='value(ipAddresses[0].ipAddress, serverCaCert.cert)'
```

Workloads of the network connect to that address, port 5432, with `sslmode=verify-ca` and the
instance's `serverCaCert` as the root certificate. See [docs/services/cloud-sql.md](docs/services/cloud-sql.md).

### Clean up

Resources are deleted before what they depend on. A command may name several resources:
`gcloud` then sends one batch request.

```sh
# Deleting an instance deletes the boot disk created with it.
gcloud compute instances delete demo-vm --project=demo-project --zone=us-central1-a
gcloud compute disks delete demo-data demo-boot --project=demo-project --zone=us-central1-a
gcloud compute addresses delete demo-ip --project=demo-project --region=us-central1
gcloud compute routers nats delete demo-nat --project=demo-project --region=us-central1 --router=demo-router
gcloud compute routers delete demo-router --project=demo-project --region=us-central1
gcloud compute firewall-rules delete allow-ssh deny-web --project=demo-project
gcloud compute networks subnets delete demo-sub demo-sub-b --project=demo-project --region=us-central1
gcloud compute networks delete demo-net demo-auto --project=demo-project

gcloud auth activate-service-account --key-file=admin.json
gcloud iam workforce-pools delete partners --location=global
gcloud projects delete demo-project team-project
PLATFORM=$(gcloud resource-manager folders list --folder="$ENG" --format='value(name.basename())')
gcloud resource-manager folders delete "$PLATFORM"
gcloud resource-manager folders delete "$ENG"
```

## Use it with Terraform

```hcl
provider "google" {
  credentials = file("builder.json")
  project     = "demo-project"
  region      = "us-central1"

  # Provider 7.x sends service account calls through the "beta" setting: set both.
  iam_custom_endpoint                = "http://127.0.0.1:8080/iam/v1/"
  iam_beta_custom_endpoint           = "http://127.0.0.1:8080/iam/v1/"
  resource_manager_custom_endpoint   = "http://127.0.0.1:8080/cloudresourcemanager/v1/"
  compute_custom_endpoint            = "http://127.0.0.1:8080/compute/v1/"
  service_networking_custom_endpoint = "http://127.0.0.1:8080/servicenetworking/v1/"
  sql_custom_endpoint                = "http://127.0.0.1:8080/sql/v1beta4/"
}

resource "google_service_account" "app" {
  account_id = "my-app"
}

resource "google_project_iam_member" "app_viewer" {
  project = "demo-project"
  role    = "roles/viewer"
  member  = google_service_account.app.member
}

resource "google_compute_network" "main" {
  name                    = "tf-net"
  auto_create_subnetworks = false
}

resource "google_compute_subnetwork" "main" {
  name          = "tf-sub"
  network       = google_compute_network.main.id
  ip_cidr_range = "10.30.0.0/24"
}

resource "google_compute_firewall" "allow_web" {
  name          = "tf-allow-web"
  network       = google_compute_network.main.name
  source_ranges = ["10.30.0.0/24"]

  allow {
    protocol = "tcp"
    ports    = ["443"]
  }
}

data "google_compute_image" "debian" {
  family  = "debian-12"
  project = "debian-cloud"
}

resource "google_compute_disk" "boot" {
  name  = "tf-boot"
  zone  = "us-central1-a"
  image = data.google_compute_image.debian.self_link
  size  = 10

  labels = {
    managed_by = "terraform"
  }
}

resource "google_compute_instance" "vm" {
  name         = "tf-vm"
  zone         = "us-central1-a"
  machine_type = "e2-small"
  tags         = ["web"]

  metadata = {
    startup-script = "echo started > /dev/console"
  }

  boot_disk {
    initialize_params {
      image = data.google_compute_image.debian.self_link
    }
  }

  network_interface {
    subnetwork = google_compute_subnetwork.main.id

    access_config {
      nat_ip = google_compute_address.vm.address
    }
  }
}

resource "google_compute_address" "vm" {
  name   = "tf-vm-ip"
  region = "us-central1"
}
```

Folders and the organization policy are the platform administrator's: give them a provider of
their own, with the v3 endpoint, which serves folders:

```hcl
provider "google" {
  alias       = "admin"
  credentials = file("admin.json")

  resource_manager_custom_endpoint    = "http://127.0.0.1:8080/cloudresourcemanager/v1/"
  resource_manager_v3_custom_endpoint = "http://127.0.0.1:8080/cloudresourcemanager/v3/"
}

resource "google_folder" "team" {
  provider            = google.admin
  display_name        = "team"
  parent              = "organizations/0"
  deletion_protection = false
}

resource "google_folder_iam_member" "app_viewer" {
  provider = google.admin
  folder   = google_folder.team.name
  role     = "roles/resourcemanager.folderViewer"
  member   = google_service_account.app.member
}

resource "google_organization_iam_member" "app_org_viewer" {
  provider = google.admin
  org_id   = "0"
  role     = "roles/resourcemanager.organizationViewer"
  member   = google_service_account.app.member
}
```

The suite's own configuration, with a router and Cloud NAT, a disk attached to an instance, and
nested folders, is in [`test/e2e/terraform`](test/e2e/terraform).

## Explore the API

The gateway describes itself, without a credential:

- `GET /openapi.json` is an OpenAPI 3 document listing every method of every service, with the
  IAM permission each requires.
- `GET /swagger` renders it with Swagger UI. The page loads Swagger UI from a public CDN, so the
  browser needs internet access; the document itself does not.

```sh
curl --silent http://127.0.0.1:8080/openapi.json | jq --raw-output '.paths | keys[]'
```

## Development

Requirements: Go, `golangci-lint`, Helm, `kubeconform`; for the end-to-end suite also
`gcloud`, Terraform (or OpenTofu with `TF_BIN=tofu`) and `jq`.

```sh
make tools        # code generators and the test API server binaries
make lint         # go vet + golangci-lint, including the layering rules
make test         # unit and integration tests against a local test API server
make chart-lint   # helm lint + schema validation of the rendered manifests
make e2e-local    # real gcloud and Terraform against an in-process gateway and simulated
                  # network and compute backends and KubeVirt, no cluster needed
make e2e-network  # packet-level checks with probe pods; needs a cluster with Kube-OVN and Multus
make e2e-storage  # content checks of images and disks; needs a cluster with CDI
make e2e-instances  # checks of a booted guest; needs a cluster with all of the above and KubeVirt
make e2e-sql  # a private Cloud SQL instance reached by a client pod; needs a cluster with Kube-OVN, Multus and CloudNativePG
make generate     # after changing the custom resource types
```

The code follows Clean Architecture, and the linter enforces the direction of dependencies:

```
internal/domain/          the model: no dependency outside the standard library
internal/application/     use cases and the ports they need
internal/infrastructure/  adapters: HTTP API, Kubernetes stores and controllers, tokens
internal/wiring/          the composition root
```

Adding a Google service means: its model in `domain`, its use cases in `application`, one
handler package in `infrastructure/httpapi`, its resources and reconciler in
`infrastructure/kube`, and one line in `wiring`.

### Agent tooling

Changes are made the agent-driven, spec-driven way, with
[OpenSpec](https://github.com/Fission-AI/OpenSpec). It works the same in Claude Code, opencode and
Antigravity (`agy`), with no configuration needed in your home directory:

| Path | Contents |
|---|---|
| `CLAUDE.md`, `AGENTS.md` | Rules for every coding agent (workflow, dev rules, style, no personal data). |
| `.agents/` | Skills shared by every harness (`new-task`, `post-impl-check`, `push-pr`, `openspec-*`), and the agents and rules for `agy`. |
| `.claude/` | Claude Code agents, settings, helper scripts, and links to the shared skills. |
| `.opencode/` | The agents for opencode. |
| `.github/dependabot.yml` | Weekly updates of Go modules, GitHub Actions, the Go build image and chart dependencies. |

Start a task with `/new-task <what you want>` (Claude Code) or by asking the agent to run the
`new-task` skill. Prerequisites: `git`, `gh` (authenticated), and the `openspec` CLI. The
`openspec-archive` workflow archives a merged change by itself; it needs the
`OPENSPEC_ARCHIVE_TOKEN` repository secret.

## Releases

Every merged pull request whose title is `feat` (minor), `fix` (patch) or `<type>!` (breaking) is
tagged `vX.Y.Z` on its merge commit and released by `.github/workflows/release.yml`, from the
one-line bullets it adds to `CHANGELOG/unreleased.md` (the `release-notes` check fails such a PR
without them). The notes then move to `CHANGELOG/CHANGELOG-X.Y.md`. The PR title's type picks the
bump; any other type (`chore`, `ci`, `docs`, …) cuts no release. The history is backfilled from
`v0.1.0`. The project is pre-1.0: the major version stays 0, so avoid `!` titles until it is
declared stable.

## Roadmap

| Service | Backing |
|---|---|
| Cloud Run | Deployment, Service and HTTPRoute |
| Pub/Sub | NATS JetStream |
| Load balancers and Certificate Manager | `LoadBalancer` Services and Gateway API; cert-manager |
| Private Service Connect | forwarding rules to service attachments, after load balancers |

Changes are specified with [OpenSpec](https://github.com/Fission-AI/OpenSpec) under
[`openspec/`](openspec/).

## License

[MIT](LICENSE).
