terraform {
  required_version = ">= 1.6"
  required_providers {
    google = {
      source  = "hashicorp/google"
      version = "~> 7.0"
    }
  }
}

variable "gateway_url" {
  description = "Base URL of the cloud-in-k8s gateway, without trailing slash."
  type        = string
}

variable "credentials_file" {
  description = "Key file of a service account that owns the project."
  type        = string
}

variable "admin_credentials_file" {
  description = "Key file of a platform administrator, who manages the folders and the organization policy."
  type        = string
}

variable "organization" {
  description = "Organization id of the installation."
  type        = string
  default     = "0"
}

variable "project" {
  description = "Project to create the resources in."
  type        = string
}

variable "region" {
  description = "Region of the installation to create regional resources in."
  type        = string
  default     = "us-central1"
}

variable "network_backend" {
  description = "Whether the installation has a network backend. Without one, no networking resource is created."
  type        = bool
  default     = false
}

variable "compute_backend" {
  description = "Whether the installation has a compute backend. Without one, no disk is created."
  type        = bool
  default     = false
}

variable "sql_backend" {
  description = "Whether the installation has the SQL backend. Without one, no Cloud SQL resource is created."
  type        = bool
  default     = false
}

variable "sql_tier" {
  description = "Tier of the Cloud SQL instance. Changing it updates the instance in place."
  type        = string
  default     = "db-f1-micro"
}

variable "sql_disk_size" {
  description = "Size in GB of the data disk of the Cloud SQL instance. It can only grow, in place."
  type        = number
  default     = 10
}

variable "sql_availability_type" {
  description = "Availability type of the Cloud SQL instance. Changing it updates the instance in place."
  type        = string
  default     = "ZONAL"
}

variable "sql_activation_policy" {
  description = "Activation policy of the Cloud SQL instance. NEVER stops it."
  type        = string
  default     = "ALWAYS"
}

variable "sql_max_connections" {
  description = "Value of the max_connections database flag of the Cloud SQL instance, none when empty."
  type        = string
  default     = ""
}

variable "sql_backups" {
  description = "Whether the Cloud SQL instance is backed up daily and keeps its transaction log."
  type        = bool
  default     = false
}

variable "zone" {
  description = "Zone of the installation to create zonal resources in."
  type        = string
  default     = "us-central1-a"
}

variable "image_project" {
  description = "Image project to create the boot disk from."
  type        = string
  default     = "debian-cloud"
}

variable "image_family" {
  description = "Image family of that project to create the boot disk from."
  type        = string
  default     = "debian-12"
}

variable "disk_type" {
  description = "Type of the boot disk."
  type        = string
  default     = "pd-standard"
}

variable "disk_size" {
  description = "Size of the boot disk in GB. Raising it grows the disk in place."
  type        = number
  default     = 10
}

variable "disk_tier" {
  description = "Value of the tier label of the boot disk. Changing it relabels the disk in place."
  type        = string
  default     = "bronze"
}

variable "machine_type" {
  description = "Machine type of the instance, created when the installation has both backends."
  type        = string
  default     = "e2-micro"
}

variable "instance_tag" {
  description = "Network tag, label and startup message of the instance. Changing it updates all three in place."
  type        = string
  default     = "web"
}

variable "web_port" {
  description = "Port the web firewall rule allows. Changing it updates the rule in place."
  type        = number
  default     = 443
}

variable "psa_ranges" {
  description = "Names of the ranges the Service Networking connection reserves. Changing them updates the connection."
  type        = list(string)
  default     = ["tf-psa"]
}

provider "google" {
  credentials = file(var.credentials_file)
  project     = var.project
  region      = var.region

  # Provider 7.x sends service account and key calls through the "beta" IAM endpoint setting,
  # so both must point at the gateway.
  iam_custom_endpoint              = "${var.gateway_url}/iam/v1/"
  iam_beta_custom_endpoint         = "${var.gateway_url}/iam/v1/"
  resource_manager_custom_endpoint = "${var.gateway_url}/cloudresourcemanager/v1/"
  compute_custom_endpoint          = "${var.gateway_url}/compute/v1/"
  # The connection resolves the number of its project through Resource Manager v1.
  service_networking_custom_endpoint = "${var.gateway_url}/servicenetworking/v1/"
  sql_custom_endpoint                = "${var.gateway_url}/sql/v1beta4/"
}

