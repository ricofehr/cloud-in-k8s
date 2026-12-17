package store

import (
	"net/netip"

	"sigs.k8s.io/controller-runtime/pkg/client"

	domain "github.com/ricofehr/cloud-in-k8s/internal/domain/compute"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/apis/v1alpha1"
)

func writeInstance(instance domain.Instance, object *v1alpha1.ComputeInstance) {
	spec := v1alpha1.ComputeInstanceSpec{
		ID: formatID(instance.ID), Name: instance.Name, Zone: instance.Zone, Description: instance.Description,
		MachineType: instance.MachineType, Tags: instance.Tags, Labels: instance.Labels,
		ServiceAccounts: instance.ServiceAccounts, Scheduling: instance.Scheduling,
		Running: instance.Running, ResetCount: instance.ResetCount,
		NetworkInterface: v1alpha1.InstanceNetworkInterface{
			Network: instance.Interface.Network, Subnetwork: instance.Interface.Subnetwork,
		},
	}
	if instance.Interface.RequestedIP.IsValid() {
		spec.NetworkInterface.NetworkIP = instance.Interface.RequestedIP.String()
	}
	for _, config := range instance.Interface.AccessConfigs {
		spec.NetworkInterface.AccessConfigs = append(spec.NetworkInterface.AccessConfigs, v1alpha1.InstanceAccessConfig{
			Name: config.Name, Type: config.Type, NetworkTier: config.NetworkTier, NatIP: config.NatIP,
		})
	}
	for _, disk := range instance.Disks {
		spec.Disks = append(spec.Disks, v1alpha1.InstanceDisk{
			Disk: disk.Disk, DeviceName: disk.DeviceName, Boot: disk.Boot, AutoDelete: disk.AutoDelete,
		})
	}
	for _, item := range instance.Metadata {
		spec.Metadata = append(spec.Metadata, v1alpha1.InstanceMetadataItem{Key: item.Key, Value: item.Value})
	}
	object.Spec = spec
}

// InstanceFromObject builds an instance from its custom resource, metadata excepted.
func InstanceFromObject(object *v1alpha1.ComputeInstance) domain.Instance {
	spec := object.Spec
	instance := domain.Instance{
		Meta: domain.Meta{Name: spec.Name, ID: parseID(spec.ID), Description: spec.Description},
		Zone: spec.Zone, MachineType: spec.MachineType, Tags: spec.Tags, Labels: spec.Labels,
		ServiceAccounts: spec.ServiceAccounts, Scheduling: spec.Scheduling,
		Running: spec.Running, ResetCount: spec.ResetCount,
		Interface: domain.NetworkInterface{Network: spec.NetworkInterface.Network, Subnetwork: spec.NetworkInterface.Subnetwork},
		Phase:     object.Status.Phase, NetworkIP: object.Status.NetworkIP, ExternalIP: object.Status.ExternalIP,
	}
	// The address was validated before it was stored; one that does not parse stays unset.
	if requested, err := netip.ParseAddr(spec.NetworkInterface.NetworkIP); err == nil {
		instance.Interface.RequestedIP = requested
	}
	for _, config := range spec.NetworkInterface.AccessConfigs {
		instance.Interface.AccessConfigs = append(instance.Interface.AccessConfigs, domain.AccessConfig{
			Name: config.Name, Type: config.Type, NetworkTier: config.NetworkTier, NatIP: config.NatIP,
		})
	}
	for _, disk := range spec.Disks {
		instance.Disks = append(instance.Disks, domain.AttachedDisk{
			Disk: disk.Disk, DeviceName: disk.DeviceName, Boot: disk.Boot, AutoDelete: disk.AutoDelete,
		})
	}
	for _, item := range spec.Metadata {
		instance.Metadata = append(instance.Metadata, domain.MetadataItem{Key: item.Key, Value: item.Value})
	}
	return instance
}

// NewInstances returns the store of instances.
func NewInstances(kubeClient client.Client) *Compute[domain.Instance, *v1alpha1.ComputeInstance] {
	return &Compute[domain.Instance, *v1alpha1.ComputeInstance]{
		client: kubeClient, label: "instance",
		newObject: func() *v1alpha1.ComputeInstance { return &v1alpha1.ComputeInstance{} },
		newList:   func() client.ObjectList { return &v1alpha1.ComputeInstanceList{} },
		region:    func(instance domain.Instance) string { return instance.Zone },
		meta:      func(instance *domain.Instance) *domain.Meta { return &instance.Meta },
		status:    func(object *v1alpha1.ComputeInstance) v1alpha1.ComputeStatus { return object.Status.ComputeStatus },
		write:     writeInstance,
		read:      InstanceFromObject,
	}
}
