SHELL := /bin/bash
.SHELLFLAGS := -euo pipefail -c

IMAGE ?= cloud-in-k8s:dev
CHART := deploy/chart/cloud-in-k8s
COMMIT ?= $(shell git rev-parse HEAD)
CRD_DIR := $(CHART)/templates/crds
API_PATHS := ./internal/infrastructure/kube/apis/...
# CRDs are generated for the platform's own kinds only: the other packages mirror third-party kinds.
CRD_PATHS := ./internal/infrastructure/kube/apis/v1alpha1/...
ENVTEST_K8S_VERSION ?= 1.37.x
CONTROLLER_GEN_VERSION ?= v0.23.0
SETUP_ENVTEST_VERSION ?= release-0.25
GOBIN := $(shell go env GOPATH)/bin
CONTAINER_TOOL ?= docker
CHART_URL := https://cloud.example.test
CRD_SCHEMAS := https://raw.githubusercontent.com/datreeio/CRDs-catalog/main/{{.Group}}/{{.ResourceKind}}_{{.ResourceAPIVersion}}.json
KUBECONFORM := kubeconform -strict -summary -skip CustomResourceDefinition -schema-location default -schema-location '$(CRD_SCHEMAS)'

.PHONY: tools fmt lint generate test build image chart-lint chart-package e2e e2e-local e2e-network e2e-storage e2e-instances e2e-sql

tools: ## Install the code generators and the test API server binaries.
	go install sigs.k8s.io/controller-tools/cmd/controller-gen@$(CONTROLLER_GEN_VERSION)
	go install sigs.k8s.io/controller-runtime/tools/setup-envtest@$(SETUP_ENVTEST_VERSION)

fmt: ## Format the Go sources.
	golangci-lint fmt

lint: ## Run go vet and the linters, including the layering rules.
	go vet ./...
	golangci-lint run

generate: ## Regenerate deepcopy code and CRD manifests.
	$(GOBIN)/controller-gen object paths=$(API_PATHS)
	$(GOBIN)/controller-gen crd paths=$(CRD_PATHS) output:crd:dir=$(CRD_DIR)

test: ## Run unit and integration tests against a local test API server.
	KUBEBUILDER_ASSETS="$$($(GOBIN)/setup-envtest use $(ENVTEST_K8S_VERSION) -p path)" go test -race -timeout 20m ./...

build: ## Build the binary into bin/.
	CGO_ENABLED=0 go build -trimpath -o bin/cloud-in-k8s ./cmd/cloud-in-k8s

image: ## Build the container image.
	$(CONTAINER_TOOL) build -t $(IMAGE) .

chart-package: ## Package the chart as published: version 0.0.0-g<commit>, application version <commit>. make chart-package COMMIT=...
	$(if $(COMMIT),,$(error COMMIT is empty: run from a git checkout or pass COMMIT=<commit>))
	helm package $(CHART) --version 0.0.0-g$(COMMIT) --app-version $(COMMIT) --destination bin

chart-lint: ## Lint the chart, validate its rendered manifests in every mode and check it refuses invalid values.
	helm lint $(CHART) --set gateway.externalURL=$(CHART_URL)
	helm template cloud-in-k8s $(CHART) --namespace cloud-in-k8s -f $(CHART)/ci/ingress-values.yaml | $(KUBECONFORM)
	helm template cloud-in-k8s $(CHART) --namespace cloud-in-k8s -f $(CHART)/ci/httproute-values.yaml | $(KUBECONFORM)
	helm template cloud-in-k8s $(CHART) --namespace cloud-in-k8s -f $(CHART)/ci/network-values.yaml | $(KUBECONFORM)
	helm template cloud-in-k8s $(CHART) --namespace cloud-in-k8s -f $(CHART)/ci/compute-values.yaml | $(KUBECONFORM)
	helm template cloud-in-k8s $(CHART) --namespace cloud-in-k8s -f $(CHART)/ci/instances-values.yaml | $(KUBECONFORM)
	helm template cloud-in-k8s $(CHART) --namespace cloud-in-k8s -f $(CHART)/ci/federation-values.yaml | $(KUBECONFORM)
	helm template cloud-in-k8s $(CHART) --namespace cloud-in-k8s -f $(CHART)/ci/sql-values.yaml | $(KUBECONFORM)
	helm template cloud-in-k8s $(CHART) --namespace cloud-in-k8s -f $(CHART)/ci/sql-backup-values.yaml | $(KUBECONFORM)
	test/chart/validation.sh $(CHART)
	$(KUBECONFORM) deploy/argocd/application.yaml

e2e: ## Run gcloud and Terraform against a gateway: make e2e GATEWAY_URL=... ADMIN_KEY_FILE=...
	test/e2e/run.sh "$(GATEWAY_URL)" "$(ADMIN_KEY_FILE)"

e2e-network: ## Check the network dataplane with probe pods on a cluster running Kube-OVN and Multus: make e2e-network GATEWAY_URL=... ADMIN_KEY_FILE=...
	test/e2e/network/run.sh "$(GATEWAY_URL)" "$(ADMIN_KEY_FILE)"

e2e-storage: ## Check images and disks with pods reading their volumes on a cluster running CDI: make e2e-storage GATEWAY_URL=... ADMIN_KEY_FILE=...
	test/e2e/storage/run.sh "$(GATEWAY_URL)" "$(ADMIN_KEY_FILE)"

e2e-instances: ## Check instances from their serial console and a probe pod on a cluster running Kube-OVN, Multus, CDI and KubeVirt: make e2e-instances GATEWAY_URL=... ADMIN_KEY_FILE=...
	test/e2e/instances/run.sh "$(GATEWAY_URL)" "$(ADMIN_KEY_FILE)"

e2e-sql: ## Check Cloud SQL with a client pod on a cluster running Kube-OVN, Multus and CloudNativePG: make e2e-sql GATEWAY_URL=... ADMIN_KEY_FILE=...
	test/e2e/sql/run.sh "$(GATEWAY_URL)" "$(ADMIN_KEY_FILE)"

e2e-local: ## Run the same suite without a cluster, against an in-process gateway and a test API server.
	KUBEBUILDER_ASSETS="$$($(GOBIN)/setup-envtest use $(ENVTEST_K8S_VERSION) -p path)" go test -tags e2e -count=1 -v ./test/e2e/...
