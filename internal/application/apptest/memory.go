// Package apptest provides in-memory implementations of the application ports for tests.
package apptest

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"sync"

	appiam "github.com/ricofehr/cloud-in-k8s/internal/application/iam"
	"github.com/ricofehr/cloud-in-k8s/internal/application/resourcemanager"
	"github.com/ricofehr/cloud-in-k8s/internal/domain/apierror"
	"github.com/ricofehr/cloud-in-k8s/internal/domain/iam"
	rmdomain "github.com/ricofehr/cloud-in-k8s/internal/domain/resourcemanager"
)

// Memory is an in-memory datastore. Its Projects, Folders, Accounts, Keys, Policies, Pools,
// Providers, Lock and Hierarchy fields implement the corresponding application ports.
type Memory struct {
	Projects  *ProjectStore
	Folders   *FolderStore
	Lock      *HierarchyLock
	Hierarchy *resourcemanager.Hierarchy
	Accounts  *AccountStore
	Keys      *KeyStore
	Policies  *PolicyStore
	Pools     *WorkforcePoolStore
	Providers *WorkforceProviderStore

	mu        sync.Mutex
	sequence  int
	projects  map[string]rmdomain.Project
	accounts  map[string]iam.ServiceAccount
	keys      map[string]iam.Key
	policies  map[string]iam.Policy
	admin     iam.Policy
	declared  []string
	recorded  bool
	folders   map[string]rmdomain.Folder
	folderPol map[string]iam.Policy
	pools     map[string]iam.WorkforcePool
	providers map[string]iam.WorkforcePoolProvider
}

// NewMemory returns an empty datastore.
func NewMemory() *Memory {
	m := &Memory{
		projects:  map[string]rmdomain.Project{},
		accounts:  map[string]iam.ServiceAccount{},
		keys:      map[string]iam.Key{},
		policies:  map[string]iam.Policy{},
		folders:   map[string]rmdomain.Folder{},
		folderPol: map[string]iam.Policy{},
		pools:     map[string]iam.WorkforcePool{},
		providers: map[string]iam.WorkforcePoolProvider{},
	}
	m.Projects, m.Accounts, m.Keys, m.Policies = &ProjectStore{m}, &AccountStore{m}, &KeyStore{m}, &PolicyStore{m}
	m.Pools, m.Providers = &WorkforcePoolStore{m}, &WorkforceProviderStore{m}
	m.Folders, m.Lock = &FolderStore{m}, &HierarchyLock{}
	m.Hierarchy = &resourcemanager.Hierarchy{Projects: m.Projects, Folders: m.Folders}
	return m
}

func (m *Memory) next() int {
	m.sequence++
	return m.sequence
}

// Activate plays the part of the project controller: it makes a project ACTIVE, gives it a
// number and binds its creator as owner.
func (m *Memory) Activate(projectID string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	project := m.projects[projectID]
	project.State = rmdomain.StateActive
	project.Number = int64(100000000000 + m.next())
	m.projects[projectID] = project
	member := iam.AsMember(project.Creator)
	policy := iam.Policy{
		Bindings:  []iam.Binding{{Role: "roles/owner", Members: []string{member}}},
		MemberIDs: map[string]string{member: project.CreatorUniqueID},
	}
	policy.Etag = fmt.Sprint(m.next())
	m.policies[projectID] = policy
}

// SetAdminPolicy replaces the organization policy, which grants the platform administrators
// their rights.
func (m *Memory) SetAdminPolicy(policy iam.Policy) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.admin = policy
}

// ProjectStore is the in-memory project store.
type ProjectStore struct{ m *Memory }

func (s *ProjectStore) Create(_ context.Context, project rmdomain.Project) (rmdomain.Project, error) {
	s.m.mu.Lock()
	defer s.m.mu.Unlock()
	if _, exists := s.m.projects[project.ID]; exists {
		return rmdomain.Project{}, apierror.New(apierror.AlreadyExists, "project %q already exists", project.ID)
	}
	project.UID = fmt.Sprintf("uid-%d", s.m.next())
	project.State = rmdomain.StateUnspecified
	s.m.projects[project.ID] = project
	return project, nil
}

