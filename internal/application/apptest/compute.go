package apptest

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/ricofehr/cloud-in-k8s/internal/domain/apierror"
	"github.com/ricofehr/cloud-in-k8s/internal/domain/compute"
	"github.com/ricofehr/cloud-in-k8s/internal/domain/servicenetworking"
)

// ComputeStore is an in-memory store of one Compute collection.
type ComputeStore[T any] struct {
	// Meta and Region give access to the fields the store manages.
	Meta   func(*T) *compute.Meta
	Region func(T) string
	Label  string

	mu       sync.Mutex
	sequence int
	items    map[string]T
}

// NewNetworkStore returns an empty store of networks.
func NewNetworkStore() *ComputeStore[compute.Network] {
	return &ComputeStore[compute.Network]{
		Meta: func(n *compute.Network) *compute.Meta { return &n.Meta }, Region: func(compute.Network) string { return "" }, Label: "network",
	}
}

// NewSubnetworkStore returns an empty store of subnetworks.
func NewSubnetworkStore() *ComputeStore[compute.Subnetwork] {
	return &ComputeStore[compute.Subnetwork]{
		Meta: func(n *compute.Subnetwork) *compute.Meta { return &n.Meta }, Region: func(n compute.Subnetwork) string { return n.Region }, Label: "subnetwork",
	}
}

// NewFirewallStore returns an empty store of firewall rules.
func NewFirewallStore() *ComputeStore[compute.Firewall] {
	return &ComputeStore[compute.Firewall]{
		Meta: func(n *compute.Firewall) *compute.Meta { return &n.Meta }, Region: func(compute.Firewall) string { return "" }, Label: "firewall rule",
	}
}

// NewRouterStore returns an empty store of routers.
func NewRouterStore() *ComputeStore[compute.Router] {
	return &ComputeStore[compute.Router]{
		Meta: func(n *compute.Router) *compute.Meta { return &n.Meta }, Region: func(n compute.Router) string { return n.Region }, Label: "router",
	}
}

// NewDiskStore returns an empty store of disks.
func NewDiskStore() *ComputeStore[compute.Disk] {
	return &ComputeStore[compute.Disk]{
		Meta: func(n *compute.Disk) *compute.Meta { return &n.Meta }, Region: func(n compute.Disk) string { return n.Zone }, Label: "disk",
	}
}

// NewAddressStore returns an empty store of static addresses.
func NewAddressStore() *ComputeStore[compute.Address] {
	return &ComputeStore[compute.Address]{
		Meta: func(n *compute.Address) *compute.Meta { return &n.Meta }, Region: func(n compute.Address) string { return n.Region }, Label: "address",
	}
}

// NewGlobalAddressStore returns an empty store of global internal addresses.
func NewGlobalAddressStore() *ComputeStore[compute.GlobalAddress] {
	return &ComputeStore[compute.GlobalAddress]{
		Meta: func(n *compute.GlobalAddress) *compute.Meta { return &n.Meta }, Region: func(compute.GlobalAddress) string { return "" }, Label: "global address",
	}
}

// NewConnectionStore returns an empty store of Service Networking connections.
func NewConnectionStore() *ComputeStore[servicenetworking.Connection] {
	return &ComputeStore[servicenetworking.Connection]{
		Meta: func(n *servicenetworking.Connection) *compute.Meta { return &n.Meta }, Region: func(servicenetworking.Connection) string { return "" }, Label: "connection",
	}
}

// NewProducerSubnetworkStore returns an empty store of producer subnetworks.
func NewProducerSubnetworkStore() *ComputeStore[servicenetworking.ProducerSubnetwork] {
	return &ComputeStore[servicenetworking.ProducerSubnetwork]{
		Meta:   func(n *servicenetworking.ProducerSubnetwork) *compute.Meta { return &n.Meta },
		Region: func(servicenetworking.ProducerSubnetwork) string { return "" }, Label: "producer subnetwork",
	}
}

// NewInstanceStore returns an empty store of instances.
func NewInstanceStore() *ComputeStore[compute.Instance] {
	return &ComputeStore[compute.Instance]{
		Meta: func(n *compute.Instance) *compute.Meta { return &n.Meta }, Region: func(n compute.Instance) string { return n.Zone }, Label: "instance",
	}
}

