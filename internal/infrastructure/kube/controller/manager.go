package controller

import (
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apimeta "k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/selection"
	"k8s.io/client-go/rest"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/cache"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/config"
	"sigs.k8s.io/controller-runtime/pkg/healthz"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"

	appcompute "github.com/ricofehr/cloud-in-k8s/internal/application/compute"
	"github.com/ricofehr/cloud-in-k8s/internal/domain/compute"
	"github.com/ricofehr/cloud-in-k8s/internal/domain/sql"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/apis/cdi"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/apis/cnpg"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/apis/kubeovn"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/apis/kubevirt"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/apis/nad"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/apis/v1alpha1"
)

const (
	leaderElectionID = "cloud-in-k8s-controller"
	disabledAddress  = "0"
)

// Options configures the controller manager.
type Options struct {
	Scheme *runtime.Scheme
	// Namespace is the platform namespace, where the leader election lease and the volumes of
	// the catalogue images live.
	Namespace string
	// HealthAddress is the listen address of the liveness and readiness endpoints; empty disables them.
	HealthAddress string
	LeaderElect   bool
	// Topology says how the installation's networks and disks are backed; without a network
	// backend the networking reconcilers do not run, without a compute backend neither do the
	// image importer and the disk reconciler, and the instance reconciler needs both.
	Topology compute.Topology
	// ImageSyncInterval is the pause between two comparisons of the image catalogue with the
	// cluster; zero means the default.
	ImageSyncInterval time.Duration
	// SecurityGroupSettle is how long a security group's report must stay unchanged before its
	// rules count as in force; zero means the default.
	SecurityGroupSettle time.Duration
	// SQL is the Cloud SQL configuration; when it enables the backend, the reconcilers of
	// instances, databases and users run, and the cluster must serve the kinds of CloudNativePG.
	SQL sql.Config
	// SelfImage is the image of the platform's own workloads in project namespaces, which the
	// front proxies of SQL instances run; required with the SQL backend. SelfImagePullPolicy is
	// its pull policy, the cluster's default when empty.
	SelfImage           string
	SelfImagePullPolicy corev1.PullPolicy
	// ProjectGrants are the rights the controller binds in project namespaces on an installation
	// that serves instances or Cloud SQL: its own, to write what an instance is made of, and the
	// gateway's, to read the serial port of instances. Without them the two must hold those
	// rights some other way, as the administrator the tests run as does.
	ProjectGrants []RoleGrant
	// AllowDuplicateNames lets several managers run in one process, which only tests do.
	AllowDuplicateNames bool
}

// NewManager builds a manager running every reconciler of the platform. Its readiness endpoint
// fails while the cluster API is unreachable.
func NewManager(restConfig *rest.Config, options Options) (ctrl.Manager, error) {
	healthAddress := options.HealthAddress
	if healthAddress == "" {
		healthAddress = disabledAddress
	}
	ofAProject, err := labels.NewRequirement(v1alpha1.ProjectIDLabel, selection.Exists, nil)
	if err != nil {
		return nil, err
	}
	manager, err := ctrl.NewManager(restConfig, ctrl.Options{
		Scheme:                  options.Scheme,
		Metrics:                 metricsserver.Options{BindAddress: disabledAddress},
		HealthProbeBindAddress:  healthAddress,
		LeaderElection:          options.LeaderElect,
		LeaderElectionID:        leaderElectionID,
		LeaderElectionNamespace: options.Namespace,
		Controller:              config.Controller{SkipNameValidation: &options.AllowDuplicateNames},
		// Of the pods of the cluster, only those that run an instance are watched and cached, and
		// of its role bindings, only those the platform made in project namespaces.
		Cache: cache.Options{ByObject: map[client.Object]cache.ByObject{
			&corev1.Pod{}:         {Label: labels.SelectorFromSet(labels.Set{ownerKindLabel: instanceKind})},
			&rbacv1.RoleBinding{}: {Label: labels.NewSelector().Add(*ofAProject)},
		}},
	})
	if err != nil {
		return nil, err
	}
	projects := &ProjectReconciler{Client: manager.GetClient(), APIReader: manager.GetAPIReader()}
	if options.Topology.InstancesServed() || options.SQL.Enabled {
		projects.Grants = options.ProjectGrants
	}
	if err := projects.SetupWithManager(manager); err != nil {
		return nil, err
	}
	if options.Topology.NetworkBackend {
		if err := addNetworkReconcilers(manager, options); err != nil {
			return nil, err
		}
	}
	if options.Topology.Catalog.Enabled {
		if err := addComputeReconcilers(manager, options); err != nil {
			return nil, err
		}
	}
	if options.Topology.InstancesServed() {
		if err := addInstanceReconciler(manager, options); err != nil {
			return nil, err
		}
	}
	if options.SQL.Enabled {
		if err := addSQLReconcilers(manager, options); err != nil {
			return nil, err
		}
	}
	if err := manager.AddHealthzCheck("ping", healthz.Ping); err != nil {
		return nil, err
	}
	apiReader := manager.GetAPIReader()
	reachable := func(request *http.Request) error {
		return apiReader.List(request.Context(), &v1alpha1.ProjectList{}, client.Limit(1))
	}
	if err := manager.AddReadyzCheck("cluster-api", reachable); err != nil {
		return nil, err
	}
	return manager, nil
}

