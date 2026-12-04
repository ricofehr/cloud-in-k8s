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
  description = "Base URL of the gcp-in-k8s gateway, without trailing slash."
  type        = string
}

variable "credentials_file" {
  description = "Key file of a service account that owns the project."
  type        = string
}

variable "project" {
  description = "Project to create the resources in."
  type        = string
}

provider "google" {
  credentials = file(var.credentials_file)
  project     = var.project

  # Provider 7.x sends service account and key calls through the "beta" IAM endpoint setting,
  # so both must point at the gateway.
  iam_custom_endpoint              = "${var.gateway_url}/iam/v1/"
  iam_beta_custom_endpoint         = "${var.gateway_url}/iam/v1/"
  resource_manager_custom_endpoint = "${var.gateway_url}/cloudresourcemanager/v1/"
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

output "viewer_email" {
  value = google_service_account.viewer.email
}

output "viewer_key" {
  description = "Base64 key file of the viewer account."
  value       = google_service_account_key.viewer.private_key
  sensitive   = true
}
