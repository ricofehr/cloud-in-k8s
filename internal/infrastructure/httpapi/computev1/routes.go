package computev1

import (
	"github.com/ricofehr/cloud-in-k8s/internal/domain/iam"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/httpapi"
)

const (
	projectPath     = "/v1/projects/{project}"
	regionPath      = projectPath + "/regions/{region}"
	networksPath    = projectPath + "/global/networks"
	firewallsPath   = projectPath + "/global/firewalls"
	subnetworksPath = regionPath + "/subnetworks"
	routersPath     = regionPath + "/routers"
	addressesPath   = regionPath + "/addresses"
	globalAddresses = projectPath + "/global/addresses"
	networkPath     = networksPath + "/{network}"
	zonePath        = projectPath + "/zones/{zone}"
	imagesPath      = projectPath + "/global/images"
	disksPath       = zonePath + "/disks"
	instancesPath   = zonePath + "/instances"
	instancePath    = instancesPath + "/{instance}"

	imagesReadable = "authentication only in an image project; `compute.images.get` or `compute.images.list` in another project"

	instanceDisks = "`compute.instances.create`, `compute.subnetworks.use`, `compute.disks.create` for a new boot disk and `compute.disks.use` for an existing disk"

	instanceAccess = "`compute.instances.addAccessConfig`, `compute.subnetworks.useExternalIp` and `compute.addresses.use` for a static address"

	targetReadable = "read access to the resource the operation targets"
)

