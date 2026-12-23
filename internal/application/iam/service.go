package iam

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"math/big"
	"slices"
	"strings"
	"time"

	"github.com/ricofehr/cloud-in-k8s/internal/application/auth"
	"github.com/ricofehr/cloud-in-k8s/internal/domain/apierror"
	domain "github.com/ricofehr/cloud-in-k8s/internal/domain/iam"
)

// AnyProject is the wildcard Google clients use when the project is implied by the account email.
const AnyProject = "-"

// ServiceAccountStore persists service accounts.
type ServiceAccountStore interface {
	Create(ctx context.Context, account domain.ServiceAccount) (domain.ServiceAccount, error)
	Get(ctx context.Context, projectID, accountID string) (domain.ServiceAccount, error)
	List(ctx context.Context, projectID string) ([]domain.ServiceAccount, error)
	// Update applies mutate to the stored account and writes the result back, refusing with
	// ABORTED when the account changed in between, so no concurrent change is ever overwritten.
	Update(ctx context.Context, projectID, accountID string, mutate func(*domain.ServiceAccount) error) (domain.ServiceAccount, error)
	Delete(ctx context.Context, projectID, accountID string) error
}

// KeyStore persists the public half of service account keys.
type KeyStore interface {
	Create(ctx context.Context, key domain.Key) (domain.Key, error)
	Get(ctx context.Context, projectID, accountID, keyID string) (domain.Key, error)
	List(ctx context.Context, projectID, accountID string) ([]domain.Key, error)
	Delete(ctx context.Context, projectID, accountID, keyID string) error
}

// GeneratedKey is a freshly generated key pair.
type GeneratedKey struct {
	ID             string
	PrivateKeyPEM  []byte
	CertificatePEM []byte
	ValidAfter     time.Time
	ValidBefore    time.Time
}

// KeyGenerator creates key pairs for service accounts.
type KeyGenerator interface {
	Generate(email string, now time.Time) (GeneratedKey, error)
}

// WorkforcePoolGetter reads a workforce pool, to pin the federated members of a policy to it.
type WorkforcePoolGetter interface {
	Get(ctx context.Context, poolID string) (domain.WorkforcePool, error)
}

// AdministratorRoles are the roles the platform-wide administrator policy grants to the
// platform administrators: every permission on every project, and the creation of projects.
var AdministratorRoles = []string{"roles/owner", "roles/resourcemanager.projectCreator"}

// Service implements the IAM use cases. Every method checks the caller's permission first.
type Service struct {
	Accounts   ServiceAccountStore
	Keys       KeyStore
	Policies   PolicyStore
	Pools      WorkforcePoolGetter
	Authorizer *Authorizer
	Generator  KeyGenerator
	// TokenURL is written into key files as token_uri.
	TokenURL string
	Now      func() time.Time
}

// CreateServiceAccount adds a service account to a project.
func (s *Service) CreateServiceAccount(ctx context.Context, caller auth.Principal, account domain.ServiceAccount) (domain.ServiceAccount, error) {
	if err := s.Authorizer.Require(ctx, caller, account.ProjectID, domain.PermServiceAccountsCreate); err != nil {
		return domain.ServiceAccount{}, err
	}
	if err := account.Validate(); err != nil {
		return domain.ServiceAccount{}, err
	}
	uniqueID, err := newUniqueID()
	if err != nil {
		return domain.ServiceAccount{}, err
	}
	account.UniqueID = uniqueID
	account.Disabled = false
	return s.Accounts.Create(ctx, account)
}

// EnsureServiceAccount returns the account, creating it when missing, without a permission
// check. It serves the platform bootstrap, which runs before any caller can be authorized.
func (s *Service) EnsureServiceAccount(ctx context.Context, account domain.ServiceAccount) (domain.ServiceAccount, error) {
	existing, err := s.Accounts.Get(ctx, account.ProjectID, account.AccountID)
	if err == nil || !apierror.Is(err, apierror.NotFound) {
		return existing, err
	}
	uniqueID, err := newUniqueID()
	if err != nil {
		return domain.ServiceAccount{}, err
	}
	account.UniqueID = uniqueID
	return s.Accounts.Create(ctx, account)
}

// GetServiceAccount returns one service account, addressed by email or unique id.
func (s *Service) GetServiceAccount(ctx context.Context, caller auth.Principal, projectID, ref string) (domain.ServiceAccount, error) {
	return s.authorizedAccount(ctx, caller, projectID, ref, domain.PermServiceAccountsGet)
}

