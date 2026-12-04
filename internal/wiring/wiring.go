// Package wiring assembles the platform's components from their adapters. It is the one place
// that knows every concrete type.
package wiring

import (
	"context"
	"net/http"
	"strings"
	"time"

	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/ricofehr/gcp-in-k8s/internal/application/auth"
	"github.com/ricofehr/gcp-in-k8s/internal/application/bootstrap"
	appiam "github.com/ricofehr/gcp-in-k8s/internal/application/iam"
	"github.com/ricofehr/gcp-in-k8s/internal/application/resourcemanager"
	"github.com/ricofehr/gcp-in-k8s/internal/infrastructure/httpapi"
	"github.com/ricofehr/gcp-in-k8s/internal/infrastructure/httpapi/crmv1"
	"github.com/ricofehr/gcp-in-k8s/internal/infrastructure/httpapi/iamv1"
	"github.com/ricofehr/gcp-in-k8s/internal/infrastructure/kube/apis/v1alpha1"
	"github.com/ricofehr/gcp-in-k8s/internal/infrastructure/kube/store"
	"github.com/ricofehr/gcp-in-k8s/internal/infrastructure/token"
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
	return &httpapi.Router{
		Services: map[string]http.Handler{
			iamv1.ServiceName: &iamv1.Handler{IAM: iamService},
			crmv1.ServiceName: &crmv1.Handler{Projects: projects, IAM: iamService},
		},
		Authenticator: authentication,
		Ready:         ClusterReachable(kubeClient),
	}, nil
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