// Routes lists the methods of the Compute Engine API the platform implements.
func Routes() []httpapi.Route {
	return []httpapi.Route{
		httpapi.Get(projectPath, "Get what Compute keeps about a project, which clients read before creating an instance", iam.PermComputeProjectsGet),
		httpapi.Get(projectPath+"/regions", "List the regions of the installation", iam.PermRegionsList),
		httpapi.Get(regionPath, "Get a region", iam.PermRegionsGet),
		httpapi.Get(projectPath+"/zones", "List the zones of the installation", iam.PermZonesList),
		httpapi.Get(projectPath+"/zones/{zone}", "Get a zone", iam.PermZonesGet),

		httpapi.Post(networksPath, "Create a VPC network; returns an operation", iam.PermNetworksCreate),
		httpapi.Get(networksPath, "List the networks of a project", iam.PermNetworksList),
		httpapi.Get(networksPath+"/{network}", "Get a network", iam.PermNetworksGet),
		httpapi.Delete(networksPath+"/{network}", "Delete a network nothing depends on; returns an operation", iam.PermNetworksDelete),
		httpapi.Post(networkPath+"/removePeering", "Remove the peering of the network's Service Networking connection, and the connection; returns an operation",
			iam.PermNetworksRemovePeering),
		httpapi.Post(networkPath+"/addPeering", "Answered UNIMPLEMENTED: peering between networks is not supported", iam.PermNetworksAddPeering),
		httpapi.Patch(networkPath+"/updatePeering", "Answered UNIMPLEMENTED: custom route exchange is not supported", iam.PermNetworksUpdatePeering),

		httpapi.Post(subnetworksPath, "Create a subnetwork; returns an operation", iam.PermSubnetworksCreate),
		httpapi.Get(subnetworksPath, "List the subnetworks of a region", iam.PermSubnetworksList),
		httpapi.Get(subnetworksPath+"/{subnetwork}", "Get a subnetwork", iam.PermSubnetworksGet),
		httpapi.Delete(subnetworksPath+"/{subnetwork}", "Delete a subnetwork nothing is attached to; returns an operation", iam.PermSubnetworksDelete),
		httpapi.Get(projectPath+"/aggregated/subnetworks", "List the subnetworks of a project per region", iam.PermSubnetworksList),

		httpapi.Post(firewallsPath, "Create a firewall rule; returns an operation", iam.PermFirewallsCreate, iam.PermNetworksUpdatePolicy),
		httpapi.Get(firewallsPath, "List the firewall rules of a project", iam.PermFirewallsList),
		httpapi.Get(firewallsPath+"/{firewall}", "Get a firewall rule", iam.PermFirewallsGet),
		httpapi.Patch(firewallsPath+"/{firewall}", "Change the stated fields of a firewall rule; returns an operation", iam.PermFirewallsUpdate, iam.PermNetworksUpdatePolicy),
		httpapi.Put(firewallsPath+"/{firewall}", "Replace a firewall rule; returns an operation", iam.PermFirewallsUpdate, iam.PermNetworksUpdatePolicy),
		httpapi.Delete(firewallsPath+"/{firewall}", "Delete a firewall rule; returns an operation", iam.PermFirewallsDelete, iam.PermNetworksUpdatePolicy),

		httpapi.Post(routersPath, "Create a router, with or without Cloud NAT; returns an operation", iam.PermRoutersCreate),
		httpapi.Get(routersPath, "List the routers of a region", iam.PermRoutersList),
		httpapi.Get(routersPath+"/{router}", "Get a router", iam.PermRoutersGet),
		httpapi.Patch(routersPath+"/{router}", "Change the stated fields of a router, such as its NAT; returns an operation", iam.PermRoutersUpdate),
		httpapi.Put(routersPath+"/{router}", "Replace a router; returns an operation", iam.PermRoutersUpdate),
		httpapi.Delete(routersPath+"/{router}", "Delete a router and its NAT; returns an operation", iam.PermRoutersDelete),
		httpapi.Get(routersPath+"/{router}/getRouterStatus", "Get the status of a router, with the address of its NAT", iam.PermRoutersGet),

		httpapi.Post(addressesPath, "Reserve a static external address; returns an operation", iam.PermAddressesCreate),
		httpapi.Get(addressesPath, "List the addresses of a region", iam.PermAddressesList),
		httpapi.Get(addressesPath+"/{address}", "Get an address, with the instance using it", iam.PermAddressesGet),
		httpapi.Delete(addressesPath+"/{address}", "Release a static address no instance uses; returns an operation", iam.PermAddressesDelete),
		httpapi.Post(addressesPath+"/{address}/setLabels", "Replace the labels of an address; returns an operation", iam.PermAddressesSetLabels),
		httpapi.Get(projectPath+"/aggregated/addresses", "List the addresses of a project per region", iam.PermAddressesList),

		httpapi.Post(globalAddresses, "Reserve an internal range of a network for VPC peering; returns an operation", iam.PermGlobalAddressesCreate),
		httpapi.Get(globalAddresses, "List the global addresses of a project", iam.PermGlobalAddressesList),
		httpapi.Get(globalAddresses+"/{address}", "Get a global address", iam.PermGlobalAddressesGet),
		httpapi.Delete(globalAddresses+"/{address}", "Release a global address no connection names; returns an operation", iam.PermGlobalAddressesDelete),
		httpapi.Post(globalAddresses+"/{address}/setLabels", "Replace the labels of a global address; returns an operation", iam.PermGlobalAddressesSetLabels),

		httpapi.Get(imagesPath, "List the images of an image project").Requiring(imagesReadable),
		httpapi.Get(imagesPath+"/{image}", "Get an image").Requiring(imagesReadable),
		httpapi.Get(imagesPath+"/family/{family}", "Get the newest image of an image family").Requiring(imagesReadable),

		httpapi.Get(zonePath+"/machineTypes", "List the machine types of a zone", iam.PermMachineTypesList),
		httpapi.Get(zonePath+"/machineTypes/{machineType}", "Get a machine type", iam.PermMachineTypesGet),
		httpapi.Get(projectPath+"/aggregated/machineTypes", "List the machine types per zone", iam.PermMachineTypesList),
		httpapi.Get(zonePath+"/diskTypes", "List the disk types of a zone", iam.PermDiskTypesList),
		httpapi.Get(zonePath+"/diskTypes/{diskType}", "Get a disk type", iam.PermDiskTypesGet),
		httpapi.Get(projectPath+"/aggregated/diskTypes", "List the disk types per zone", iam.PermDiskTypesList),

		httpapi.Post(disksPath, "Create a disk, blank or from an image; returns an operation", iam.PermDisksCreate),
		httpapi.Get(disksPath, "List the disks of a zone", iam.PermDisksList),
		httpapi.Get(disksPath+"/{disk}", "Get a disk", iam.PermDisksGet),
		httpapi.Delete(disksPath+"/{disk}", "Delete a disk nothing uses; returns an operation", iam.PermDisksDelete),
		httpapi.Post(disksPath+"/{disk}/resize", "Grow a disk; returns an operation", iam.PermDisksResize),
		httpapi.Post(disksPath+"/{disk}/setLabels", "Replace the labels of a disk; returns an operation", iam.PermDisksSetLabels),
		httpapi.Get(projectPath+"/aggregated/disks", "List the disks of a project per zone", iam.PermDisksList),

		httpapi.Post(instancesPath, "Create an instance, with a new boot disk or an existing one; returns an operation").Requiring(instanceDisks),
		httpapi.Get(instancesPath, "List the instances of a zone", iam.PermInstancesList),
		httpapi.Get(instancePath, "Get an instance", iam.PermInstancesGet),
		httpapi.Delete(instancePath, "Delete an instance and the disks attached with autoDelete; returns an operation", iam.PermInstancesDelete),
		httpapi.Post(instancePath+"/start", "Start a stopped instance; returns an operation", iam.PermInstancesStart),
		httpapi.Post(instancePath+"/stop", "Stop a running instance; returns an operation", iam.PermInstancesStop),
		httpapi.Post(instancePath+"/reset", "Power a running instance off and on again; returns an operation", iam.PermInstancesReset),
		httpapi.Post(instancePath+"/setMetadata", "Replace the metadata of an instance, read by its guest at the next boot; returns an operation", iam.PermInstancesSetMetadata),
		httpapi.Post(instancePath+"/setLabels", "Replace the labels of an instance; returns an operation", iam.PermInstancesSetLabels),
		httpapi.Post(instancePath+"/setTags", "Replace the network tags of an instance; returns an operation", iam.PermInstancesSetTags),
		httpapi.Post(instancePath+"/attachDisk", "Attach a disk to an instance, running or not; returns an operation", iam.PermInstancesAttachDisk, iam.PermDisksUse),
		httpapi.Post(instancePath+"/addAccessConfig", "Give an instance an external address, ephemeral or static; returns an operation").Requiring(instanceAccess),
		httpapi.Post(instancePath+"/deleteAccessConfig", "Take the external address of an instance away; returns an operation", iam.PermInstancesDeleteAccessConfig),
		httpapi.Post(instancePath+"/detachDisk", "Detach a disk from an instance by its device name; returns an operation", iam.PermInstancesDetachDisk),
		httpapi.Get(instancePath+"/serialPort", "Read what an instance wrote to its first serial port", iam.PermInstancesGetSerialPortOutput),
		httpapi.Get(projectPath+"/aggregated/instances", "List the instances of a project per zone", iam.PermInstancesList),

		httpapi.Get(projectPath+"/global/operations/{operation}", "Poll a global operation").Requiring(targetReadable),
		httpapi.Post(projectPath+"/global/operations/{operation}/wait", "Wait for a global operation, for a bounded time").Requiring(targetReadable),
		httpapi.Get(regionPath+"/operations/{operation}", "Poll a regional operation").Requiring(targetReadable),
		httpapi.Post(regionPath+"/operations/{operation}/wait", "Wait for a regional operation, for a bounded time").Requiring(targetReadable),
		httpapi.Get(zonePath+"/operations/{operation}", "Poll a zonal operation").Requiring(targetReadable),
		httpapi.Post(zonePath+"/operations/{operation}/wait", "Wait for a zonal operation, for a bounded time").Requiring(targetReadable),
	}
}