// ListServiceAccounts returns the service accounts of a project, ordered by account id.
func (s *Service) ListServiceAccounts(ctx context.Context, caller auth.Principal, projectID string) ([]domain.ServiceAccount, error) {
	if err := s.Authorizer.Require(ctx, caller, projectID, domain.PermServiceAccountsList); err != nil {
		return nil, err
	}
	accounts, err := s.Accounts.List(ctx, projectID)
	if err != nil {
		return nil, err
	}
	slices.SortFunc(accounts, func(a, b domain.ServiceAccount) int { return strings.Compare(a.AccountID, b.AccountID) })
	return accounts, nil
}

// ServiceAccountPatch carries the fields of a service account a caller may change; nil keeps a field.
type ServiceAccountPatch struct {
	DisplayName *string
	Description *string
}

// PatchServiceAccount changes the display name and description of a service account.
func (s *Service) PatchServiceAccount(ctx context.Context, caller auth.Principal, projectID, ref string, patch ServiceAccountPatch) (domain.ServiceAccount, error) {
	account, err := s.authorizedAccount(ctx, caller, projectID, ref, domain.PermServiceAccountsUpdate)
	if err != nil {
		return domain.ServiceAccount{}, err
	}
	return s.Accounts.Update(ctx, account.ProjectID, account.AccountID, func(stored *domain.ServiceAccount) error {
		if patch.DisplayName != nil {
			stored.DisplayName = *patch.DisplayName
		}
		if patch.Description != nil {
			stored.Description = *patch.Description
		}
		return stored.Validate()
	})
}

// SetServiceAccountDisabled disables or enables a service account.
func (s *Service) SetServiceAccountDisabled(ctx context.Context, caller auth.Principal, projectID, ref string, disabled bool) error {
	permission := domain.PermServiceAccountsEnable
	if disabled {
		permission = domain.PermServiceAccountsDisable
	}
	account, err := s.authorizedAccount(ctx, caller, projectID, ref, permission)
	if err != nil {
		return err
	}
	_, err = s.Accounts.Update(ctx, account.ProjectID, account.AccountID, func(stored *domain.ServiceAccount) error {
		stored.Disabled = disabled
		return nil
	})
	return err
}

// DeleteServiceAccount removes a service account and all its keys.
func (s *Service) DeleteServiceAccount(ctx context.Context, caller auth.Principal, projectID, ref string) error {
	account, err := s.authorizedAccount(ctx, caller, projectID, ref, domain.PermServiceAccountsDelete)
	if err != nil {
		return err
	}
	keys, err := s.Keys.List(ctx, account.ProjectID, account.AccountID)
	if err != nil {
		return err
	}
	for _, key := range keys {
		if err := s.Keys.Delete(ctx, key.ProjectID, key.AccountID, key.ID); err != nil && !apierror.Is(err, apierror.NotFound) {
			return err
		}
	}
	return s.Accounts.Delete(ctx, account.ProjectID, account.AccountID)
}

// CreatedKey is a new key together with its key file, which exists only in this value.
type CreatedKey struct {
	Key     domain.Key
	KeyFile []byte
}

// CreateKey generates a key for a service account and returns its key file once.
func (s *Service) CreateKey(ctx context.Context, caller auth.Principal, projectID, ref string) (CreatedKey, error) {
	account, err := s.authorizedAccount(ctx, caller, projectID, ref, domain.PermServiceAccountKeysCreate)
	if err != nil {
		return CreatedKey{}, err
	}
	return s.IssueKey(ctx, account)
}

// IssueKey generates a key for an account without a permission check. It serves CreateKey and
// the platform bootstrap, which runs before any caller can be authorized.
func (s *Service) IssueKey(ctx context.Context, account domain.ServiceAccount) (CreatedKey, error) {
	existing, err := s.Keys.List(ctx, account.ProjectID, account.AccountID)
	if err != nil {
		return CreatedKey{}, err
	}
	if len(existing) >= domain.MaxKeysPerAccount {
		return CreatedKey{}, apierror.New(apierror.ResourceExhausted,
			"service account %s already has %d keys", account.Email(), domain.MaxKeysPerAccount)
	}
	generated, err := s.Generator.Generate(account.Email(), s.Now())
	if err != nil {
		return CreatedKey{}, err
	}
	keyFile, err := json.MarshalIndent(keyFile{
		Type:           "service_account",
		ProjectID:      account.ProjectID,
		PrivateKeyID:   generated.ID,
		PrivateKey:     string(generated.PrivateKeyPEM),
		ClientEmail:    account.Email(),
		ClientID:       account.UniqueID,
		TokenURI:       s.TokenURL,
		UniverseDomain: "googleapis.com",
	}, "", "  ")
	if err != nil {
		return CreatedKey{}, err
	}
	key, err := s.Keys.Create(ctx, domain.Key{
		ProjectID: account.ProjectID, AccountID: account.AccountID, AccountUniqueID: account.UniqueID, ID: generated.ID,
		CertificatePEM: generated.CertificatePEM, ValidAfter: generated.ValidAfter, ValidBefore: generated.ValidBefore,
	})
	if err != nil {
		return CreatedKey{}, err
	}
	return CreatedKey{Key: key, KeyFile: keyFile}, nil
}