// ByNumber returns the project holding a number.
func (s *ProjectStore) ByNumber(_ context.Context, number int64) (rmdomain.Project, error) {
	s.m.mu.Lock()
	defer s.m.mu.Unlock()
	for _, project := range s.m.projects {
		if project.Number == number {
			return project, nil
		}
	}
	return rmdomain.Project{}, apierror.New(apierror.NotFound, "project number %d not found", number)
}

func (s *ProjectStore) Get(_ context.Context, projectID string) (rmdomain.Project, error) {
	s.m.mu.Lock()
	defer s.m.mu.Unlock()
	project, exists := s.m.projects[projectID]
	if !exists {
		return rmdomain.Project{}, apierror.New(apierror.NotFound, "project %q not found", projectID)
	}
	return project, nil
}

func (s *ProjectStore) List(context.Context) ([]rmdomain.Project, error) {
	s.m.mu.Lock()
	defer s.m.mu.Unlock()
	projects := make([]rmdomain.Project, 0, len(s.m.projects))
	for _, project := range s.m.projects {
		projects = append(projects, project)
	}
	return projects, nil
}

func (s *ProjectStore) Update(_ context.Context, project rmdomain.Project) (rmdomain.Project, error) {
	s.m.mu.Lock()
	defer s.m.mu.Unlock()
	if _, exists := s.m.projects[project.ID]; !exists {
		return rmdomain.Project{}, apierror.New(apierror.NotFound, "project %q not found", project.ID)
	}
	s.m.projects[project.ID] = project
	return project, nil
}

// Delete removes the project and everything it owns at once.
func (s *ProjectStore) Delete(_ context.Context, projectID string) error {
	s.m.mu.Lock()
	defer s.m.mu.Unlock()
	if _, exists := s.m.projects[projectID]; !exists {
		return apierror.New(apierror.NotFound, "project %q not found", projectID)
	}
	delete(s.m.projects, projectID)
	delete(s.m.policies, projectID)
	for id, account := range s.m.accounts {
		if account.ProjectID == projectID {
			delete(s.m.accounts, id)
		}
	}
	for id, key := range s.m.keys {
		if key.ProjectID == projectID {
			delete(s.m.keys, id)
		}
	}
	return nil
}

// AccountStore is the in-memory service account store.
type AccountStore struct{ m *Memory }

func accountKey(projectID, accountID string) string { return projectID + "/" + accountID }

func (s *AccountStore) Create(_ context.Context, account iam.ServiceAccount) (iam.ServiceAccount, error) {
	s.m.mu.Lock()
	defer s.m.mu.Unlock()
	if _, exists := s.m.projects[account.ProjectID]; !exists {
		return iam.ServiceAccount{}, apierror.New(apierror.NotFound, "project %q not found", account.ProjectID)
	}
	id := accountKey(account.ProjectID, account.AccountID)
	if _, exists := s.m.accounts[id]; exists {
		return iam.ServiceAccount{}, apierror.New(apierror.AlreadyExists, "service account %s already exists", account.Email())
	}
	s.m.accounts[id] = account
	return account, nil
}

func (s *AccountStore) Get(_ context.Context, projectID, accountID string) (iam.ServiceAccount, error) {
	s.m.mu.Lock()
	defer s.m.mu.Unlock()
	account, exists := s.m.accounts[accountKey(projectID, accountID)]
	if !exists {
		return iam.ServiceAccount{}, apierror.New(apierror.NotFound, "service account %s not found", iam.Email(accountID, projectID))
	}
	return account, nil
}

func (s *AccountStore) List(_ context.Context, projectID string) ([]iam.ServiceAccount, error) {
	s.m.mu.Lock()
	defer s.m.mu.Unlock()
	accounts := []iam.ServiceAccount{}
	for _, account := range s.m.accounts {
		if account.ProjectID == projectID {
			accounts = append(accounts, account)
		}
	}
	return accounts, nil
}

func (s *AccountStore) Update(_ context.Context, projectID, accountID string, mutate func(*iam.ServiceAccount) error) (iam.ServiceAccount, error) {
	s.m.mu.Lock()
	defer s.m.mu.Unlock()
	id := accountKey(projectID, accountID)
	account, exists := s.m.accounts[id]
	if !exists {
		return iam.ServiceAccount{}, apierror.New(apierror.NotFound, "service account %s not found", iam.Email(accountID, projectID))
	}
	if err := mutate(&account); err != nil {
		return iam.ServiceAccount{}, err
	}
	s.m.accounts[id] = account
	return account, nil
}

