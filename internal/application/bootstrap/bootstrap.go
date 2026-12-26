// Package bootstrap creates the first administrator of a freshly installed platform, and keeps
// what the installation declares about workforce identity federation as it declares it.
package bootstrap

import (
	"context"
	"errors"
	"fmt"
	"time"

	appiam "github.com/ricofehr/cloud-in-k8s/internal/application/iam"
	"github.com/ricofehr/cloud-in-k8s/internal/domain/apierror"
	"github.com/ricofehr/cloud-in-k8s/internal/domain/iam"
	"github.com/ricofehr/cloud-in-k8s/internal/domain/resourcemanager"
)

const (
	// SystemProjectID is the project that owns the platform's own service accounts.
	SystemProjectID = "platform-system"
	// AdminAccountID is the account id of the bootstrap administrator.
	AdminAccountID = "platform-admin"
)

// ProjectStore creates and reads projects.
type ProjectStore interface {
	Create(ctx context.Context, project resourcemanager.Project) (resourcemanager.Project, error)
	Get(ctx context.Context, projectID string) (resourcemanager.Project, error)
}

// AdminPolicyStore installs the platform-wide administrator policy.
type AdminPolicyStore interface {
	EnsureAdmin(ctx context.Context, policy iam.Policy) error
}

// KeyVault delivers the administrator key file to the operator.
type KeyVault interface {
	AdminKeyExists(ctx context.Context) (bool, error)
	SaveAdminKey(ctx context.Context, keyFile []byte) error
}

// KeyDeleter removes a key that could not be delivered.
type KeyDeleter interface {
	Delete(ctx context.Context, projectID, accountID, keyID string) error
}

// Bootstrapper makes sure the platform has its administrator, its declared workforce pools and
// its federated administrators. Running it again with the same declarations changes nothing.
type Bootstrapper struct {
	Projects ProjectStore
	Policies AdminPolicyStore
	Vault    KeyVault
	Keys     KeyDeleter
	IAM      *appiam.Service
	// Workforce keeps the declared workforce pools and providers; Federation is what the
	// installation declares.
	Workforce  *appiam.Workforce
	Federation iam.Federation
	// PollInterval and Timeout bound the wait for the controller to provision the system project.
	PollInterval time.Duration
	Timeout      time.Duration
}

// Run creates whatever is missing among: the system project, the administrator service account,
// the administrator policy and, only when its Secret does not exist, one administrator key. It
// then brings the declared workforce pools and providers to what the installation declares and
// makes the declared members, and only them, the federated administrators of the platform.
func (b *Bootstrapper) Run(ctx context.Context) error {
	_, err := b.Projects.Create(ctx, resourcemanager.Project{ID: SystemProjectID, DisplayName: "Platform system"})
	if err != nil && !apierror.Is(err, apierror.AlreadyExists) {
		return fmt.Errorf("create the system project: %w", err)
	}
	if err := b.waitForProject(ctx); err != nil {
		return err
	}
	admin, err := b.IAM.EnsureServiceAccount(ctx, iam.ServiceAccount{
		ProjectID: SystemProjectID, AccountID: AdminAccountID, DisplayName: "Platform administrator",
	})
	if err != nil {
		return fmt.Errorf("create the administrator service account: %w", err)
	}
	err = b.Policies.EnsureAdmin(ctx, iam.Grant(admin.Identity(), appiam.AdministratorRoles...))
	if err != nil {
		return fmt.Errorf("create the administrator policy: %w", err)
	}
	if err := b.deliverKey(ctx, admin); err != nil {
		return err
	}
	return b.ReconcileFederation(ctx, admin.Identity())
}

// ReconcileFederation keeps the declared pools first, so that the federated administrators are
// pinned to the pools as they exist after this run. A declared pool that cannot be kept, for
// instance because someone holding the pool admin role creates it again through the API while
// the run replaces it, holds back nothing else: the other pools, the removals and the
// administrators are applied, the administrators of a pool that is not declared are left out,
// and the run then fails naming that pool. The administrator service account is bound again to
// the administrator roles, should a write through the API have removed it.
func (b *Bootstrapper) ReconcileFederation(ctx context.Context, admin iam.Identity) error {
	poolsErr := b.Workforce.ReconcileDeclared(ctx, b.Federation.Pools)
	_, adminsErr := b.IAM.SetFederatedAdministrators(ctx, admin, b.Federation.Administrators)
	if adminsErr != nil {
		adminsErr = fmt.Errorf("set the federated platform administrators: %w", adminsErr)
	}
	if poolsErr == nil {
		return adminsErr
	}
	return fmt.Errorf("everything else was applied, except what follows; remove its cause and run the installation again: %w",
		errors.Join(fmt.Errorf("keep the declared workforce pools: %w", poolsErr), adminsErr))
}

func (b *Bootstrapper) waitForProject(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, b.Timeout)
	defer cancel()
	ticker := time.NewTicker(b.PollInterval)
	defer ticker.Stop()
	for {
		project, err := b.Projects.Get(ctx, SystemProjectID)
		if err == nil && project.State == resourcemanager.StateActive {
			return nil
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("the system project did not become active, is the controller running? (last error: %w)", err)
		case <-ticker.C:
		}
	}
}

func (b *Bootstrapper) deliverKey(ctx context.Context, admin iam.ServiceAccount) error {
	delivered, err := b.Vault.AdminKeyExists(ctx)
	if err != nil {
		return fmt.Errorf("look up the administrator key: %w", err)
	}
	if delivered {
		return nil
	}
	created, err := b.IAM.IssueKey(ctx, admin)
	if err != nil {
		return fmt.Errorf("create the administrator key: %w", err)
	}
	if err := b.Vault.SaveAdminKey(ctx, created.KeyFile); err != nil {
		// A key nobody holds the private half of is useless: remove it rather than leak a slot.
		_ = b.Keys.Delete(ctx, admin.ProjectID, admin.AccountID, created.Key.ID)
		return fmt.Errorf("store the administrator key: %w", err)
	}
	return nil
}
