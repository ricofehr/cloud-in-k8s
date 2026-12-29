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
	appservicenetworking "github.com/ricofehr/cloud-in-k8s/internal/application/servicenetworking"
	appsql "github.com/ricofehr/cloud-in-k8s/internal/application/sql"
	"github.com/ricofehr/cloud-in-k8s/internal/application/sts"
	"github.com/ricofehr/cloud-in-k8s/internal/domain/compute"
	"github.com/ricofehr/cloud-in-k8s/internal/domain/iam"
	rmdomain "github.com/ricofehr/cloud-in-k8s/internal/domain/resourcemanager"
	"github.com/ricofehr/cloud-in-k8s/internal/domain/servicenetworking"
	sqldomain "github.com/ricofehr/cloud-in-k8s/internal/domain/sql"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/httpapi"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/httpapi/computev1"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/httpapi/crmfolders"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/httpapi/crmv1"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/httpapi/iamv1"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/httpapi/servicenetworkingv1"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/httpapi/sqlv1beta4"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/httpapi/stsv1"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/apis/v1alpha1"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/store"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/oidcverify"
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
	// Federation is the organization workforce pools belong to and the issuers whose keys the
	// gateway may fetch.
	Federation iam.Federation
	// SQL is the Cloud SQL part of the configuration: whether the installation has the SQL
	// backend, and what it offers.
	SQL sqldomain.Config
}

// LoadFederation reads the federation settings of the installation's configuration file: the
// organization id, "0" when the file states none, and the allowed issuers.
func LoadFederation(path string) (iam.Federation, error) {
	raw, err := os.ReadFile(path) //nolint:gosec // G304: the path comes from the operator's command line.
	if err != nil {
		return iam.Federation{}, fmt.Errorf("read the configuration file: %w", err)
	}
	federation, err := iam.ParseFederation(raw)
	if err != nil {
		return iam.Federation{}, fmt.Errorf("configuration file %s: %w", path, err)
	}
	return federation, nil
}

// LoadDeclaredFederation reads the federation settings the bootstrap reconciles. It refuses a
// configuration without the federation section, as a file written before federation existed
// would be: the bootstrap would take it for one declaring no pool and no administrator, and
// delete them all. The chart always writes the section, possibly empty.
func LoadDeclaredFederation(path string) (iam.Federation, error) {
	federation, err := LoadFederation(path)
	if err != nil {
		return iam.Federation{}, err
	}
	if !federation.Stated {
		return iam.Federation{}, fmt.Errorf(
			"configuration file %s has no federation section: refusing to reconcile the declared workforce pools and administrators against it", path)
	}
	return federation, nil
}