func (s *AccountStore) Delete(_ context.Context, projectID, accountID string) error {
	s.m.mu.Lock()
	defer s.m.mu.Unlock()
	id := accountKey(projectID, accountID)
	if _, exists := s.m.accounts[id]; !exists {
		return apierror.New(apierror.NotFound, "service account %s not found", iam.Email(accountID, projectID))
	}
	delete(s.m.accounts, id)
	return nil
}

// KeyStore is the in-memory key store.
type KeyStore struct{ m *Memory }

func keyKey(projectID, accountID, keyID string) string {
	return accountKey(projectID, accountID) + "/" + keyID
}

func (s *KeyStore) Create(_ context.Context, key iam.Key) (iam.Key, error) {
	s.m.mu.Lock()
	defer s.m.mu.Unlock()
	s.m.keys[keyKey(key.ProjectID, key.AccountID, key.ID)] = key
	return key, nil
}

func (s *KeyStore) Get(_ context.Context, projectID, accountID, keyID string) (iam.Key, error) {
	s.m.mu.Lock()
	defer s.m.mu.Unlock()
	key, exists := s.m.keys[keyKey(projectID, accountID, keyID)]
	if !exists {
		return iam.Key{}, apierror.New(apierror.NotFound, "key %q not found", keyID)
	}
	return key, nil
}

func (s *KeyStore) List(_ context.Context, projectID, accountID string) ([]iam.Key, error) {
	s.m.mu.Lock()
	defer s.m.mu.Unlock()
	keys := []iam.Key{}
	for _, key := range s.m.keys {
		if key.ProjectID == projectID && key.AccountID == accountID {
			keys = append(keys, key)
		}
	}
	return keys, nil
}

func (s *KeyStore) Delete(_ context.Context, projectID, accountID, keyID string) error {
	s.m.mu.Lock()
	defer s.m.mu.Unlock()
	id := keyKey(projectID, accountID, keyID)
	if _, exists := s.m.keys[id]; !exists {
		return apierror.New(apierror.NotFound, "key %q not found", keyID)
	}
	delete(s.m.keys, id)
	return nil
}

// PolicyStore is the in-memory policy store.
type PolicyStore struct{ m *Memory }

func (s *PolicyStore) Get(_ context.Context, projectID string) (iam.Policy, error) {
	s.m.mu.Lock()
	defer s.m.mu.Unlock()
	policy, exists := s.m.policies[projectID]
	if !exists {
		return iam.Policy{}, apierror.New(apierror.NotFound, "project %q not found", projectID)
	}
	return policy, nil
}

func (s *PolicyStore) Set(_ context.Context, projectID string, policy iam.Policy) (iam.Policy, error) {
	s.m.mu.Lock()
	defer s.m.mu.Unlock()
	current, exists := s.m.policies[projectID]
	if !exists {
		return iam.Policy{}, apierror.New(apierror.NotFound, "project %q not found", projectID)
	}
	if policy.Etag != "" && policy.Etag != current.Etag {
		return iam.Policy{}, apierror.New(apierror.Aborted, "the policy of project %q changed since it was read", projectID)
	}
	policy.Etag = fmt.Sprint(s.m.next())
	s.m.policies[projectID] = policy
	return policy, nil
}

func (s *PolicyStore) GetOrganization(context.Context) (iam.Policy, error) {
	s.m.mu.Lock()
	defer s.m.mu.Unlock()
	return s.m.admin, nil
}

func (s *PolicyStore) SetOrganization(_ context.Context, policy iam.Policy) (iam.Policy, error) {
	s.m.mu.Lock()
	defer s.m.mu.Unlock()
	return s.m.setOrganization(policy)
}

func (m *Memory) setOrganization(policy iam.Policy) (iam.Policy, error) {
	if policy.Etag != "" && policy.Etag != m.admin.Etag {
		return iam.Policy{}, apierror.New(apierror.Aborted, "the organization policy changed since it was read")
	}
	policy.Etag = fmt.Sprint(m.next())
	m.admin = policy
	return policy, nil
}

func (s *PolicyStore) GetDeclared(context.Context) (appiam.DeclaredPolicy, error) {
	s.m.mu.Lock()
	defer s.m.mu.Unlock()
	return appiam.DeclaredPolicy{Policy: s.m.admin, Declared: slices.Clone(s.m.declared), Recorded: s.m.recorded}, nil
}