# The folders and the organization policy belong to the platform administrator, not to the owner
# of the project. Folders are served by Resource Manager v3.
provider "google" {
  alias       = "admin"
  credentials = file(var.admin_credentials_file)

  resource_manager_custom_endpoint    = "${var.gateway_url}/cloudresourcemanager/v1/"
  resource_manager_v3_custom_endpoint = "${var.gateway_url}/cloudresourcemanager/v3/"
}

resource "google_service_account" "viewer" {
  account_id   = "tf-viewer"
  display_name = "Created by Terraform"
  description  = "End-to-end test account"
}

resource "google_service_account_key" "viewer" {
  service_account_id = google_service_account.viewer.name
}

resource "google_project_iam_member" "viewer" {
  project = var.project
  role    = "roles/viewer"
  member  = google_service_account.viewer.member
}

resource "google_project_iam_binding" "key_admins" {
  project = var.project
  role    = "roles/iam.serviceAccountKeyAdmin"
  members = [google_service_account.viewer.member]
}

resource "google_folder" "parent" {
  provider            = google.admin
  display_name        = "tf-parent-${var.project}"
  parent              = "organizations/${var.organization}"
  deletion_protection = false
}

resource "google_folder" "child" {
  provider            = google.admin
  display_name        = "tf-child"
  parent              = google_folder.parent.name
  deletion_protection = false
}

resource "google_folder_iam_member" "viewer" {
  provider = google.admin
  folder   = google_folder.child.name
  role     = "roles/resourcemanager.folderViewer"
  member   = google_service_account.viewer.member
}

resource "google_organization_iam_member" "viewer" {
  provider = google.admin
  org_id   = var.organization
  role     = "roles/resourcemanager.organizationViewer"
  member   = google_service_account.viewer.member
}

output "child_folder" {
  value = google_folder.child.name
}

output "viewer_email" {
  value = google_service_account.viewer.email
}

output "viewer_key" {
  description = "Base64 key file of the viewer account."
  value       = google_service_account_key.viewer.private_key
  sensitive   = true
}

resource "google_compute_network" "main" {
  count                   = var.network_backend ? 1 : 0
  name                    = "tf-net"
  description             = "Created by Terraform"
  auto_create_subnetworks = false
}

resource "google_compute_subnetwork" "main" {
  count         = var.network_backend ? 1 : 0
  name          = "tf-sub"
  region        = var.region
  network       = google_compute_network.main[0].id
  ip_cidr_range = "10.30.0.0/24"
}

resource "google_compute_firewall" "allow_web" {
  count         = var.network_backend ? 1 : 0
  name          = "tf-allow-web"
  network       = google_compute_network.main[0].name
  source_ranges = ["10.30.0.0/24"]
  target_tags   = ["web"]

  allow {
    protocol = "tcp"
    ports    = [tostring(var.web_port)]
  }
}

resource "google_compute_firewall" "deny_out" {
  count              = var.network_backend ? 1 : 0
  name               = "tf-deny-out"
  network            = google_compute_network.main[0].self_link
  direction          = "EGRESS"
  priority           = 900
  destination_ranges = ["198.51.100.0/24"]

  deny {
    protocol = "all"
  }
}

resource "google_compute_router" "main" {
  count   = var.network_backend ? 1 : 0
  name    = "tf-router"
  region  = var.region
  network = google_compute_network.main[0].id
}

resource "google_compute_router_nat" "main" {
  count                              = var.network_backend ? 1 : 0
  name                               = "tf-nat"
  router                             = google_compute_router.main[0].name
  region                             = var.region
  nat_ip_allocate_option             = "AUTO_ONLY"
  source_subnetwork_ip_ranges_to_nat = "LIST_OF_SUBNETWORKS"

  subnetwork {
    name                    = google_compute_subnetwork.main[0].id
    source_ip_ranges_to_nat = ["ALL_IP_RANGES"]
  }
}

resource "google_compute_address" "main" {
  count        = var.network_backend ? 1 : 0
  name         = "tf-address"
  region       = var.region
  address_type = "EXTERNAL"

  labels = {
    managed_by = "terraform"
  }
}

