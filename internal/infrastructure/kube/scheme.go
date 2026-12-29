// Package kube groups the platform's Kubernetes adapters.
package kube

import (
	"k8s.io/apimachinery/pkg/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"

	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/apis/cdi"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/apis/cnpg"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/apis/kubeovn"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/apis/kubevirt"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/apis/nad"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/apis/v1alpha1"
)

// NewScheme returns a scheme knowing the built-in resources, the platform's own and the
// third-party kinds of the network, compute and SQL backends.
func NewScheme() *runtime.Scheme {
	scheme := runtime.NewScheme()
	// Registering built-in and generated types cannot fail.
	_ = clientgoscheme.AddToScheme(scheme)
	_ = v1alpha1.AddToScheme(scheme)
	_ = kubeovn.AddToScheme(scheme)
	_ = nad.AddToScheme(scheme)
	_ = cdi.AddToScheme(scheme)
	_ = cnpg.AddToScheme(scheme)
	_ = kubevirt.AddToScheme(scheme)
	return scheme
}