func (s *PolicyStore) SetDeclared(_ context.Context, declared appiam.DeclaredPolicy) (iam.Policy, error) {
	s.m.mu.Lock()
	defer s.m.mu.Unlock()
	written, err := s.m.setOrganization(declared.Policy)
	if err == nil {
		s.m.declared, s.m.recorded = slices.Clone(declared.Declared), declared.Recorded
	}
	return written, err
}

func (s *PolicyStore) GetFolder(_ context.Context, folderID string) (iam.Policy, error) {
	s.m.mu.Lock()
	defer s.m.mu.Unlock()
	policy, exists := s.m.folderPol[folderID]
	if !exists {
		return iam.Policy{}, apierror.New(apierror.NotFound, "folder %s not found", folderID)
	}
	return policy, nil
}

func (s *PolicyStore) SetFolder(_ context.Context, folderID string, policy iam.Policy) (iam.Policy, error) {
	s.m.mu.Lock()
	defer s.m.mu.Unlock()
	current, exists := s.m.folderPol[folderID]
	if !exists {
		return iam.Policy{}, apierror.New(apierror.NotFound, "folder %s not found", folderID)
	}
	if policy.Etag != "" && policy.Etag != current.Etag {
		return iam.Policy{}, apierror.New(apierror.Aborted, "the policy of folder %s changed since it was read", folderID)
	}
	policy.Etag = fmt.Sprint(s.m.next())
	s.m.folderPol[folderID] = policy
	return policy, nil
}

func (s *PolicyStore) ListFolders(context.Context) (map[string]iam.Policy, error) {
	s.m.mu.Lock()
	defer s.m.mu.Unlock()
	return maps.Clone(s.m.folderPol), nil
}

// FolderStore is the in-memory folder store.
type FolderStore struct{ m *Memory }

func (s *FolderStore) Create(_ context.Context, folder rmdomain.Folder) (rmdomain.Folder, error) {
	s.m.mu.Lock()
	defer s.m.mu.Unlock()
	folder.ID = fmt.Sprint(200000000000 + s.m.next())
	folder.State, folder.Etag = rmdomain.FolderActive, fmt.Sprint(s.m.next())
	s.m.folders[folder.ID] = folder
	s.m.folderPol[folder.ID] = iam.Policy{Etag: fmt.Sprint(s.m.next())}
	return folder, nil
}

func (s *FolderStore) Get(_ context.Context, folderID string) (rmdomain.Folder, error) {
	s.m.mu.Lock()
	defer s.m.mu.Unlock()
	folder, exists := s.m.folders[folderID]
	if !exists {
		return rmdomain.Folder{}, apierror.New(apierror.NotFound, "folder %s not found", folderID)
	}
	return folder, nil
}

func (s *FolderStore) List(context.Context) ([]rmdomain.Folder, error) {
	s.m.mu.Lock()
	defer s.m.mu.Unlock()
	return slices.Collect(maps.Values(s.m.folders)), nil
}

func (s *FolderStore) Update(_ context.Context, folder rmdomain.Folder) (rmdomain.Folder, error) {
	s.m.mu.Lock()
	defer s.m.mu.Unlock()
	current, exists := s.m.folders[folder.ID]
	if !exists {
		return rmdomain.Folder{}, apierror.New(apierror.NotFound, "folder %s not found", folder.ID)
	}
	if folder.Etag != "" && folder.Etag != current.Etag {
		return rmdomain.Folder{}, apierror.New(apierror.Aborted, "folder %s changed since it was read", folder.ID)
	}
	current.DisplayName, current.Parent, current.Etag = folder.DisplayName, folder.Parent, fmt.Sprint(s.m.next())
	s.m.folders[folder.ID] = current
	return current, nil
}

func (s *FolderStore) Delete(_ context.Context, folderID string) error {
	s.m.mu.Lock()
	defer s.m.mu.Unlock()
	if _, exists := s.m.folders[folderID]; !exists {
		return apierror.New(apierror.NotFound, "folder %s not found", folderID)
	}
	delete(s.m.folders, folderID)
	delete(s.m.folderPol, folderID)
	return nil
}

// HierarchyLock is the in-memory hierarchy lock.
type HierarchyLock struct{ mu sync.Mutex }

func (l *HierarchyLock) Lock(context.Context) (func(), error) {
	l.mu.Lock()
	return l.mu.Unlock, nil
}
