// Package resourcemanager holds the resource hierarchy: the organization, folders and projects.
package resourcemanager

import (
	"regexp"
	"time"

	"github.com/ricofehr/cloud-in-k8s/internal/domain/apierror"
)

// State is the lifecycle state of a project, named as in the Resource Manager v1 API.
type State string

const (
	StateUnspecified     State = "LIFECYCLE_STATE_UNSPECIFIED"
	StateActive          State = "ACTIVE"
	StateDeleteRequested State = "DELETE_REQUESTED"
)

// Project is the unit that owns every other resource.
type Project struct {
	ID          string
	Number      int64
	DisplayName string
	Labels      map[string]string
	State       State
	CreateTime  time.Time
	// Creator is the policy member of the caller that created the project (a bare service
	// account email for projects created before federation), and CreatorUniqueID the unique id
	// of that account or the UID of that person's workforce pool.
	Creator         string
	CreatorUniqueID string
	// Parent is the organization or folder holding the project; the zero value stands for the
	// organization, which is where every project stored before folders existed sits.
	Parent Ref
	// UID identifies one incarnation of the project id.
	UID string
	// Failure says why the platform gave up provisioning the project; empty otherwise.
	Failure string
}

var (
	projectIDPattern = regexp.MustCompile(`^[a-z][a-z0-9-]{4,28}[a-z0-9]$`)
	labelKeyPattern  = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,62}$`)
	labelValPattern  = regexp.MustCompile(`^[a-z0-9_-]{0,63}$`)
)

const (
	maxLabels         = 64
	maxDisplayNameLen = 30
)

// ValidateProjectID enforces the Google project id format.
func ValidateProjectID(id string) error {
	if !projectIDPattern.MatchString(id) {
		return apierror.New(apierror.InvalidArgument,
			"project id %q must be 6 to 30 lowercase letters, digits or hyphens, start with a letter and not end with a hyphen", id)
	}
	return nil
}

// Validate checks the caller-provided fields of a project.
func (p Project) Validate() error {
	if err := ValidateProjectID(p.ID); err != nil {
		return err
	}
	if len(p.DisplayName) > maxDisplayNameLen {
		return apierror.New(apierror.InvalidArgument, "project name must be at most %d characters", maxDisplayNameLen)
	}
	if len(p.Labels) > maxLabels {
		return apierror.New(apierror.InvalidArgument, "a project can have at most %d labels", maxLabels)
	}
	for key, value := range p.Labels {
		if !labelKeyPattern.MatchString(key) || !labelValPattern.MatchString(value) {
			return apierror.New(apierror.InvalidArgument, "invalid label %q=%q", key, value)
		}
	}
	return nil
}
