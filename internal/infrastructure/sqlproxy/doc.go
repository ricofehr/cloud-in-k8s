// Package sqlproxy is the TCP forwarder that sits in front of the database servers of a Cloud
// SQL instance: it holds the addresses clients connect to, lets only the sources an allowlist
// names through, and passes each connection, TLS included, to one target that it resolves anew
// for every connection.
package sqlproxy
