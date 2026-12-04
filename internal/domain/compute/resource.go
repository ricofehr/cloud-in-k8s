// Package compute holds the model of the Compute Engine resources the platform implements:
// locations, VPC networks, subnetworks, firewall rules and routers.
package compute

import (
	"regexp"
	"strings"
	"time"

	"github.com/ricofehr/gcp-in-k8s/internal/domain/apierror"
)

// Meta is what every Compute resource carries besides its own fields.
type Meta struct {
	ProjectID   string
	Name        string
	Description string
	// ID is the numeric identifier of this incarnation of the name; it is never reused.
	ID           uint64
	CreationTime time.Time
	// UID identifies one incarnation of the resource in the datastore.
	UID string
	// Generation counts the changes of the resource and ObservedGeneration the newest one the
	// platform has acted on.
	Generation         int64
	ObservedGeneration int64
	// Ready reports that the observed generation is in force.
	Ready bool
	// Failure says why the platform could not apply the observed generation; empty otherwise.
	Failure string
	// Deleting tells that the resource is on its way out: it still exists, and nothing new
	// may come to depend on it.
	Deleting bool
}

// Collection is the plural name of a resource kind, as it appears in Compute paths.
type Collection string

const (
	Networks    Collection = "networks"
	Subnetworks Collection = "subnetworks"
	Firewalls   Collection = "firewalls"
	Routers     Collection = "routers"
)

// Regional reports whether resources of the collection live in a region.
func (c Collection) Regional() bool { return c == Subnetworks || c == Routers }

// ReasonInUse is the Compute reason of a refusal to delete a resource another one depends on.
const ReasonInUse = "resourceInUseByAnotherResource"

// InUse builds the error refusing to delete a resource that another one depends on.
func InUse(format string, args ...any) error {
	err := apierror.New(apierror.FailedPrecondition, format, args...)
	err.Reason = ReasonInUse
	return err
}

// regionSeparator cannot appear in a resource name, which keeps object keys unambiguous.
const regionSeparator = "."

// ObjectKey returns the key under which a resource is stored inside its project: its name,
// prefixed with its region when it has one.
func ObjectKey(region, name string) string {
	if region == "" {
		return name
	}
	return region + regionSeparator + name
}

// SplitObjectKey is the inverse of ObjectKey.
func SplitObjectKey(key string) (region, name string) {
	region, name, regional := strings.Cut(key, regionSeparator)
	if !regional {
		return "", key
	}
	return region, name
}

var namePattern = regexp.MustCompile(`^[a-z]([-a-z0-9]{0,61}[a-z0-9])?$`)

// ValidName reports whether a string can name a Compute resource.
func ValidName(name string) bool { return namePattern.MatchString(name) }

// ValidateName enforces the Compute resource name format.
func ValidateName(name string) error {
	if !ValidName(name) {
		return apierror.New(apierror.InvalidArgument,
			"name %q must be 1 to 63 lowercase letters, digits or hyphens, start with a letter and not end with a hyphen", name)
	}
	return nil
}

// Reference designates a resource of the project a request addresses.
type Reference struct {
	Region string
	Name   string
}

// ParseReference reads a reference to a resource of the given collection, written as a full
// URL, a path starting at "projects/", a path relative to the project, or a bare name. A bare
// name of a regional collection is looked up in defaultRegion.
func ParseReference(raw string, collection Collection, projectID, defaultRegion string) (Reference, error) {
	invalid := apierror.New(apierror.InvalidArgument, "%q is not a valid reference to a resource of %s", raw, collection)
	path := raw
	if strings.Contains(path, "://") {
		_, afterProjects, found := strings.Cut(path, "/projects/")
		if !found {
			return Reference{}, invalid
		}
		path = "projects/" + afterProjects
	}
	segments := strings.Split(strings.Trim(path, "/"), "/")
	if segments[0] == "projects" {
		if len(segments) < 3 {
			return Reference{}, invalid
		}
		if segments[1] != projectID {
			return Reference{}, apierror.New(apierror.InvalidArgument,
				"%q belongs to another project: references across projects are not supported", raw)
		}
		segments = segments[2:]
	}
	reference := Reference{}
	switch {
	case len(segments) == 1:
		reference = Reference{Name: segments[0]}
		if collection.Regional() {
			reference.Region = defaultRegion
		}
	case len(segments) == 3 && segments[0] == "global" && !collection.Regional() && segments[1] == string(collection):
		reference = Reference{Name: segments[2]}
	case len(segments) == 4 && segments[0] == "regions" && collection.Regional() && segments[2] == string(collection):
		reference = Reference{Region: segments[1], Name: segments[3]}
	default:
		return Reference{}, invalid
	}
	if !ValidName(reference.Name) || (collection.Regional() && !ValidName(reference.Region)) {
		return Reference{}, invalid
	}
	return reference, nil
}
