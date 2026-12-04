package controller

import (
	"fmt"
	"net/http"
	"strings"
	"time"

	apimeta "k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/runtime/schema"

	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/rest"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/config"
	"sigs.k8s.io/controller-runtime/pkg/healthz"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"

	appcompute "github.com/ricofehr/gcp-in-k8s/internal/application/compute"
	"github.com/ricofehr/gcp-in-k8s/internal/domain/compute"
	"github.com/ricofehr/gcp-in-k8s/internal/infrastructure/kube/apis/kubeovn"
	"github.com/ricofehr/gcp-in-k8s/internal/infrastructure/kube/apis/nad"
	"github.com/ricofehr/gcp-in-k8s/internal/infrastructure/kube/apis/v1alpha1"
)

const (
	leaderElectionID = "gcp-in-k8s-controller"
	disabledAddress  = "0"
)

// Options configures the controller manager.
type Options struct {
	Scheme *runtime.Scheme
	// Namespace is the platform namespace, where the leader election lease lives.
	Namespace string
	// HealthAddress is the listen address of the liveness and readiness endpoints; empty disables them.
	HealthAddress string
	LeaderElect   bool
	// Topology says how the installation's networks are backed; without a network backend the
	// networking reconcilers do not run.
	Topology compute.Topology
	// SecurityGroupSettle is how long a security group's report must stay unchanged before its
	// rules count as in force; zero means the default.
	SecurityGroupSettle time.Duration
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
	manager, err := ctrl.NewManager(restConfig, ctrl.Options{
		Scheme:                  options.Scheme,
		Metrics:                 metricsserver.Options{BindAddress: disabledAddress},
		HealthProbeBindAddress:  healthAddress,
		LeaderElection:          options.LeaderElect,
		LeaderElectionID:        leaderElectionID,
		LeaderElectionNamespace: options.Namespace,
		Controller:              config.Controller{SkipNameValidation: &options.AllowDuplicateNames},
	})
	if err != nil {
		return nil, err
	}
	if err := (&ProjectReconciler{Client: manager.GetClient(), APIReader: manager.GetAPIReader()}).SetupWithManager(manager); err != nil {
		return nil, err
	}
	if options.Topology.NetworkBackend {
		if err := addNetworkReconcilers(manager, options); err != nil {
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

// backendKinds are the third-party kinds the networking reconcilers drive.
var backendKinds = []schema.GroupVersionKind{
	kubeovn.GroupVersion.WithKind("Vpc"), kubeovn.GroupVersion.WithKind("Subnet"), kubeovn.GroupVersion.WithKind("SecurityGroup"),
	kubeovn.GroupVersion.WithKind("VpcNatGateway"), kubeovn.GroupVersion.WithKind("IptablesEIP"),
	kubeovn.GroupVersion.WithKind("IptablesSnatRule"), nad.GroupVersion.WithKind("NetworkAttachmentDefinition"),
}

// addNetworkReconcilers registers the reconcilers of the network backend. It fails, naming
// them, when the cluster lacks kinds the backend is made of: a controller told to use a
// backend that is not installed must not report itself ready.
func addNetworkReconcilers(manager ctrl.Manager, options Options) error {
	topology, settle := options.Topology, options.SecurityGroupSettle
	if settle == 0 {
		settle = DefaultSettle
	}
	var missing []string
	for _, kind := range backendKinds {
		if _, err := manager.GetRESTMapper().RESTMapping(kind.GroupKind(), kind.Version); err != nil {
			if !apimeta.IsNoMatchError(err) {
				return err
			}
			missing = append(missing, kind.GroupVersion().String()+" "+kind.Kind)
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("the network backend is enabled but the cluster lacks these kinds: %s", strings.Join(missing, ", "))
	}
	kubeClient := manager.GetClient()
	network := &NetworkReconciler{Client: kubeClient, Topology: topology, NewID: appcompute.RandomID, Now: time.Now, Settle: settle}
	if err := network.SetupWithManager(manager); err != nil {
		return err
	}
	if err := (&SubnetworkReconciler{Client: kubeClient, ExternalSubnet: topology.ExternalSubnet}).SetupWithManager(manager); err != nil {
		return err
	}
	return (&RouterReconciler{Client: kubeClient, ExternalSubnet: topology.ExternalSubnet}).SetupWithManager(manager)
}