// keyFile is the Google service account key file format.
type keyFile struct {
	Type           string `json:"type"`
	ProjectID      string `json:"project_id"`
	PrivateKeyID   string `json:"private_key_id"`
	PrivateKey     string `json:"private_key"`
	ClientEmail    string `json:"client_email"`
	ClientID       string `json:"client_id"`
	TokenURI       string `json:"token_uri"`
	UniverseDomain string `json:"universe_domain"`
}

// GetKey returns the public description of one key.
func (s *Service) GetKey(ctx context.Context, caller auth.Principal, projectID, ref, keyID string) (domain.Key, error) {
	account, err := s.authorizedAccount(ctx, caller, projectID, ref, domain.PermServiceAccountKeysGet)
	if err != nil {
		return domain.Key{}, err
	}
	return s.Keys.Get(ctx, account.ProjectID, account.AccountID, keyID)
}

// ListKeys returns the keys of a service account, ordered by key id.
func (s *Service) ListKeys(ctx context.Context, caller auth.Principal, projectID, ref string) ([]domain.Key, error) {
	account, err := s.authorizedAccount(ctx, caller, projectID, ref, domain.PermServiceAccountKeysList)
	if err != nil {
		return nil, err
	}
	keys, err := s.Keys.List(ctx, account.ProjectID, account.AccountID)
	if err != nil {
		return nil, err
	}
	slices.SortFunc(keys, func(a, b domain.Key) int { return strings.Compare(a.ID, b.ID) })
	return keys, nil
}

// DeleteKey removes a key; credentials derived from it stop working.
func (s *Service) DeleteKey(ctx context.Context, caller auth.Principal, projectID, ref, keyID string) error {
	account, err := s.authorizedAccount(ctx, caller, projectID, ref, domain.PermServiceAccountKeysDelete)
	if err != nil {
		return err
	}
	return s.Keys.Delete(ctx, account.ProjectID, account.AccountID, keyID)
}

// GetPolicy returns the IAM policy of a project.
func (s *Service) GetPolicy(ctx context.Context, caller auth.Principal, projectID string) (domain.Policy, error) {
	if err := s.Authorizer.Require(ctx, caller, projectID, domain.PermProjectsGetIAMPolicy); err != nil {
		return domain.Policy{}, err
	}
	return s.Policies.Get(ctx, projectID)
}

// SetPolicy replaces the IAM policy of a project.
func (s *Service) SetPolicy(ctx context.Context, caller auth.Principal, projectID string, policy domain.Policy) (domain.Policy, error) {
	if err := s.Authorizer.Require(ctx, caller, projectID, domain.PermProjectsSetIAMPolicy); err != nil {
		return domain.Policy{}, err
	}
	if err := policy.Validate(); err != nil {
		return domain.Policy{}, err
	}
	current, err := s.Policies.Get(ctx, projectID)
	if err != nil {
		return domain.Policy{}, err
	}
	if policy.MemberIDs, err = s.resolveMembers(ctx, policy, current); err != nil {
		return domain.Policy{}, err
	}
	return s.Policies.Set(ctx, projectID, policy)
}

