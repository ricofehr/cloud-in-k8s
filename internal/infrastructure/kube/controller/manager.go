package controller

import (
	"net/http"

	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/rest"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/config"
	"sigs.k8s.io/controller-runtime/pkg/healthz"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"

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
