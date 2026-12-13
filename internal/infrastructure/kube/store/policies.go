package store

import (
	"context"
	"encoding/base64"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/ricofehr/cloud-in-k8s/internal/domain/apierror"
	domain "github.com/ricofehr/cloud-in-k8s/internal/domain/iam"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/apis/v1alpha1"
)

// Policies stores IAM policies as IAMPolicy resources: one per project namespace, plus the
// administrator policy in the platform namespace.
type Policies struct {
	Client client.Client
	// PlatformNamespace is the namespace the platform itself runs in.
	PlatformNamespace string
}

func (s *Policies) Get(ctx context.Context, projectID string) (domain.Policy, error) {
	object, err := s.get(ctx, projectID)
	if err != nil {
		return domain.Policy{}, err
	}
	return toPolicy(object), nil
}

// Set replaces a project policy. The etag is the object's resource version, so a write based on
// a stale read is refused either here or by the API server.
func (s *Policies) Set(ctx context.Context, projectID string, policy domain.Policy) (domain.Policy, error) {
	object, err := s.get(ctx, projectID)
	if err != nil {
		return domain.Policy{}, err
	}
	if policy.Etag != "" && policy.Etag != etagOf(object) {
		return domain.Policy{}, apierror.New(apierror.Aborted,
			"the policy of %s changed since it was read, read it again and retry", projectLabel(projectID))
	}
	object.Spec = policySpec(policy)
	if err := s.Client.Update(ctx, object); err != nil {
		return domain.Policy{}, mapError(err, "the policy of "+projectLabel(projectID))
	}
	return toPolicy(object), nil
}

func (s *Policies) GetAdmin(ctx context.Context) (domain.Policy, error) {
	object := &v1alpha1.IAMPolicy{}
	key := client.ObjectKey{Namespace: s.PlatformNamespace, Name: v1alpha1.PlatformPolicyName}
	if err := s.Client.Get(ctx, key, object); err != nil {
		if apierrors.IsNotFound(err) {
			return domain.Policy{}, nil
		}
		return domain.Policy{}, mapError(err, "the platform policy")
	}
	return toPolicy(object), nil
}

// EnsureAdmin creates the administrator policy unless one exists already.
func (s *Policies) EnsureAdmin(ctx context.Context, policy domain.Policy) error {
	object := &v1alpha1.IAMPolicy{
		ObjectMeta: metav1.ObjectMeta{Namespace: s.PlatformNamespace, Name: v1alpha1.PlatformPolicyName},
		Spec:       policySpec(policy),
	}
	if err := s.Client.Create(ctx, object); err != nil && !apierrors.IsAlreadyExists(err) {
		return mapError(err, "the platform policy")
	}
	return nil
}

// SetAdmin replaces the administrator policy, creating it when there is none. As for a project
// policy, a write based on a stale read is refused.
func (s *Policies) SetAdmin(ctx context.Context, policy domain.Policy) (domain.Policy, error) {
	object := &v1alpha1.IAMPolicy{}
	key := client.ObjectKey{Namespace: s.PlatformNamespace, Name: v1alpha1.PlatformPolicyName}
	err := s.Client.Get(ctx, key, object)
	switch {
	case apierrors.IsNotFound(err) && policy.Etag == "":
		object = &v1alpha1.IAMPolicy{ObjectMeta: metav1.ObjectMeta{Namespace: key.Namespace, Name: key.Name}, Spec: policySpec(policy)}
		if err := s.Client.Create(ctx, object); err != nil {
			return domain.Policy{}, mapError(err, "the platform policy")
		}
		return toPolicy(object), nil
	case apierrors.IsNotFound(err) || (err == nil && policy.Etag != "" && policy.Etag != etagOf(object)):
		return domain.Policy{}, apierror.New(apierror.Aborted, "the platform policy changed since it was read, read it again and retry")
	case err != nil:
		return domain.Policy{}, mapError(err, "the platform policy")
	}
	object.Spec = policySpec(policy)
	if err := s.Client.Update(ctx, object); err != nil {
		return domain.Policy{}, mapError(err, "the platform policy")
	}
	return toPolicy(object), nil
}

func (s *Policies) get(ctx context.Context, projectID string) (*v1alpha1.IAMPolicy, error) {
	if !validNames(projectID) {
		return nil, notFound(projectLabel(projectID))
	}
	object := &v1alpha1.IAMPolicy{}
	key := client.ObjectKey{Namespace: v1alpha1.ProjectNamespace(projectID), Name: v1alpha1.ProjectPolicyName}
	if err := s.Client.Get(ctx, key, object); err != nil {
		return nil, mapError(err, projectLabel(projectID))
	}
	return object, nil
}

func etagOf(object *v1alpha1.IAMPolicy) string {
	return base64.StdEncoding.EncodeToString([]byte(object.ResourceVersion))
}

func policySpec(policy domain.Policy) v1alpha1.IAMPolicySpec {
	bindings := make([]v1alpha1.PolicyBinding, 0, len(policy.Bindings))
	for _, binding := range policy.Bindings {
		bindings = append(bindings, v1alpha1.PolicyBinding{Role: binding.Role, Members: binding.Members})
	}
	return v1alpha1.IAMPolicySpec{Bindings: bindings, MemberIDs: policy.MemberIDs}
}

func toPolicy(object *v1alpha1.IAMPolicy) domain.Policy {
	bindings := make([]domain.Binding, 0, len(object.Spec.Bindings))
	for _, binding := range object.Spec.Bindings {
		bindings = append(bindings, domain.Binding{Role: binding.Role, Members: binding.Members})
	}
	return domain.Policy{Bindings: bindings, MemberIDs: object.Spec.MemberIDs, Etag: etagOf(object)}
}
