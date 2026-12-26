package servicenetworkingv1

import (
	"github.com/ricofehr/cloud-in-k8s/internal/domain/iam"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/httpapi"
)

const connectionsPath = "/v1/services/{service}/connections"

// Routes lists the Service Networking methods the platform implements.
func Routes() []httpapi.Route {
	return []httpapi.Route{
		httpapi.Post(connectionsPath, "Connect a network to the service producer with reserved ranges; returns an operation",
			iam.PermServiceNetworkingAddPeering, iam.PermGlobalAddressesUse),
		httpapi.Get(connectionsPath, "List the connections of the network named by the network query parameter: none or one",
			iam.PermServiceNetworkingGet),
		httpapi.Patch(connectionsPath+"/{connection}", "Replace the reserved ranges of the connection of the network in the body, "+
			"whatever the connection name; removing a range needs force; returns an operation",
			iam.PermServiceNetworkingAddPeering, iam.PermGlobalAddressesUse),
		httpapi.Post(connectionsPath+"/{connection}", "deleteConnection: delete the connection of the consumer network in the body, "+
			"refused while producer services use it; the :deleteConnection suffix is accepted too; returns an operation",
			iam.PermServiceNetworkingDeleteConnection),
		httpapi.Get("/v1/operations/{operation}", "Get an operation of a connection", iam.PermServiceNetworkingGet),
	}
}
