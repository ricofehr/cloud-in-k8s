// Package wiring assembles the platform's components from their adapters. It is the one place
// that knows every concrete type.
package wiring

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"

	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/ricofehr/cloud-in-k8s/internal/application/auth"
	"github.com/ricofehr/cloud-in-k8s/internal/application/bootstrap"
	appcompute "github.com/ricofehr/cloud-in-k8s/internal/application/compute"
	appiam "github.com/ricofehr/cloud-in-k8s/internal/application/iam"
	"github.com/ricofehr/cloud-in-k8s/internal/application/resourcemanager"
	"github.com/ricofehr/cloud-in-k8s/internal/domain/compute"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/httpapi"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/httpapi/computev1"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/httpapi/crmv1"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/httpapi/iamv1"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/apis/v1alpha1"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/store"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/token"
)

const (
	bootstrapPollInterval = 2 * time.Second
	readinessTimeout      = 3 * time.Second
)

// Config is what every component needs to know about its installation.
type Config struct {
	// ExternalURL is the public base URL of the gateway.
	ExternalURL string
	// Namespace is the namespace the platform runs in.
	Namespace string
	// Topology is the locations and the catalogue the installation exposes, and how its networks
	// and disks are backed.
	Topology compute.Topology
	// Console reads the serial port of instances; the gateway needs it on an installation that
	// serves instances.
	Console appcompute.SerialConsole
}

// LoadTopology reads the installation's configuration file.
func LoadTopology(path string) (compute.Topology, error) {
	raw, err := os.ReadFile(path) //nolint:gosec // G304: the path comes from the operator's command line.
	if err != nil {
		return compute.Topology{}, fmt.Errorf("read the configuration file: %w", err)
	}
	topology, err := compute.ParseTopology(raw)
	if err != nil {
		return compute.Topology{}, fmt.Errorf("configuration file %s: %w", path, err)
	}
	return topology, nil
}

const networkBackendMissing = "this installation has no network backend: networks, subnetworks, firewall rules and routers"

const computeBackendMissing = "this installation has no compute backend: disks"

// instancesMissing says which backend an installation lacks to serve instances.
func instancesMissing(topology compute.Topology) string {
	missing := "network"
	if !topology.Catalog.Enabled {
		missing = "compute"
	}
	return "this installation has no " + missing + " backend, which instances need: instances"
}

// newCompute builds the Compute use cases. Without a network backend the networking
// collections answer UNIMPLEMENTED, without a compute backend so do disks and the catalogues,
// and instances need both; regions and zones are always served.
func newCompute(kubeClient client.Client, config Config, authorizer appcompute.Authorizer) (*appcompute.Service, error) {
	topology := config.Topology
	service := &appcompute.Service{
		Instances: store.Unavailable[compute.Instance]{Reason: instancesMissing(topology)},
		Topology:  topology, Authorizer: authorizer, NewID: appcompute.RandomID,
		Networks:    store.Unavailable[compute.Network]{Reason: networkBackendMissing},
		Subnetworks: store.Unavailable[compute.Subnetwork]{Reason: networkBackendMissing},
		Firewalls:   store.Unavailable[compute.Firewall]{Reason: networkBackendMissing},
		Routers:     store.Unavailable[compute.Router]{Reason: networkBackendMissing},
		Disks:       store.Unavailable[compute.Disk]{Reason: computeBackendMissing},
		Images:      &store.Images{Client: kubeClient, Namespace: config.Namespace},
	}
	if topology.NetworkBackend {
		service.Networks, service.Subnetworks = store.NewNetworks(kubeClient), store.NewSubnetworks(kubeClient)
		service.Firewalls, service.Routers = store.NewFirewalls(kubeClient), store.NewRouters(kubeClient)
	}
	if topology.Catalog.Enabled {
		service.Disks = store.NewDisks(kubeClient)
	}
	if topology.InstancesServed() {
		if config.Console == nil {
			return nil, errors.New("this installation serves instances: the gateway needs a reader of their serial port")
		}
		service.Instances, service.Serial = store.NewInstances(kubeClient), config.Console
	}
	return service, nil
}

type stores struct {
	projects *store.Projects
	accounts *store.Accounts
	keys     *store.Keys
	policies *store.Policies
	secrets  *store.Secrets
}

