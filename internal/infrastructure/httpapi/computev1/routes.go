package computev1

import (
	"github.com/ricofehr/gcp-in-k8s/internal/domain/iam"
	"github.com/ricofehr/gcp-in-k8s/internal/infrastructure/httpapi"
)

const (
	projectPath     = "/v1/projects/{project}"
	regionPath      = projectPath + "/regions/{region}"
	networksPath    = projectPath + "/global/networks"
	firewallsPath   = projectPath + "/global/firewalls"
	subnetworksPath = regionPath + "/subnetworks"
	routersPath     = regionPath + "/routers"

	targetReadable = "read access to the resource the operation targets"
)

// Routes lists the methods of the Compute Engine API the platform implements.
func Routes() []httpapi.Route {
	return []httpapi.Route{
		httpapi.Get(projectPath+"/regions", "List the regions of the installation", iam.PermRegionsList),
		httpapi.Get(regionPath, "Get a region", iam.PermRegionsGet),
		httpapi.Get(projectPath+"/zones", "List the zones of the installation", iam.PermZonesList),
		httpapi.Get(projectPath+"/zones/{zone}", "Get a zone", iam.PermZonesGet),

		httpapi.Post(networksPath, "Create a VPC network; returns an operation", iam.PermNetworksCreate),
		httpapi.Get(networksPath, "List the networks of a project", iam.PermNetworksList),
		httpapi.Get(networksPath+"/{network}", "Get a network", iam.PermNetworksGet),
		httpapi.Delete(networksPath+"/{network}", "Delete a network nothing depends on; returns an operation", iam.PermNetworksDelete),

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

		httpapi.Get(projectPath+"/global/operations/{operation}", "Poll a global operation").Requiring(targetReadable),
		httpapi.Post(projectPath+"/global/operations/{operation}/wait", "Wait for a global operation, for a bounded time").Requiring(targetReadable),
		httpapi.Get(regionPath+"/operations/{operation}", "Poll a regional operation").Requiring(targetReadable),
		httpapi.Post(regionPath+"/operations/{operation}/wait", "Wait for a regional operation, for a bounded time").Requiring(targetReadable),
	}
}