// computeBackendKinds are the third-party kinds the image importer and the disk reconciler drive.
var computeBackendKinds = []schema.GroupVersionKind{cdi.GroupVersion.WithKind("DataVolume")}

// missingKinds names the kinds among those listed that the cluster does not serve.
func missingKinds(manager ctrl.Manager, kinds []schema.GroupVersionKind) ([]string, error) {
	var missing []string
	for _, kind := range kinds {
		if _, err := manager.GetRESTMapper().RESTMapping(kind.GroupKind(), kind.Version); err != nil {
			if !apimeta.IsNoMatchError(err) {
				return nil, err
			}
			missing = append(missing, kind.GroupVersion().String()+" "+kind.Kind)
		}
	}
	return missing, nil
}

// addComputeReconcilers registers the image importer and the disk reconciler. Like the
// networking ones, it fails when the cluster lacks the kinds the backend is made of.
func addComputeReconcilers(manager ctrl.Manager, options Options) error {
	missing, err := missingKinds(manager, computeBackendKinds)
	if err != nil {
		return err
	}
	if len(missing) > 0 {
		return fmt.Errorf("the compute backend is enabled but the cluster lacks these kinds: %s", strings.Join(missing, ", "))
	}
	kubeClient, catalog := manager.GetClient(), options.Topology.Catalog
	importer := &ImageImporter{Client: kubeClient, Catalog: catalog, Namespace: options.Namespace, Interval: options.ImageSyncInterval}
	if err := manager.Add(importer); err != nil {
		return err
	}
	return (&DiskReconciler{Client: kubeClient, Catalog: catalog, PlatformNamespace: options.Namespace}).SetupWithManager(manager)
}

// machineKinds are the third-party kinds the instance reconciler drives.
var machineKinds = []schema.GroupVersionKind{
	kubevirt.GroupVersion.WithKind("VirtualMachine"), kubevirt.GroupVersion.WithKind("VirtualMachineInstance"),
}

// addInstanceReconciler registers the instance reconciler, which needs both backends. It fails
// when the cluster lacks the kinds virtual machines are made of.
func addInstanceReconciler(manager ctrl.Manager, options Options) error {
	missing, err := missingKinds(manager, machineKinds)
	if err != nil {
		return err
	}
	if len(missing) > 0 {
		return fmt.Errorf("the compute and network backends are enabled, so instances are served, but the cluster lacks these kinds: %s",
			strings.Join(missing, ", "))
	}
	reconciler := &InstanceReconciler{
		Client: manager.GetClient(), APIReader: manager.GetAPIReader(), Topology: options.Topology, RightsGrace: rightsGrace,
		ExternalSubnet: options.Topology.ExternalSubnet,
	}
	return reconciler.SetupWithManager(manager)
}

// sqlBackendKinds are the kinds of CloudNativePG the SQL reconcilers drive.
var sqlBackendKinds = []schema.GroupVersionKind{
	cnpg.GroupVersion.WithKind("Cluster"), cnpg.GroupVersion.WithKind("Database"),
	cnpg.GroupVersion.WithKind("Backup"), cnpg.GroupVersion.WithKind("ScheduledBackup"),
}

// sqlKindsOf are the kinds the SQL reconcilers need: those of the Barman Cloud plugin too, when
// the installation has a backup store.
func sqlKindsOf(config sql.Config) []schema.GroupVersionKind {
	if !config.BackupStore.Configured() {
		return sqlBackendKinds
	}
	return append(slices.Clone(sqlBackendKinds), cnpg.BarmanGroupVersion.WithKind("ObjectStore"))
}