// LoadSQL reads the Cloud SQL settings of the installation's configuration file.
func LoadSQL(path string) (sqldomain.Config, error) {
	raw, err := os.ReadFile(path) //nolint:gosec // G304: the path comes from the operator's command line.
	if err != nil {
		return sqldomain.Config{}, fmt.Errorf("read the configuration file: %w", err)
	}
	config, err := sqldomain.ParseConfig(raw)
	if err != nil {
		return sqldomain.Config{}, fmt.Errorf("configuration file %s: %w", path, err)
	}
	return config, nil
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

const networkBackendMissing = "this installation has no network backend: networks, subnetworks, firewall rules, routers and addresses"

const computeBackendMissing = "this installation has no compute backend: disks"

const sqlBackendMissing = "this installation has no SQL backend: Cloud SQL instances, databases and users"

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
		Networks:            store.Unavailable[compute.Network]{Reason: networkBackendMissing},
		Subnetworks:         store.Unavailable[compute.Subnetwork]{Reason: networkBackendMissing},
		Firewalls:           store.Unavailable[compute.Firewall]{Reason: networkBackendMissing},
		Routers:             store.Unavailable[compute.Router]{Reason: networkBackendMissing},
		Addresses:           store.Unavailable[compute.Address]{Reason: networkBackendMissing},
		GlobalAddresses:     store.Unavailable[compute.GlobalAddress]{Reason: networkBackendMissing},
		Connections:         store.Unavailable[servicenetworking.Connection]{Reason: networkBackendMissing},
		ProducerSubnetworks: store.Unavailable[servicenetworking.ProducerSubnetwork]{Reason: networkBackendMissing},
		Disks:               store.Unavailable[compute.Disk]{Reason: computeBackendMissing},
		Images:              &store.Images{Client: kubeClient, Namespace: config.Namespace},
	}
	if topology.NetworkBackend {
		service.Networks, service.Subnetworks = store.NewNetworks(kubeClient), store.NewSubnetworks(kubeClient)
		service.Firewalls, service.Routers = store.NewFirewalls(kubeClient), store.NewRouters(kubeClient)
		service.Addresses, service.GlobalAddresses = store.NewAddresses(kubeClient), store.NewGlobalAddresses(kubeClient)
		service.Connections, service.ProducerSubnetworks = store.NewConnections(kubeClient), store.NewProducerSubnetworks(kubeClient)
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

// newSQL builds the Cloud SQL use cases. Without the SQL backend every call answers
// UNIMPLEMENTED. What instances can be reached on depends on the other backends: a private
// address needs the network backend, a public one an external network.
func newSQL(kubeClient client.Client, config Config, authorizer appsql.Authorizer) *appsql.Service {
	catalog := config.SQL.Catalog
	catalog.Capabilities = sqldomain.Capabilities{
		PrivateIP: config.Topology.NetworkBackend, PublicIP: config.Topology.ExternalSubnet != "",
		Backups: config.SQL.BackupStore.Configured(),
	}
	service := &appsql.Service{
		Instances: store.NewSQLInstances(kubeClient), Databases: store.NewSQLDatabases(kubeClient), Users: store.NewSQLUsers(kubeClient),
		BackupRuns: store.NewSQLBackupRuns(kubeClient), Now: time.Now,
		Catalog: catalog, InstanceQuota: config.SQL.InstanceQuota, Topology: config.Topology,
		Authorizer: authorizer, NewID: appcompute.RandomID,
	}
	if !config.SQL.Enabled {
		service.Unavailable = sqlBackendMissing
	}
	return service
}

type stores struct {
	projects  *store.Projects
	folders   *store.Folders
	hierarchy *resourcemanager.Hierarchy
	accounts  *store.Accounts
	keys      *store.Keys
	policies  *store.Policies
	secrets   *store.Secrets
	pools     *store.WorkforcePools
	providers *store.WorkforceProviders
}

func newStores(kubeClient client.Client, namespace string) stores {
	policies := &store.Policies{Client: kubeClient, PlatformNamespace: namespace}
	projects, folders := &store.Projects{Client: kubeClient}, &store.Folders{Client: kubeClient, Policies: policies}
	return stores{
		projects:  projects,
		folders:   folders,
		hierarchy: &resourcemanager.Hierarchy{Projects: projects, Folders: folders},
		accounts:  &store.Accounts{Client: kubeClient},
		keys:      &store.Keys{Client: kubeClient},
		policies:  policies,
		secrets:   &store.Secrets{Client: kubeClient, Namespace: namespace},
		pools:     &store.WorkforcePools{Client: kubeClient},
		providers: &store.WorkforceProviders{Client: kubeClient},
	}
}

func newIAM(s stores, tokenURL string) *appiam.Service {
	return &appiam.Service{
		Accounts: s.accounts, Keys: s.keys, Policies: s.policies, Pools: s.pools,
		Authorizer: &appiam.Authorizer{Policies: s.policies, Hierarchy: s.hierarchy},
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
		Accounts: s.accounts, Keys: s.keys, Projects: s.projects, Pools: s.pools, Providers: s.providers,
		Codec: codec, ExternalURL: externalURL, Now: time.Now,
	}
	iamService := newIAM(s, tokenURL(config.ExternalURL))
	holder, err := os.Hostname()
	if err != nil {
		return nil, err
	}
	projects := &resourcemanager.Service{
		Projects: s.projects, Folders: s.folders, Authorizer: iamService.Authorizer, Policies: iamService,
		Lock: &store.HierarchyLock{
			Client: kubeClient, Namespace: config.Namespace, Holder: holder,
			Duration: store.DefaultLeaseDuration, Wait: store.DefaultLockWait, Now: time.Now,
		},
		Organization: rmdomain.Organization{
			ID: config.Federation.OrganizationIDOrDefault(), DisplayName: config.Federation.OrganizationDisplayName,
		},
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
	workforce := &appiam.Workforce{
		Pools: s.pools, Providers: s.providers, Authorizer: iamService.Authorizer, Federation: config.Federation,
	}
	tokenService := &stsv1.Handler{STS: &sts.Service{
		Pools: s.pools, Providers: s.providers, Verifier: oidcverify.New(config.Federation.AllowedIssuers),
		Issuer: codec, Tokens: authentication, Now: time.Now,
	}}
	return &httpapi.Router{
		Services: map[string]http.Handler{
			iamv1.ServiceName: &iamv1.Handler{IAM: iamService, Workforce: workforce},
			crmv1.ServiceName: httpapi.ByVersion{
				"v1": &crmv1.Handler{Projects: projects, IAM: iamService},
				"v2": &crmfolders.Handler{Folders: projects}, "v3": &crmfolders.Handler{Folders: projects},
			},
			computev1.ServiceName: &computev1.Handler{Compute: computeService, ExternalURL: externalURL},
			servicenetworkingv1.ServiceName: &servicenetworkingv1.Handler{ServiceNetworking: &appservicenetworking.Service{
				Compute: computeService, Projects: s.projects, Authorizer: iamService.Authorizer,
			}},
			sqlv1beta4.ServiceName: &sqlv1beta4.Handler{
				SQL: newSQL(kubeClient, config, iamService.Authorizer), ExternalURL: externalURL,
			},
		},
		Public:        tokenService.Public(),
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
		iamv1.ServiceName: iamv1.Routes(), crmv1.ServiceName: append(crmv1.Routes(), crmfolders.Routes()...),
		computev1.ServiceName:           computev1.Routes(),
		stsv1.ServiceName:               stsv1.Routes(),
		servicenetworkingv1.ServiceName: servicenetworkingv1.Routes(),
		sqlv1beta4.ServiceName:          sqlv1beta4.Routes(),
	}
}

// NewBootstrapper builds the bootstrap of the platform administrator, which also keeps the
// workforce pools and the federated administrators the configuration declares.
func NewBootstrapper(kubeClient client.Client, config Config, timeout time.Duration) *bootstrap.Bootstrapper {
	s := newStores(kubeClient, config.Namespace)
	iamService := newIAM(s, tokenURL(config.ExternalURL))
	return &bootstrap.Bootstrapper{
		Projects: s.projects, Policies: s.policies, Vault: s.secrets, Keys: s.keys,
		IAM: iamService, Federation: config.Federation,
		Workforce: &appiam.Workforce{
			Pools: s.pools, Providers: s.providers, Authorizer: iamService.Authorizer, Federation: config.Federation,
		},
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