// SetFederatedAdministrators binds the administrator service account, pinned to its unique id,
// and the declared federated members, each pinned to its pool, to the AdministratorRoles in the
// organization policy, and takes those roles away from the members it declared the previous
// time and no longer declares. Every other binding is left as it is, those made through the API
// included, and a member that keeps one keeps its pin. A member whose pool is not declared when it is read is
// left out, neither bound nor pinned: the policy is written with the others, and the error
// names each member left out. It has no permission check: it serves the platform bootstrap,
// which declares the administrators of the installation.
func (s *Service) SetFederatedAdministrators(ctx context.Context, admin domain.Identity, members []string) (domain.Policy, error) {
	current, err := s.Policies.GetDeclared(ctx)
	if err != nil {
		return domain.Policy{}, err
	}
	for _, member := range members {
		if _, federated := domain.WorkforcePoolOfMember(member); !federated {
			return domain.Policy{}, apierror.New(apierror.InvalidArgument,
				"administrator %q is not a principal:// or principalSet:// workforce member", member)
		}
	}
	previous := current.Declared
	if !current.Recorded {
		previous = federatedAdministrators(current.Policy)
	}
	// Declared administrators follow their declared pools: each is pinned to its pool as it
	// exists now, even one created again since the last run, and only to a pool that is declared
	// when it is read. Only the bootstrap creates a declared pool, and the API deletes no
	// declared pool and deletes any pool only by the UID it read, so the UID pinned here is that
	// of a pool the installation created. Other members keep their pin.
	granted, leftOut, held := []string{admin.Member()}, []error(nil), map[string]string{admin.Member(): admin.UniqueID}
	for _, member := range members {
		poolUID, refusal, err := s.pinDeclared(ctx, member)
		switch {
		case err != nil:
			return domain.Policy{}, err
		case refusal != nil:
			leftOut = append(leftOut, refusal)
		default:
			held[member] = poolUID
			granted = append(granted, member)
		}
	}
	revoked := slices.DeleteFunc(slices.Concat(previous, members), func(member string) bool { return slices.Contains(granted, member) })
	submitted := withAdministrators(current.Policy, granted, revoked)
	for member, uniqueID := range current.Policy.MemberIDs {
		if _, pinned := held[member]; !pinned {
			held[member] = uniqueID
		}
	}
	if err := submitted.Validate(); err != nil {
		return domain.Policy{}, err
	}
	if submitted.MemberIDs, err = s.resolveMembers(ctx, submitted, domain.Policy{MemberIDs: held}); err != nil {
		return domain.Policy{}, err
	}
	written, err := s.Policies.SetDeclared(ctx, DeclaredPolicy{Policy: submitted, Declared: slices.Clone(members), Recorded: true})
	if err != nil {
		return domain.Policy{}, err
	}
	return written, errors.Join(leftOut...)
}

// federatedAdministrators returns the federated members bound to an administrator role, which
// is what the bootstrap declared on an installation that did not record it: before it did,
// those bindings were the declared administrators exactly.
func federatedAdministrators(policy domain.Policy) []string {
	var members []string
	for _, binding := range policy.Bindings {
		if slices.Contains(AdministratorRoles, binding.Role) {
			for _, member := range binding.Members {
				if isFederatedMember(member) && !slices.Contains(members, member) {
					members = append(members, member)
				}
			}
		}
	}
	return members
}

// withAdministrators returns the bindings of the organization policy with revoked taken out of
// the AdministratorRoles and granted bound to them.
func withAdministrators(current domain.Policy, granted, revoked []string) domain.Policy {
	submitted := domain.Policy{Etag: current.Etag}
	bound := map[string]bool{}
	for _, binding := range current.Bindings {
		if slices.Contains(AdministratorRoles, binding.Role) {
			binding.Members = slices.DeleteFunc(slices.Clone(binding.Members), func(member string) bool {
				return slices.Contains(revoked, member) || slices.Contains(granted, member)
			})
			binding.Members = append(binding.Members, granted...)
			bound[binding.Role] = true
		}
		if len(binding.Members) > 0 {
			submitted.Bindings = append(submitted.Bindings, binding)
		}
	}
	for _, role := range AdministratorRoles {
		if !bound[role] && len(granted) > 0 {
			submitted.Bindings = append(submitted.Bindings, domain.Binding{Role: role, Members: slices.Clone(granted)})
		}
	}
	return submitted
}

// pinDeclared returns the UID of the pool of a declared administrator, which must be a pool the
// installation declares: a pool that does not exist, or one created through the API under the
// id of a declared one, gets no platform-wide right, and refusal says so. err is a failure to
// read the pool.
func (s *Service) pinDeclared(ctx context.Context, member string) (poolUID string, refusal, err error) {
	poolID, _ := domain.WorkforcePoolOfMember(member)
	pool, err := s.Pools.Get(ctx, poolID)
	switch {
	case apierror.Is(err, apierror.NotFound):
		return "", apierror.New(apierror.InvalidArgument, "workforce pool %s of member %q does not exist", poolID, member), nil
	case err != nil:
		return "", nil, err
	case !pool.Declared:
		return "", apierror.New(apierror.FailedPrecondition,
			"administrator %q: workforce pool %s is not declared by the installation", member, poolID), nil
	}
	return pool.UID, nil, nil
}