// addSQLReconcilers registers the reconcilers of instances, databases and users. It fails, naming
// them, when the cluster lacks the kinds of CloudNativePG.
func addSQLReconcilers(manager ctrl.Manager, options Options) error {
	missing, err := missingKinds(manager, sqlKindsOf(options.SQL))
	if err != nil {
		return err
	}
	if len(missing) > 0 {
		return fmt.Errorf("the SQL backend is enabled but the cluster lacks these kinds, which CloudNativePG installs: %s",
			strings.Join(missing, ", "))
	}
	if options.SelfImage == "" {
		return errors.New("the SQL backend is enabled but the controller does not know the image of the front proxies")
	}
	kubeClient, apiReader := manager.GetClient(), manager.GetAPIReader()
	instances := &SQLInstanceReconciler{
		Client: kubeClient, APIReader: apiReader, Topology: options.Topology, SQL: options.SQL, RightsGrace: rightsGrace,
		SelfImage: options.SelfImage, SelfImagePullPolicy: options.SelfImagePullPolicy, PlatformNamespace: options.Namespace,
	}
	if err := instances.SetupWithManager(manager); err != nil {
		return err
	}
	runs := &SQLBackupRunReconciler{Client: kubeClient, APIReader: apiReader, SQL: options.SQL, RightsGrace: rightsGrace}
	if err := runs.SetupWithManager(manager); err != nil {
		return err
	}
	if err := (&SQLDatabaseReconciler{Client: kubeClient, APIReader: apiReader, RightsGrace: rightsGrace}).SetupWithManager(manager); err != nil {
		return err
	}
	return (&SQLUserReconciler{Client: kubeClient, APIReader: apiReader, RightsGrace: rightsGrace}).SetupWithManager(manager)
}

// backendKinds are the third-party kinds the networking reconcilers drive.
var backendKinds = []schema.GroupVersionKind{
	kubeovn.GroupVersion.WithKind("Vpc"), kubeovn.GroupVersion.WithKind("Subnet"), kubeovn.GroupVersion.WithKind("SecurityGroup"),
	kubeovn.GroupVersion.WithKind("VpcNatGateway"), kubeovn.GroupVersion.WithKind("IptablesEIP"),
	kubeovn.GroupVersion.WithKind("IptablesSnatRule"), kubeovn.GroupVersion.WithKind("IptablesFIPRule"),
	kubeovn.GroupVersion.WithKind("Vip"), nad.GroupVersion.WithKind("NetworkAttachmentDefinition"),
}

// addNetworkReconcilers registers the reconcilers of the network backend. It fails, naming
// them, when the cluster lacks kinds the backend is made of: a controller told to use a
// backend that is not installed must not report itself ready.
func addNetworkReconcilers(manager ctrl.Manager, options Options) error {
	topology, settle := options.Topology, options.SecurityGroupSettle
	if settle == 0 {
		settle = DefaultSettle
	}
	missing, err := missingKinds(manager, backendKinds)
	if err != nil {
		return err
	}
	if len(missing) > 0 {
		return fmt.Errorf("the network backend is enabled but the cluster lacks these kinds: %s", strings.Join(missing, ", "))
	}
	kubeClient := manager.GetClient()
	network := &NetworkReconciler{
		Client: kubeClient, APIReader: manager.GetAPIReader(), Topology: topology, ExternalSubnet: topology.ExternalSubnet,
		NewID: appcompute.RandomID, Now: time.Now, Settle: settle,
	}
	if err := network.SetupWithManager(manager); err != nil {
		return err
	}
	subnetwork := &SubnetworkReconciler{Client: kubeClient, ExternalSubnet: topology.ExternalSubnet, DNSServers: topology.EffectiveDNSServers()}
	if err := subnetwork.SetupWithManager(manager); err != nil {
		return err
	}
	if err := (&RouterReconciler{Client: kubeClient, ExternalSubnet: topology.ExternalSubnet}).SetupWithManager(manager); err != nil {
		return err
	}
	addresses := &AddressReconciler{Client: kubeClient, APIReader: manager.GetAPIReader(), Topology: topology, ExternalSubnet: topology.ExternalSubnet}
	if err := addresses.SetupWithManager(manager); err != nil {
		return err
	}
	return addPrivateServicesAccess(manager, topology)
}

// addPrivateServicesAccess registers the reconcilers of global addresses, Service Networking
// connections and producer subnetworks.
func addPrivateServicesAccess(manager ctrl.Manager, topology compute.Topology) error {
	kubeClient, apiReader := manager.GetClient(), manager.GetAPIReader()
	if err := (&GlobalAddressReconciler{Client: kubeClient, APIReader: apiReader, Topology: topology}).SetupWithManager(manager); err != nil {
		return err
	}
	if err := (&ConnectionReconciler{Client: kubeClient, APIReader: apiReader, Topology: topology}).SetupWithManager(manager); err != nil {
		return err
	}
	return (&ProducerSubnetworkReconciler{Client: kubeClient, APIReader: apiReader}).SetupWithManager(manager)
}