func newStores(kubeClient client.Client, namespace string) stores {
	return stores{
		projects: &store.Projects{Client: kubeClient},
		accounts: &store.Accounts{Client: kubeClient},
		keys:     &store.Keys{Client: kubeClient},
		policies: &store.Policies{Client: kubeClient, PlatformNamespace: namespace},
		secrets:  &store.Secrets{Client: kubeClient, Namespace: namespace},
	}
}

func newIAM(s stores, tokenURL string) *appiam.Service {
	return &appiam.Service{
		Accounts: s.accounts, Keys: s.keys, Policies: s.policies,
		Authorizer: &appiam.Authorizer{Policies: s.policies},
		Generator:  token.KeyGenerator{}, TokenURL: tokenURL, Now: time.Now,
	}
}

func tokenURL(externalURL string) string { return strings.TrimRight(externalURL, "/") + "/token" }

// NewGateway builds the gateway's HTTP handler on a Kubernetes client. It creates the platform
// signing key on first start.
func NewGateway(ctx context.Context, kubeClient client.Client, config Config) (http.Handler, error) {
	s := newStores(kubeClient, config.Namespace)
	signingKey, err := s.secrets.EnsureSigningKey(ctx, token.NewSigningKey)
	if err != nil {
		return nil, err
	}
	codec, err := token.NewCodec(signingKey)
	if err != nil {
		return nil, err
	}
	externalURL := strings.TrimRight(config.ExternalURL, "/")
	authentication := &auth.Service{
		Accounts: s.accounts, Keys: s.keys, Projects: s.projects,
		Codec: codec, ExternalURL: externalURL, Now: time.Now,
	}
	iamService := newIAM(s, tokenURL(config.ExternalURL))
	projects := &resourcemanager.Service{
		Projects: s.projects, Authorizer: iamService.Authorizer,
		ProtectedIDs: []string{bootstrap.SystemProjectID},
	}
	if shadowed, isProjectNamespace := v1alpha1.ProjectOfNamespace(config.Namespace); isProjectNamespace {
		// The platform's own namespace must never double as a project's.
		projects.ReservedIDs = []string{shadowed}
	}
	// An image project is not a project anyone holds: its id cannot be taken by one.
	projects.ReservedIDs = append(projects.ReservedIDs, config.Topology.Catalog.ImageProjects()...)
	description, err := httpapi.OpenAPI(apiTitle, apiVersion, Routes())
	if err != nil {
		return nil, err
	}
	computeService, err := newCompute(kubeClient, config, iamService.Authorizer)
	if err != nil {
		return nil, err
	}
	return &httpapi.Router{
		Services: map[string]http.Handler{
			iamv1.ServiceName:     &iamv1.Handler{IAM: iamService},
			crmv1.ServiceName:     &crmv1.Handler{Projects: projects, IAM: iamService},
			computev1.ServiceName: &computev1.Handler{Compute: computeService, ExternalURL: externalURL},
		},
		Authenticator: authentication,
		Ready:         ClusterReachable(kubeClient),
		Description:   description,
	}, nil
}

const (
	apiTitle = "cloud-in-k8s"
	// apiVersion is the version of the API description, not of the Google APIs it lists.
	apiVersion = "v1alpha1"
)

// Routes returns the methods every service of the gateway implements, by service name.
func Routes() map[string][]httpapi.Route {
	return map[string][]httpapi.Route{
		iamv1.ServiceName: iamv1.Routes(), crmv1.ServiceName: crmv1.Routes(), computev1.ServiceName: computev1.Routes(),
	}
}

// NewBootstrapper builds the bootstrap of the platform administrator.
func NewBootstrapper(kubeClient client.Client, config Config, timeout time.Duration) *bootstrap.Bootstrapper {
	s := newStores(kubeClient, config.Namespace)
	return &bootstrap.Bootstrapper{
		Projects: s.projects, Policies: s.policies, Vault: s.secrets, Keys: s.keys,
		IAM:          newIAM(s, tokenURL(config.ExternalURL)),
		PollInterval: bootstrapPollInterval, Timeout: timeout,
	}
}

// ClusterReachable returns a readiness check that passes while the cluster API answers.
func ClusterReachable(reader client.Reader) func(context.Context) error {
	return func(ctx context.Context) error {
		ctx, cancel := context.WithTimeout(ctx, readinessTimeout)
		defer cancel()
		return reader.List(ctx, &v1alpha1.ProjectList{}, client.Limit(1))
	}
}