// SerialOutputs holds, by instance name, what instances wrote to their serial port; a running
// instance that is not listed wrote nothing.
type SerialOutputs map[string]string

// serialChunk bounds what one call returns, as the real console does with a larger bound.
const serialChunk = 1024

// Output implements the serial console port of the Compute use cases.
func (s SerialOutputs) Output(_ context.Context, instance compute.Instance, start int64) (string, int64, error) {
	output := ""
	if instance.Status() == compute.InstanceRunning {
		output = s[instance.Name]
	}
	begin := min(start, int64(len(output)))
	end := min(begin+serialChunk, int64(len(output)))
	return output[begin:end], end, nil
}

// ImageStatuses reports the state of the import of images: ready, unless listed otherwise by
// image name.
type ImageStatuses map[string]string

// Status implements the image status port of the Compute use cases.
func (s ImageStatuses) Status(_ context.Context, image compute.Image) (string, error) {
	if status, listed := s[image.Name]; listed {
		return status, nil
	}
	return compute.StatusReady, nil
}

func computeKey(projectID, region, name string) string {
	return projectID + "/" + compute.ObjectKey(region, name)
}

func (s *ComputeStore[T]) notFound(name string) error {
	return apierror.New(apierror.NotFound, "%s %q not found", s.Label, name)
}

func (s *ComputeStore[T]) Create(_ context.Context, resource T) (T, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	meta := s.Meta(&resource)
	key := computeKey(meta.ProjectID, s.Region(resource), meta.Name)
	if _, exists := s.items[key]; exists {
		var zero T
		return zero, apierror.New(apierror.AlreadyExists, "%s %q already exists", s.Label, meta.Name)
	}
	s.sequence++
	meta.UID, meta.Generation = fmt.Sprintf("%s-uid-%d", s.Label, s.sequence), 1
	meta.CreationTime = time.Date(2026, 1, 1, 0, 0, s.sequence, 0, time.UTC)
	if s.items == nil {
		s.items = map[string]T{}
	}
	s.items[key] = resource
	return resource, nil
}

func (s *ComputeStore[T]) Get(_ context.Context, projectID, region, name string) (T, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	resource, exists := s.items[computeKey(projectID, region, name)]
	if !exists {
		return resource, s.notFound(name)
	}
	return resource, nil
}

func (s *ComputeStore[T]) List(_ context.Context, projectID string) ([]T, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	resources := []T{}
	for _, resource := range s.items {
		if s.Meta(&resource).ProjectID == projectID {
			resources = append(resources, resource)
		}
	}
	return resources, nil
}

func (s *ComputeStore[T]) Update(_ context.Context, projectID, region, name string, mutate func(*T) error) (T, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	key := computeKey(projectID, region, name)
	resource, exists := s.items[key]
	if !exists {
		return resource, s.notFound(name)
	}
	if err := mutate(&resource); err != nil {
		var zero T
		return zero, err
	}
	s.Meta(&resource).Generation++
	s.items[key] = resource
	return resource, nil
}

func (s *ComputeStore[T]) Delete(_ context.Context, projectID, region, name string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	key := computeKey(projectID, region, name)
	if _, exists := s.items[key]; !exists {
		return s.notFound(name)
	}
	delete(s.items, key)
	return nil
}

// Reconcile plays the part of the controllers: it applies observe to a stored resource and
// records that its current generation was acted on.
func (s *ComputeStore[T]) Reconcile(projectID, region, name string, observe func(*T)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	key := computeKey(projectID, region, name)
	resource := s.items[key]
	meta := s.Meta(&resource)
	meta.ObservedGeneration, meta.Ready, meta.Failure = meta.Generation, true, ""
	if observe != nil {
		observe(&resource)
	}
	s.items[key] = resource
}

// ListIn lists the resources of a project in one location: the instance holding them, for what
// an SQL instance holds.
func (s *ComputeStore[T]) ListIn(_ context.Context, projectID, location string) ([]T, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	resources := []T{}
	for _, resource := range s.items {
		if s.Meta(&resource).ProjectID == projectID && s.Region(resource) == location {
			resources = append(resources, resource)
		}
	}
	return resources, nil
}
