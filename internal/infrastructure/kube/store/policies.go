package store

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	appiam "github.com/ricofehr/cloud-in-k8s/internal/application/iam"
	"github.com/ricofehr/cloud-in-k8s/internal/domain/apierror"
	domain "github.com/ricofehr/cloud-in-k8s/internal/domain/iam"
	"github.com/ricofehr/cloud-in-k8s/internal/domain/resourcemanager"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/apis/v1alpha1"
)

// Policies stores IAM policies as IAMPolicy resources: one per project namespace, and in the
// platform namespace the organization policy and one policy per folder.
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

func (s *Policies) GetOrganization(ctx context.Context) (domain.Policy, error) {
	declared, err := s.GetDeclared(ctx)
	return declared.Policy, err
}

// GetDeclared returns the organization policy and the federated administrators the bootstrap
// recorded on it; an installation without that policy yet has an empty one.
func (s *Policies) GetDeclared(ctx context.Context) (appiam.DeclaredPolicy, error) {
	object := &v1alpha1.IAMPolicy{}
	if err := s.Client.Get(ctx, s.organizationKey(), object); err != nil {
		if apierrors.IsNotFound(err) {
			return appiam.DeclaredPolicy{}, nil
		}
		return appiam.DeclaredPolicy{}, mapError(err, organizationPolicy)
	}
	return toDeclared(object)
}

// EnsureAdmin creates the organization policy unless one exists already.
func (s *Policies) EnsureAdmin(ctx context.Context, policy domain.Policy) error {
	object := &v1alpha1.IAMPolicy{
		ObjectMeta: metav1.ObjectMeta{Namespace: s.PlatformNamespace, Name: v1alpha1.PlatformPolicyName},
		Spec:       policySpec(policy),
	}
	if err := s.Client.Create(ctx, object); err != nil && !apierrors.IsAlreadyExists(err) {
		return mapError(err, organizationPolicy)
	}
	return nil
}

// SetOrganization replaces the organization policy, creating it when there is none, and keeps
// the declared administrators recorded on it. As for a project policy, a write based on a stale
// read is refused.
func (s *Policies) SetOrganization(ctx context.Context, policy domain.Policy) (domain.Policy, error) {
	return s.writeOrganization(ctx, policy, nil)
}

// SetDeclared replaces the organization policy and records the declared administrators on it,
// in one write.
func (s *Policies) SetDeclared(ctx context.Context, declared appiam.DeclaredPolicy) (domain.Policy, error) {
	recorded, err := json.Marshal(declared.Declared)
	if err != nil {
		return domain.Policy{}, err
	}
	return s.writeOrganization(ctx, declared.Policy, func(object *v1alpha1.IAMPolicy) {
		metav1.SetMetaDataAnnotation(&object.ObjectMeta, v1alpha1.DeclaredAdministratorsAnnotation, string(recorded))
	})
}

func (s *Policies) writeOrganization(ctx context.Context, policy domain.Policy, annotate func(*v1alpha1.IAMPolicy)) (domain.Policy, error) {
	object := &v1alpha1.IAMPolicy{}
	key := s.organizationKey()
	err := s.Client.Get(ctx, key, object)
	switch {
	case apierrors.IsNotFound(err) && policy.Etag == "":
		object = &v1alpha1.IAMPolicy{ObjectMeta: metav1.ObjectMeta{Namespace: key.Namespace, Name: key.Name}, Spec: policySpec(policy)}
		if annotate != nil {
			annotate(object)
		}
		if err := s.Client.Create(ctx, object); err != nil {
			return domain.Policy{}, mapError(err, organizationPolicy)
		}
		return toPolicy(object), nil
	case apierrors.IsNotFound(err) || (err == nil && policy.Etag != "" && policy.Etag != etagOf(object)):
		return domain.Policy{}, apierror.New(apierror.Aborted, "the organization policy changed since it was read, read it again and retry")
	case err != nil:
		return domain.Policy{}, mapError(err, organizationPolicy)
	}
	object.Spec = policySpec(policy)
	if annotate != nil {
		annotate(object)
	}
	if err := s.Client.Update(ctx, object); err != nil {
		return domain.Policy{}, mapError(err, organizationPolicy)
	}
	return toPolicy(object), nil
}

func (s *Policies) organizationKey() client.ObjectKey {
	return client.ObjectKey{Namespace: s.PlatformNamespace, Name: v1alpha1.PlatformPolicyName}
}

