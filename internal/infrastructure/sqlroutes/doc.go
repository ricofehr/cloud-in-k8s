// Package sqlroutes sets up, inside the network namespace of the front proxy of a Cloud SQL
// instance, the public address the instance holds on the external network and the routing that
// makes the replies to its clients leave through that network.
//
// The interface is a plain layer 2 attachment of the cluster's external network: nothing assigns
// it an address, so the pod gives itself the one the platform reserved for the instance. The
// default route stays on the cluster network, which the proxy needs to reach the database
// servers, so the replies from the public address are sent through a table of their own.
package sqlroutes
