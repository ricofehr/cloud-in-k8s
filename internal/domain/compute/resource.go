// Package compute holds the model of the Compute Engine resources the platform implements:
// locations, VPC networks, subnetworks, firewall rules, routers, disks and the catalogues of
// images, machine types and disk types.
package compute

import (
	"regexp"
	"strings"
	"time"

	"github.com/ricofehr/cloud-in-k8s/internal/domain/apierror"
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
	Disks       Collection = "disks"
	Images      Collection = "images"
	Instances   Collection = "instances"
	Addresses   Collection = "addresses"
	// GlobalAddresses are the internal ranges reserved for VPC peering. Their path segment is
	// "addresses", under the global scope.
	GlobalAddresses Collection = "globalAddresses"
)

// Scopes of a collection, as they appear in Compute paths.
const (
	ScopeGlobal  = "global"
	ScopeRegions = "regions"
	ScopeZones   = "zones"
)

// Regional reports whether resources of the collection live in a region.
func (c Collection) Regional() bool { return c == Subnetworks || c == Routers || c == Addresses }

// Zonal reports whether resources of the collection live in a zone.
func (c Collection) Zonal() bool { return c == Disks || c == Instances }

// Segment returns the collection as it appears in paths.
func (c Collection) Segment() string {
	if c == GlobalAddresses {
		return string(Addresses)
	}
	return string(c)
}

// Scope returns the kind of location resources of the collection live in.
func (c Collection) Scope() string {
	switch {
	case c.Regional():
		return ScopeRegions
	case c.Zonal():
		return ScopeZones
	}
	return ScopeGlobal
}

// ReasonInUse is the Compute reason of a refusal to delete a resource another one depends on.
const ReasonInUse = "resourceInUseByAnotherResource"

// InUse builds the error refusing to delete a resource that another one depends on.
func InUse(format string, args ...any) error {
	err := apierror.New(apierror.FailedPrecondition, format, args...)
	err.Reason = ReasonInUse
	return err
}

// locationSeparator cannot appear in a resource name, which keeps object keys unambiguous.
const locationSeparator = "."

// ObjectKey returns the key under which a resource is stored inside its project: its name,
// prefixed with its location, a region or a zone, when it has one.
func ObjectKey(location, name string) string {
	if location == "" {
		return name
	}
	return location + locationSeparator + name
}

// SplitObjectKey is the inverse of ObjectKey.
func SplitObjectKey(key string) (location, name string) {
	location, name, located := strings.Cut(key, locationSeparator)
	if !located {
		return "", key
	}
	return location, name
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

// Reference designates a resource of the project a request addresses. Region holds its
// location, a region or a zone, and is empty for a global resource.
type Reference struct {
	Region string
	Name   string
}

// referencePath splits a reference written as a full URL, a path starting at "projects/" or a
// path relative to a project into the project it names, empty when it names none, and the
// segments below it.
func referencePath(raw string) (project string, segments []string, valid bool) {
	path := raw
	if strings.Contains(path, "://") {
		_, afterProjects, found := strings.Cut(path, "/projects/")
		if !found {
			return "", nil, false
		}
		path = "projects/" + afterProjects
	}
	segments = strings.Split(strings.Trim(path, "/"), "/")
	if segments[0] != "projects" {
		return "", segments, true
	}
	if len(segments) < 3 {
		return "", nil, false
	}
	return segments[1], segments[2:], true
}

// ParseReference reads a reference to a resource of the given collection, written as a full
// URL, a path starting at "projects/", a path relative to the project, or a bare name. A bare
// name of a regional or zonal collection is looked up in defaultLocation.
func ParseReference(raw string, collection Collection, projectID, defaultLocation string) (Reference, error) {
	invalid := apierror.New(apierror.InvalidArgument, "%q is not a valid reference to a resource of %s", raw, collection)
	project, segments, valid := referencePath(raw)
	if !valid {
		return Reference{}, invalid
	}
	if project != "" && project != projectID {
		return Reference{}, apierror.New(apierror.InvalidArgument,
			"%q belongs to another project: references across projects are not supported", raw)
	}
	scope := collection.Scope()
	located := scope != ScopeGlobal
	reference := Reference{}
	switch {
	case len(segments) == 1:
		reference = Reference{Name: segments[0]}
		if located {
			reference.Region = defaultLocation
		}
	case len(segments) == 3 && segments[0] == ScopeGlobal && !located && segments[1] == collection.Segment():
		reference = Reference{Name: segments[2]}
	case len(segments) == 4 && segments[0] == scope && located && segments[2] == collection.Segment():
		reference = Reference{Region: segments[1], Name: segments[3]}
	default:
		return Reference{}, invalid
	}
	if !ValidName(reference.Name) || (located && !ValidName(reference.Region)) {
		return Reference{}, invalid
	}
	return reference, nil
}