// GetFolder returns the policy of a folder.
func (s *Policies) GetFolder(ctx context.Context, folderID string) (domain.Policy, error) {
	object, err := s.getFolder(ctx, folderID)
	if err != nil {
		return domain.Policy{}, err
	}
	return toPolicy(object), nil
}

// SetFolder replaces the policy of a folder; a write based on a stale read is refused.
func (s *Policies) SetFolder(ctx context.Context, folderID string, policy domain.Policy) (domain.Policy, error) {
	object, err := s.getFolder(ctx, folderID)
	if err != nil {
		return domain.Policy{}, err
	}
	if policy.Etag != "" && policy.Etag != etagOf(object) {
		return domain.Policy{}, apierror.New(apierror.Aborted,
			"the policy of %s changed since it was read, read it again and retry", folderLabel(folderID))
	}
	object.Spec = policySpec(policy)
	if err := s.Client.Update(ctx, object); err != nil {
		return domain.Policy{}, mapError(err, "the policy of "+folderLabel(folderID))
	}
	return toPolicy(object), nil
}

// ListFolders returns the policies of every folder, by folder id, read in one request.
func (s *Policies) ListFolders(ctx context.Context) (map[string]domain.Policy, error) {
	list := &v1alpha1.IAMPolicyList{}
	if err := s.Client.List(ctx, list, client.InNamespace(s.PlatformNamespace),
		client.MatchingLabels{v1alpha1.PolicyOfLabel: v1alpha1.PolicyOfFolder}); err != nil {
		return nil, mapError(err, "folder policies")
	}
	policies := make(map[string]domain.Policy, len(list.Items))
	for i := range list.Items {
		if folderID, ok := strings.CutPrefix(list.Items[i].Name, v1alpha1.FolderPolicyPrefix); ok {
			policies[folderID] = toPolicy(&list.Items[i])
		}
	}
	return policies, nil
}

func (s *Policies) getFolder(ctx context.Context, folderID string) (*v1alpha1.IAMPolicy, error) {
	if !resourcemanager.ValidNumericID(folderID) {
		return nil, notFound(folderLabel(folderID))
	}
	object := &v1alpha1.IAMPolicy{}
	key := client.ObjectKey{Namespace: s.PlatformNamespace, Name: v1alpha1.FolderPolicyPrefix + folderID}
	if err := s.Client.Get(ctx, key, object); err != nil {
		return nil, mapError(err, folderLabel(folderID))
	}
	return object, nil
}

// folderPolicy returns the empty policy of a new folder, owned by it so that the cluster
// deletes it with the folder.
func (s *Policies) folderPolicy(folder *v1alpha1.Folder) *v1alpha1.IAMPolicy {
	return &v1alpha1.IAMPolicy{ObjectMeta: metav1.ObjectMeta{
		Namespace: s.PlatformNamespace, Name: v1alpha1.FolderPolicyPrefix + folder.Name,
		Labels: map[string]string{v1alpha1.PolicyOfLabel: v1alpha1.PolicyOfFolder},
		OwnerReferences: []metav1.OwnerReference{{
			APIVersion: v1alpha1.GroupVersion.String(), Kind: "Folder", Name: folder.Name, UID: folder.UID,
		}},
	}}
}

func toDeclared(object *v1alpha1.IAMPolicy) (appiam.DeclaredPolicy, error) {
	declared := appiam.DeclaredPolicy{Policy: toPolicy(object)}
	recorded, found := object.Annotations[v1alpha1.DeclaredAdministratorsAnnotation]
	if !found {
		return declared, nil
	}
	if err := json.Unmarshal([]byte(recorded), &declared.Declared); err != nil {
		return appiam.DeclaredPolicy{}, apierror.Wrap(apierror.Unavailable, err, "the declared administrators of the organization policy are unreadable")
	}
	declared.Recorded = true
	return declared, nil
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

const organizationPolicy = "the organization policy"

func folderLabel(folderID string) string { return fmt.Sprintf("folder %q", folderID) }

func etagOf(object *v1alpha1.IAMPolicy) string { return resourceEtag(object) }

// resourceEtag is the etag of a stored object: its resource version, which changes on every write.
func resourceEtag(object client.Object) string {
	return base64.StdEncoding.EncodeToString([]byte(object.GetResourceVersion()))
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
