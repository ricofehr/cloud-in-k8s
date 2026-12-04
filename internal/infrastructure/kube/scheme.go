// Package kube groups the platform's Kubernetes adapters.
package kube

import (
	"k8s.io/apimachinery/pkg/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"

	"github.com/ricofehr/gcp-in-k8s/internal/infrastructure/kube/apis/v1alpha1"
)

// NewScheme returns a scheme knowing the built-in and the platform resources.
func NewScheme() *runtime.Scheme {
	scheme := runtime.NewScheme()
	// Registering built-in and generated types cannot fail.
	_ = clientgoscheme.AddToScheme(scheme)
	_ = v1alpha1.AddToScheme(scheme)
	return scheme
}