func isFederatedMember(member string) bool {
	_, federated := domain.WorkforcePoolOfMember(member)
	return federated
}

// resolveMembers pins every member of a submitted policy that can match a caller: a
// "serviceAccount:" member to its account, a "principal://" or "principalSet://" member to its
// workforce pool. A member the stored policy already holds keeps what it was granted to, so
// re-saving a policy never hands the roles of a deleted account or pool to a new one of the
// same name; a new member must name an account or a pool that exists.
func (s *Service) resolveMembers(ctx context.Context, submitted, current domain.Policy) (map[string]string, error) {
	resolved := map[string]string{}
	for _, binding := range submitted.Bindings {
		for _, member := range binding.Members {
			_, isServiceAccount := domain.ServiceAccountEmail(member)
			if _, done := resolved[member]; done || (!isServiceAccount && !isFederatedMember(member)) {
				continue
			}
			if grantedTo, held := current.MemberIDs[member]; held {
				resolved[member] = grantedTo
				continue
			}
			uniqueID, err := s.pin(ctx, member)
			if err != nil {
				return nil, err
			}
			resolved[member] = uniqueID
		}
	}
	return resolved, nil
}

// pin returns what a new member is granted to: the unique id of its account, or the UID of its
// workforce pool.
func (s *Service) pin(ctx context.Context, member string) (string, error) {
	if poolID, federated := domain.WorkforcePoolOfMember(member); federated {
		pool, err := s.Pools.Get(ctx, poolID)
		if apierror.Is(err, apierror.NotFound) {
			return "", apierror.New(apierror.InvalidArgument, "workforce pool %s of member %q does not exist", poolID, member)
		}
		return pool.UID, err
	}
	email, _ := domain.ServiceAccountEmail(member)
	accountID, projectID, ok := domain.ParseEmail(email)
	if !ok {
		return "", apierror.New(apierror.InvalidArgument, "invalid member %q", member)
	}
	account, err := s.Accounts.Get(ctx, projectID, accountID)
	if apierror.Is(err, apierror.NotFound) {
		return "", apierror.New(apierror.InvalidArgument, "service account %s does not exist", email)
	}
	return account.UniqueID, err
}

// TestPermissions returns the permissions among those submitted that the caller holds on a project.
func (s *Service) TestPermissions(ctx context.Context, caller auth.Principal, projectID string, permissions []string) ([]string, error) {
	return s.Authorizer.Granted(ctx, caller, projectID, permissions)
}

// authorizedAccount resolves an account reference, checks the permission on its project and loads it.
func (s *Service) authorizedAccount(ctx context.Context, caller auth.Principal, projectID, ref, permission string) (domain.ServiceAccount, error) {
	accountID, emailProject, isEmail := domain.ParseEmail(ref)
	if projectID == AnyProject {
		if !isEmail {
			return domain.ServiceAccount{}, apierror.New(apierror.InvalidArgument,
				"a service account must be addressed by email when the project is %q", AnyProject)
		}
		projectID = emailProject
	}
	if err := s.Authorizer.Require(ctx, caller, projectID, permission); err != nil {
		return domain.ServiceAccount{}, err
	}
	notFound := apierror.New(apierror.NotFound, "service account %q not found in project %s", ref, projectID)
	if isEmail {
		if emailProject != projectID {
			return domain.ServiceAccount{}, notFound
		}
		return s.Accounts.Get(ctx, projectID, accountID)
	}
	accounts, err := s.Accounts.List(ctx, projectID)
	if err != nil {
		return domain.ServiceAccount{}, err
	}
	for _, account := range accounts {
		if account.UniqueID == ref {
			return account, nil
		}
	}
	return domain.ServiceAccount{}, notFound
}

// newUniqueID returns a random 21-digit identifier, the shape of Google's service account ids.
func newUniqueID() (string, error) {
	low := new(big.Int).Exp(big.NewInt(10), big.NewInt(20), nil)
	span := new(big.Int).Mul(low, big.NewInt(9))
	n, err := rand.Int(rand.Reader, span)
	if err != nil {
		return "", err
	}
	return n.Add(n, low).String(), nil
}
