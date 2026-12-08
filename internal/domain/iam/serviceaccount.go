// Package iam holds the identity and access model: service accounts, keys, roles and policies.
package iam

import (
	"regexp"
	"strings"
	"time"

	"github.com/ricofehr/cloud-in-k8s/internal/domain/apierror"
)

const (
	emailSuffix = ".iam.gserviceaccount.com"
	// MaxKeysPerAccount is the number of keys one service account can hold.
	MaxKeysPerAccount    = 10
	maxDisplayNameLength = 100
	maxDescriptionLength = 256
)

var accountIDPattern = regexp.MustCompile(`^[a-z][a-z0-9-]{4,28}[a-z0-9]$`)

// ServiceAccount is a non-human identity owned by a project.
type ServiceAccount struct {
	ProjectID   string
	AccountID   string
	DisplayName string
	Description string
	Disabled    bool
	// UniqueID is the stable numeric identifier of the account.
	UniqueID string
}

// Identity returns what authorization knows the account by.
func (s ServiceAccount) Identity() Identity {
	return Identity{Email: s.Email(), UniqueID: s.UniqueID}
}

// Email returns the address that identifies the account in policies and credentials.
func (s ServiceAccount) Email() string { return Email(s.AccountID, s.ProjectID) }

// Validate checks the caller-provided fields of a service account.
func (s ServiceAccount) Validate() error {
	if !accountIDPattern.MatchString(s.AccountID) {
		return apierror.New(apierror.InvalidArgument,
			"account id %q must be 6 to 30 lowercase letters, digits or hyphens, start with a letter and not end with a hyphen", s.AccountID)
	}
	if len(s.DisplayName) > maxDisplayNameLength {
		return apierror.New(apierror.InvalidArgument, "display name must be at most %d characters", maxDisplayNameLength)
	}
	if len(s.Description) > maxDescriptionLength {
		return apierror.New(apierror.InvalidArgument, "description must be at most %d characters", maxDescriptionLength)
	}
	return nil
}

// Email builds a service account email from its account id and project id.
func Email(accountID, projectID string) string {
	return accountID + "@" + projectID + emailSuffix
}

// ParseEmail splits a service account email into its account id and project id.
func ParseEmail(email string) (accountID, projectID string, ok bool) {
	local, domain, found := strings.Cut(email, "@")
	projectID, hasSuffix := strings.CutSuffix(domain, emailSuffix)
	if !found || !hasSuffix || local == "" || projectID == "" {
		return "", "", false
	}
	return local, projectID, true
}

// Key is the public half of a service account key. The private half is never kept.
type Key struct {
	ProjectID string
	AccountID string
	// AccountUniqueID pins the key to one incarnation of its account: a key does not survive
	// the deletion of its account, even if an account with the same id is created again.
	AccountUniqueID string
	ID              string
	// CertificatePEM is the self-signed X.509 certificate carrying the public key.
	CertificatePEM []byte
	ValidAfter     time.Time
	ValidBefore    time.Time
}

// UsableAt reports whether the key is inside its validity window.
func (k Key) UsableAt(now time.Time) bool {
	return !now.Before(k.ValidAfter) && now.Before(k.ValidBefore)
}