resource "google_compute_global_address" "psa" {
  count         = var.network_backend ? 1 : 0
  name          = "tf-psa"
  purpose       = "VPC_PEERING"
  address_type  = "INTERNAL"
  address       = "10.70.0.0"
  prefix_length = 16
  network       = google_compute_network.main[0].id
}

resource "google_compute_global_address" "psa_extra" {
  count         = var.network_backend ? 1 : 0
  name          = "tf-psa-extra"
  purpose       = "VPC_PEERING"
  address_type  = "INTERNAL"
  prefix_length = 20
  network       = google_compute_network.main[0].id
}

resource "google_service_networking_connection" "psa" {
  count                   = var.network_backend ? 1 : 0
  network                 = google_compute_network.main[0].id
  service                 = "servicenetworking.googleapis.com"
  reserved_peering_ranges = var.psa_ranges
  depends_on              = [google_compute_global_address.psa, google_compute_global_address.psa_extra]
}

data "google_compute_image" "boot" {
  count   = var.compute_backend ? 1 : 0
  family  = var.image_family
  project = var.image_project
}

resource "google_compute_disk" "boot" {
  count       = var.compute_backend ? 1 : 0
  name        = "tf-boot"
  description = "Created by Terraform"
  zone        = var.zone
  type        = var.disk_type
  size        = var.disk_size
  image       = data.google_compute_image.boot[0].self_link

  labels = {
    managed_by = "terraform"
    tier       = var.disk_tier
  }
}

locals {
  # Instances need a disk from the compute backend and an interface from the network backend.
  instances = var.network_backend && var.compute_backend
}

resource "google_compute_disk" "data" {
  count = local.instances ? 1 : 0
  name  = "tf-data"
  zone  = var.zone
  type  = "pd-standard"
  size  = 1
}

resource "google_compute_instance" "main" {
  count        = local.instances ? 1 : 0
  name         = "tf-vm"
  description  = "Created by Terraform"
  zone         = var.zone
  machine_type = var.machine_type
  tags         = [var.instance_tag]

  labels = {
    managed_by = "terraform"
    tag        = var.instance_tag
  }

  metadata = {
    startup-script = "echo tf-started-${var.instance_tag}"
  }

  boot_disk {
    initialize_params {
      image = data.google_compute_image.boot[0].self_link
    }
  }

  network_interface {
    subnetwork = google_compute_subnetwork.main[0].id

    access_config {
      nat_ip = google_compute_address.main[0].address
    }
  }

  lifecycle {
    # The data disk is attached by its own resource below.
    ignore_changes = [attached_disk]
  }
}

resource "google_compute_attached_disk" "data" {
  count       = local.instances ? 1 : 0
  disk        = google_compute_disk.data[0].id
  instance    = google_compute_instance.main[0].id
  device_name = "data"
}

resource "google_sql_database_instance" "main" {
  count               = var.sql_backend ? 1 : 0
  name                = "tf-sql"
  region              = var.region
  database_version    = "POSTGRES_17"
  deletion_protection = false

  settings {
    tier              = var.sql_tier
    disk_size         = var.sql_disk_size
    availability_type = var.sql_availability_type
    activation_policy = var.sql_activation_policy

    dynamic "database_flags" {
      for_each = var.sql_max_connections == "" ? [] : [var.sql_max_connections]
      content {
        name  = "max_connections"
        value = database_flags.value
      }
    }

    dynamic "backup_configuration" {
      for_each = var.sql_backups ? [1] : []
      content {
        enabled                        = true
        start_time                     = "03:00"
        point_in_time_recovery_enabled = true
        transaction_log_retention_days = 7
        backup_retention_settings {
          retained_backups = 7
          retention_unit   = "COUNT"
        }
      }
    }

    ip_configuration {
      ipv4_enabled = true
    }
  }
}

resource "google_sql_database" "main" {
  count    = var.sql_backend ? 1 : 0
  name     = "tf-db"
  instance = google_sql_database_instance.main[0].name
}

resource "google_sql_user" "main" {
  count    = var.sql_backend ? 1 : 0
  name     = "tf-user"
  instance = google_sql_database_instance.main[0].name
  password = "tf-passw0rd"
}
