#!/usr/bin/env bash
#
# Dataplane check of Cloud SQL on CloudNativePG: a network, a subnetwork, an allocated range and
# a private services connection are made with gcloud and the Service Networking API, then an
# instance with a private network, a database and a user are made with gcloud, and a client pod
# on the subnetwork proves what a tenant can and cannot do: reach the instance through its
# private address over verified TLS, create a table, and nothing more. A user created through
# the API creates databases and roles and reads the table of another user, but cannot make a role
# a superuser or give it the right to run programs, and its password can be changed and the user
# deleted. A pod on another network reaches nothing, and neither does a client of the external
# network that routes to the private address. The instance has a public address too, and so has
# a second one with no private
# network: a client outside the cluster that is authorized reaches both, one that is not is closed,
# and deleting the proxy pods keeps both addresses. The first instance has a database flag that
# needs a restart patched, which its operation ends on, is restarted without losing a row or an
# address, and has its disk grown. It then becomes REGIONAL and
# loses its primary pod: the standby takes over and the same addresses answer with the data
# written before. Stopping it (activationPolicy NEVER) removes its servers and closes the
# addresses, and starting it again brings the data back. The second instance is backed up, with
# point-in-time recovery: an on-demand backup run is taken and listed, a clone is made as the data
# was between a row's insertion and its deletion, and the table dropped on the instance comes back
# with a restore of the backup, under a new server certificate authority; deleting the run takes
# it off the list for good. It needs a cluster running Kube-OVN, Multus, the CloudNativePG
# operator and its Barman Cloud plugin, an S3 bucket the gateway is installed with
# (sql.backupStore), a gateway installed with the network backend and the SQL backend enabled,
# and kubectl pointing at that cluster. The check that a client of the external network cannot
# reach a private address runs "sudo nsenter" on the host of the Docker containers.
#
# Usage: run.sh <gateway-url> <admin-key-file>
#
# Environment:
#   E2E_REGION           Region of the installation to use (default: us-central1).
#   E2E_PROBE_IMAGE      Image of the probe pods; it must provide /agnhost.
#   E2E_CLIENT_IMAGE     Image of the client pod; it must provide psql and sleep (default: the
#                        PostgreSQL 17 image of the chart's catalogue).
#   E2E_OUTSIDE_ALLOWED  Name of a Docker container on the network of the cluster's external
#                        network, outside the cluster, that provides psql: the client authorized
#                        to reach the public addresses (required).
#   E2E_OUTSIDE_ALLOWED_ADDRESS
#                        Its address (required).
#   E2E_OUTSIDE_DENIED   Name of a second such container, whose address is not authorized
#                        (required).
#   E2E_INSTANCE_TIMEOUT Seconds to wait for an instance to become RUNNABLE, or for the operation
#                        of a change of its settings to end (default: 600).

set -euo pipefail

script_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
readonly script_dir
# The probe pods and the connection checks are those of the network suite.
# shellcheck source=test/e2e/network/run.sh
source "${script_dir}/../network/run.sh"

readonly CLIENT_IMAGE="${E2E_CLIENT_IMAGE:-ghcr.io/cloudnative-pg/postgresql:17-standard-trixie@sha256:dc2d793bc3dcadc6b956ebe666f0f16e56e8112feda6d3940b9f7d6f37cd7e8b}"
readonly INSTANCE_TIMEOUT="${E2E_INSTANCE_TIMEOUT:-600}"
readonly INSTANCE=e2e-sql
readonly DATABASE=e2edb
readonly DB_USER=e2e-user
readonly DB_PASSWORD='e2e-passw0rd'
# The users of the check of the rights of the users the API creates: one owns a table, the other
# administers, has its password changed and is deleted.
readonly RIGHTS_OWNER=rights_owner
readonly RIGHTS_APP=rights_app
readonly RIGHTS_PASSWORD='e2e-rights-passw0rd'
readonly RIGHTS_NEW_PASSWORD='e2e-rights-new-passw0rd'
readonly SQL_PORT=5432
readonly RANGE=e2e-sql-range
readonly PUBLIC_INSTANCE=e2e-sql-public
readonly CLONE_INSTANCE=e2e-sql-clone
readonly OUTSIDE_ALLOWED="${E2E_OUTSIDE_ALLOWED:-}"
readonly OUTSIDE_ALLOWED_ADDRESS="${E2E_OUTSIDE_ALLOWED_ADDRESS:-}"
readonly OUTSIDE_DENIED="${E2E_OUTSIDE_DENIED:-}"
# Seconds a client is given to reach an address again after its proxy was replaced.
readonly RECONNECT_TIMEOUT=180
# Seconds the database cluster is given to promote its standby, and to have both servers ready.
readonly CLUSTER_TIMEOUT=300
# What the backed up table holds when the backup is taken, and with the row of the clone's moment.
readonly BACKUP_NOTES='before-backup'
readonly CLONE_NOTES='before-backup,kept'
# What the table of the suite holds once the failover check has written to it.
readonly ROWS_BEFORE_FAILOVER='hello,before-failover'
readonly ROWS_AFTER_FAILOVER='hello,before-failover,after-failover'

#######################################
# Starts a client pod on a subnetwork: the PostgreSQL image, kept running, with the routes and
# the security groups of a probe pod. Its /tmp holds the CA certificate of the instance.
# Globals:
#   NAMESPACE, REGION, CLIENT_IMAGE
# Arguments:
#   Pod name, network, subnetwork.
#######################################
sql_client() {
  local name="$1" network="$2" subnetwork="$3"
  local attachment gateway provider groups
  attachment="$(status_of computesubnetwork "${REGION}.${subnetwork}" attachment)"
  [[ -n "${attachment}" ]] || fail "subnetwork ${subnetwork} publishes no attachment"
  gateway="$(gcloud compute networks subnets describe "${subnetwork}" --project="${PROJECT}" \
    --region="${REGION}" --format='value(gatewayAddress)')"
  provider="${attachment}.${NAMESPACE}.ovn"
  groups="$(status_of computenetwork "${network}" securityGroup)"
  [[ -n "${groups}" ]] || fail "network ${network} publishes no security group"

  kubectl apply --filename - <<EOF
apiVersion: v1
kind: Pod
metadata:
  name: ${name}
  namespace: ${NAMESPACE}
  annotations:
    k8s.v1.cni.cncf.io/networks: ${NAMESPACE}/${attachment}
    ${provider}.kubernetes.io/port_security: "true"
    ${provider}.kubernetes.io/security_groups: ${groups}
    ${provider}.kubernetes.io/routes: '[{"dst":"10.0.0.0/8","gw":"${gateway}"}]'
spec:
  automountServiceAccountToken: false
  terminationGracePeriodSeconds: 1
  securityContext:
    runAsNonRoot: true
    runAsUser: 65532
    seccompProfile:
      type: RuntimeDefault
  containers:
    - name: client
      image: ${CLIENT_IMAGE}
      command: ["sleep", "3600"]
      securityContext:
        allowPrivilegeEscalation: false
        readOnlyRootFilesystem: true
        capabilities:
          drop: ["ALL"]
      volumeMounts:
        - name: tmp
          mountPath: /tmp
  volumes:
    - name: tmp
      emptyDir: {}
EOF
}

#######################################
# Runs psql in the client pod, as a user, over TLS verified against the instance's CA.
# Globals:
#   NAMESPACE, DATABASE, SQL_PORT
# Arguments:
#   Host, user, password, then psql's arguments.
#######################################
psql_as() {
  local host="$1" user="$2" password="$3"
  shift 3
  kubectl --namespace "${NAMESPACE}" exec client-sql -- env "PGPASSWORD=${password}" PGCONNECT_TIMEOUT=10 \
    psql "host=${host} port=${SQL_PORT} dbname=${DATABASE} user=${user} sslmode=verify-ca sslrootcert=/tmp/ca.crt" \
    --no-psqlrc --quiet "$@"
}

#######################################
# Waits until an instance is RUNNABLE, failing if it is not within the time allowed.
# Globals:
#   PROJECT, INSTANCE_TIMEOUT
# Arguments:
#   Instance name.
#######################################
wait_runnable() {
  local deadline=$((SECONDS + INSTANCE_TIMEOUT)) state=""
  while ((SECONDS < deadline)); do
    state="$(gcloud sql instances describe "$1" --project="${PROJECT}" --format='value(state)')"
    [[ "${state}" != RUNNABLE ]] || return 0
    sleep 5
  done
  fail "instance $1 is ${state:-without a state}, not RUNNABLE, after ${INSTANCE_TIMEOUT}s"
}

#######################################
# Runs a gcloud command that changes something and waits for its operation, within the time
# allowed: gcloud would wait with no deadline of its own.
# Globals:
#   PROJECT, INSTANCE_TIMEOUT
# Arguments:
#   The command and its arguments, which this function adds --async to.
#######################################
run_async() {
  local operation
  operation="$("$@" --async --format='value(name)')"
  [[ -n "${operation}" ]] || fail "$* answered with no operation"
  gcloud sql operations wait "${operation}" --project="${PROJECT}" --timeout="${INSTANCE_TIMEOUT}"
}

#######################################
# Patches an instance and waits for the operation.
# Globals:
#   PROJECT
# Arguments:
#   Instance name, then the flags of gcloud sql instances patch.
#######################################
patch_instance() {
  local name="$1"
  shift
  run_async gcloud sql instances patch "${name}" --project="${PROJECT}" "$@"
}

#######################################
# Prints what gcloud reports of an instance, as a value format key.
# Globals:
#   PROJECT
# Arguments:
#   Instance name, key.
#######################################
instance_field() {
  gcloud sql instances describe "$1" --project="${PROJECT}" --format="value($2)"
}

#######################################
# Prints a field of the database cluster of an instance, by its jsonpath.
# Globals:
#   NAMESPACE
# Arguments:
#   Cluster name, jsonpath of the field, such as .status.currentPrimary.
#######################################
cluster_field() {
  kubectl --namespace "${NAMESPACE}" get clusters.postgresql.cnpg.io "$1" --output "jsonpath={$2}"
}

#######################################
# Prints the names of the pods of the servers of a database cluster, one per line.
# Globals:
#   NAMESPACE
# Arguments:
#   Cluster name.
#######################################
server_pods() {
  kubectl --namespace "${NAMESPACE}" get pods --selector "cnpg.io/cluster=$1,cnpg.io/podRole=instance" --output name
}

#######################################
# Waits until a database cluster is healthy with the number of servers ready that is asked for,
# failing if it is not within the time allowed.
# Globals:
#   CLUSTER_TIMEOUT
# Arguments:
#   Cluster name, number of servers.
#######################################
wait_servers_ready() {
  local deadline=$((SECONDS + CLUSTER_TIMEOUT))
  while ((SECONDS < deadline)); do
    if [[ "$(cluster_field "$1" .status.phase)" == 'Cluster in healthy state' &&
      "$(cluster_field "$1" .status.readyInstances)" == "$2" ]]; then
      return 0
    fi
    sleep 5
  done
  fail "cluster $1 does not have $2 servers ready within ${CLUSTER_TIMEOUT}s"
}

#######################################
# Waits until the client of the subnetwork connects to a private address, failing if it does not
# within the time allowed.
# Globals:
#   DB_USER, DB_PASSWORD, RECONNECT_TIMEOUT
# Arguments:
#   Private address.
#######################################
wait_private() {
  local deadline=$((SECONDS + RECONNECT_TIMEOUT))
  until psql_as "$1" "${DB_USER}" "${DB_PASSWORD}" --command 'select 1' >/dev/null 2>&1; do
    ((SECONDS < deadline)) || fail "the client of the subnetwork does not reach $1 within ${RECONNECT_TIMEOUT}s"
    sleep 2
  done
}

#######################################
# Prints the notes of the suite's table, in the order of their ids and comma separated, as the
# client of the subnetwork reads them at a private address.
# Arguments:
#   Private address.
#######################################
notes_private() {
  psql_as "$1" "${DB_USER}" "${DB_PASSWORD}" --tuples-only --no-align \
    --command "select string_agg(note, ',' order by id) from t"
}

#######################################
# Prints the same notes as the authorized client outside the cluster reads them at a public
# address.
# Globals:
#   OUTSIDE_ALLOWED
# Arguments:
#   Public address.
#######################################
notes_public() {
  psql_outside "${OUTSIDE_ALLOWED}" "$1" --tuples-only --no-align \
    --command "select string_agg(note, ',' order by id) from t"
}

#######################################
# Runs psql in a container outside the cluster, as the suite's user, over TLS verified against
# the CA certificate the container was given.
# Globals:
#   DATABASE, DB_USER, DB_PASSWORD, SQL_PORT
# Arguments:
#   Container name, host, then psql's arguments.
#######################################
psql_outside() {
  local client="$1" host="$2"
  shift 2
  docker exec "${client}" env "PGPASSWORD=${DB_PASSWORD}" PGCONNECT_TIMEOUT=10 \
    psql "host=${host} port=${SQL_PORT} dbname=${DATABASE} user=${DB_USER} sslmode=verify-ca sslrootcert=/tmp/ca-${host}.crt" \
    --no-psqlrc --quiet "$@"
}

#######################################
# Gives the clients outside the cluster the CA certificate of the instance at an address: each
# instance has its own, and a client holds one file per address.
# Globals:
#   OUTSIDE_ALLOWED, OUTSIDE_DENIED
# Arguments:
#   The public address, the file holding the CA certificate.
#######################################
give_ca_outside() {
  local client
  for client in "${OUTSIDE_ALLOWED}" "${OUTSIDE_DENIED}"; do
    docker exec -i "${client}" sh -c "cat > /tmp/ca-$1.crt" <"$2"
  done
}

#######################################
# Waits until a client outside the cluster connects to an address, failing if it does not within
# the time allowed.
# Globals:
#   OUTSIDE_ALLOWED
# Arguments:
#   Address, seconds to wait.
#######################################
wait_outside() {
  local deadline=$((SECONDS + $2))
  while ((SECONDS < deadline)); do
    if psql_outside "${OUTSIDE_ALLOWED}" "$1" --command 'select 1' >/dev/null 2>&1; then
      return 0
    fi
    sleep 2
  done
  fail "the authorized client does not reach $1 within $2s"
}

#######################################
# Prints the addresses of an instance, one per line and sorted, as its API reports them.
# Globals:
#   PROJECT
# Arguments:
#   Instance name.
#######################################
addresses_of() {
  gcloud sql instances describe "$1" --project="${PROJECT}" --format=json |
    jq --raw-output '[.ipAddresses[]? | "\(.type) \(.ipAddress)"] | sort | .[]'
}

#######################################
# What a client outside the cluster can do with the public address of an instance: the one that
# is authorized logs in over verified TLS, and the PostgreSQL server sees the proxy as the
# client; the one that is not authorized is closed.
# Globals:
#   OUTSIDE_ALLOWED, OUTSIDE_ALLOWED_ADDRESS, OUTSIDE_DENIED, SQL_PORT
# Arguments:
#   The public address, the file holding the CA certificate of the instance.
#######################################
check_public() {
  local address="$1" ca_file="$2" output seen

  step "public address ${address}: an authorized source connects, another is closed"
  give_ca_outside "${address}" "${ca_file}"
  wait_outside "${address}" 120
  [[ "$(psql_outside "${OUTSIDE_ALLOWED}" "${address}" --tuples-only --no-align --command 'show ssl')" == on ]] ||
    fail "the connection to the public address did not use TLS"
  seen="$(psql_outside "${OUTSIDE_ALLOWED}" "${address}" --tuples-only --no-align --command 'select inet_client_addr()')"
  [[ -n "${seen}" && "${seen}" != "${OUTSIDE_ALLOWED_ADDRESS}" ]] ||
    fail "the server sees the client at '${seen}': it should see the proxy, not ${OUTSIDE_ALLOWED_ADDRESS}"
  echo "open:    ${OUTSIDE_ALLOWED_ADDRESS} logs in at ${address} over verified TLS; the server sees the proxy at ${seen}"
  if output="$(psql_outside "${OUTSIDE_DENIED}" "${address}" --command 'select 1' 2>&1)"; then
    fail "a source that is not authorized logged in at ${address}"
  fi
  # A refusal for a missing certificate file would prove nothing about the proxy.
  grep -q 'root certificate' <<<"${output}" && fail "the denied client failed on its certificate, not on the proxy: ${output}"
  echo "closed:  a source that is not authorized (${output##*$'\n'})"
  if psql_outside "${OUTSIDE_ALLOWED}" "${address}" --command 'select 1' >/dev/null 2>&1; then
    echo "open:    the authorized source still connects"
  else
    fail "the authorized source stopped connecting after the other one was refused"
  fi
}

#######################################
# Deletes the pods of the front proxies: the instances keep their addresses, and the clients
# reach them again at the same ones as soon as the replacement is up.
# Globals:
#   NAMESPACE, PROJECT, INSTANCE, PUBLIC_INSTANCE, RECONNECT_TIMEOUT, OUTSIDE_ALLOWED
# Arguments:
#   The public and the private address of the first instance, the public address of the second.
#######################################
check_proxy_replacement() {
  local public="$1" private="$2" public_only="$3" before_main before_public
  before_main="$(addresses_of "${INSTANCE}")"
  before_public="$(addresses_of "${PUBLIC_INSTANCE}")"

  step "the proxy pods are deleted: both addresses of the instance and the public one of the other stay"
  kubectl --namespace "${NAMESPACE}" delete pod --selector cloudk8s.dev/sql-proxy --wait
  wait_outside "${public}" "${RECONNECT_TIMEOUT}"
  wait_outside "${public_only}" "${RECONNECT_TIMEOUT}"
  wait_private "${private}"
  [[ "$(addresses_of "${INSTANCE}")" == "${before_main}" ]] ||
    fail "the addresses of ${INSTANCE} changed: ${before_main} became $(addresses_of "${INSTANCE}")"
  [[ "$(addresses_of "${PUBLIC_INSTANCE}")" == "${before_public}" ]] ||
    fail "the address of ${PUBLIC_INSTANCE} changed: ${before_public} became $(addresses_of "${PUBLIC_INSTANCE}")"
  [[ "$(psql_outside "${OUTSIDE_ALLOWED}" "${public}" --tuples-only --no-align --command 'select note from t where id = 1')" == hello ]] ||
    fail "the row written before the proxy was replaced is not there"
  echo "kept:    ${public} and ${private} of ${INSTANCE}, ${public_only} of ${PUBLIC_INSTANCE}, and the clients are back"
}

#######################################
# Makes the instance REGIONAL: the database cluster gets a second server, in sync, and the
# instance reports a secondary zone.
# Globals:
#   NAMESPACE, INSTANCE
# Arguments:
#   The instance's cluster name.
#######################################
check_regional() {
  local cluster="$1" servers
  step "gcloud: the instance is patched to REGIONAL: a second server, a secondary zone"
  patch_instance "${INSTANCE}" --availability-type=REGIONAL
  [[ "$(instance_field "${INSTANCE}" settings.availabilityType)" == REGIONAL ]] || fail "the instance is not regional"
  [[ -n "$(instance_field "${INSTANCE}" secondaryGceZone)" ]] || fail "a regional instance reports no secondary zone"
  [[ "$(cluster_field "${cluster}" .spec.instances)" == 2 ]] || fail "the cluster of a regional instance does not ask for two servers"
  wait_servers_ready "${cluster}" 2
  servers="$(server_pods "${cluster}" | wc -l)"
  [[ "${servers// /}" == 2 ]] || fail "expected two server pods in ${cluster}, got ${servers}"
  echo "regional: ${INSTANCE} runs two servers ($(server_pods "${cluster}" | tr '\n' ' '))"
}

#######################################
# Deletes the primary pod of the regional instance: the standby is promoted, and the clients
# reach the same addresses again, with the data written before.
# Globals:
#   NAMESPACE, INSTANCE, DB_USER, DB_PASSWORD, RECONNECT_TIMEOUT, CLUSTER_TIMEOUT
# Arguments:
#   The instance's cluster name, its private address, its public address.
#######################################
check_failover() {
  local cluster="$1" private="$2" public="$3" before primary successor deadline
  before="$(addresses_of "${INSTANCE}")"

  step "failover: the primary pod is deleted, the standby takes over at the same addresses"
  psql_as "${private}" "${DB_USER}" "${DB_PASSWORD}" --command "insert into t values (2, 'before-failover')"
  primary="$(cluster_field "${cluster}" .status.currentPrimary)"
  [[ -n "${primary}" ]] || fail "cluster ${cluster} reports no primary"
  kubectl --namespace "${NAMESPACE}" delete pod "${primary}" --grace-period=1 --wait=false
  deadline=$((SECONDS + CLUSTER_TIMEOUT))
  while :; do
    successor="$(cluster_field "${cluster}" .status.currentPrimary)"
    [[ -n "${successor}" && "${successor}" != "${primary}" ]] && break
    ((SECONDS < deadline)) || fail "the primary of ${cluster} is still ${primary} ${CLUSTER_TIMEOUT}s after its pod was deleted"
    sleep 2
  done
  echo "promote: ${successor} took over from ${primary}"
  wait_private "${private}"
  wait_outside "${public}" "${RECONNECT_TIMEOUT}"
  [[ "$(notes_private "${private}")" == "${ROWS_BEFORE_FAILOVER}" ]] ||
    fail "the rows written before the failover are not there at ${private}"
  [[ "$(notes_public "${public}")" == "${ROWS_BEFORE_FAILOVER}" ]] ||
    fail "the rows written before the failover are not there at ${public}"
  psql_as "${private}" "${DB_USER}" "${DB_PASSWORD}" --command "insert into t values (3, 'after-failover')"
  [[ "$(notes_public "${public}")" == "${ROWS_AFTER_FAILOVER}" ]] || fail "a row written after the failover is not read back"
  [[ "$(addresses_of "${INSTANCE}")" == "${before}" ]] ||
    fail "the addresses of ${INSTANCE} changed: ${before} became $(addresses_of "${INSTANCE}")"
  echo "kept:    ${private} and ${public} answer again, with the data of before and a new row"
  wait_servers_ready "${cluster}" 2
  echo "synced:  the deleted server is back as the standby"
}

#######################################
# Stops the instance with activationPolicy NEVER: no server pod is left, the volumes and the
# addresses are, and nothing answers. Starting it again brings the data back.
# Globals:
#   NAMESPACE, INSTANCE, INSTANCE_TIMEOUT, DB_USER, DB_PASSWORD, RECONNECT_TIMEOUT
# Arguments:
#   The instance's cluster name, its private address, its public address.
#######################################
check_stop_start() {
  local cluster="$1" private="$2" public="$3" before attempt volumes
  before="$(addresses_of "${INSTANCE}")"

  step "gcloud: the instance is stopped (activationPolicy NEVER): no server, the volumes and addresses kept"
  patch_instance "${INSTANCE}" --activation-policy=NEVER
  [[ "$(instance_field "${INSTANCE}" settings.activationPolicy)" == NEVER ]] || fail "the instance was not stopped"
  # gcloud shows an instance whose policy is NEVER as STOPPED, over the RUNNABLE state the API reports.
  [[ "$(instance_field "${INSTANCE}" state)" == STOPPED ]] || fail "a stopped instance does not show as STOPPED"
  for ((attempt = 0; attempt < 24; attempt++)); do
    [[ -z "$(server_pods "${cluster}")" ]] && break
    sleep 5
  done
  [[ -z "$(server_pods "${cluster}")" ]] || fail "servers of ${cluster} still run after the instance was stopped: $(server_pods "${cluster}")"
  volumes="$(kubectl --namespace "${NAMESPACE}" get persistentvolumeclaims --selector "cnpg.io/cluster=${cluster}" --output name)"
  [[ -n "${volumes}" ]] || fail "the volumes of ${cluster} are gone"
  if psql_as "${private}" "${DB_USER}" "${DB_PASSWORD}" --command 'select 1' >/dev/null 2>&1; then
    fail "a stopped instance accepts connections at ${private}"
  fi
  if psql_outside "${OUTSIDE_ALLOWED}" "${public}" --command 'select 1' >/dev/null 2>&1; then
    fail "a stopped instance accepts connections at ${public}"
  fi
  [[ "$(addresses_of "${INSTANCE}")" == "${before}" ]] || fail "the addresses of ${INSTANCE} changed while it was stopped"
  echo "stopped: no server pod, ${volumes//$'\n'/ } kept, no connection at ${private} nor ${public}"

  step "gcloud: the instance is started again (activationPolicy ALWAYS): the data is back"
  patch_instance "${INSTANCE}" --activation-policy=ALWAYS
  wait_runnable "${INSTANCE}"
  wait_servers_ready "${cluster}" 2
  wait_private "${private}"
  wait_outside "${public}" "${RECONNECT_TIMEOUT}"
  [[ "$(notes_private "${private}")" == "${ROWS_AFTER_FAILOVER}" ]] || fail "the rows are not there at ${private} after the start"
  [[ "$(notes_public "${public}")" == "${ROWS_AFTER_FAILOVER}" ]] || fail "the rows are not there at ${public} after the start"
  [[ "$(addresses_of "${INSTANCE}")" == "${before}" ]] || fail "the addresses of ${INSTANCE} changed across the stop"
  echo "started: ${private} and ${public} answer, with every row"
}

#######################################
# What a client of the external network can do with the private address of an instance: nothing.
# The pod is a host of both networks, and without a listener bound to its interface it accepts a
# connection to the private address from the external one, past the authorized networks. The
# client that is not authorized gets a route to the private address through the external network,
# which is as far as a host of that network can go, and its connection must be refused.
# Globals:
#   OUTSIDE_DENIED, SQL_PORT
# Arguments:
#   The private address, the file holding the CA certificate of the instance.
#######################################
check_private_closed_outside() {
  local private="$1" ca_file="$2" pid output neighbour
  step "private address ${private}: a client of the external network that routes to it is refused"
  give_ca_outside "${private}" "${ca_file}"
  pid="$(docker inspect --format '{{.State.Pid}}' "${OUTSIDE_DENIED}")"
  sudo nsenter --target "${pid}" --net ip route replace "${private}/32" dev eth0
  output="$(psql_outside "${OUTSIDE_DENIED}" "${private}" --command 'select 1' 2>&1)" && {
    sudo nsenter --target "${pid}" --net ip route delete "${private}/32" dev eth0
    fail "a client of the external network logged in at the private address ${private}"
  }
  neighbour="$(sudo nsenter --target "${pid}" --net ip neighbour show "${private}")"
  sudo nsenter --target "${pid}" --net ip route delete "${private}/32" dev eth0
  grep -q 'root certificate' <<<"${output}" && fail "the denied client failed on its certificate, not on the proxy: ${output}"
  # A refusal comes from the pod itself, which proves the route reaches it. A connection that
  # times out proves it only when the pod answered the address resolution.
  if ! grep -q 'refused' <<<"${output}" && ! grep -Eq 'REACHABLE|STALE|DELAY|PROBE' <<<"${neighbour}"; then
    fail "the route to ${private} does not reach the pod, so the refusal proves nothing: ${output} (${neighbour:-no neighbour})"
  fi
  echo "closed:  a client of the external network with a route to ${private} (${output##*$'\n'})"
}

#######################################
# Patches a database flag that only a restart applies: the operation ends once the server runs
# with it, not before, so the very first look at the setting finds it changed.
# Globals:
#   INSTANCE, DB_USER, DB_PASSWORD
# Arguments:
#   The private address of the instance.
#######################################
check_database_flags() {
  local private="$1"
  step "gcloud: a flag that needs a restart is patched: the operation ends when the server runs with it"
  [[ "$(psql_as "${private}" "${DB_USER}" "${DB_PASSWORD}" --tuples-only --no-align --command 'show max_connections')" != 200 ]] ||
    fail "max_connections is 200 before the flag was patched"
  patch_instance "${INSTANCE}" --database-flags=max_connections=200
  # The server may be restarting: a connection is waited for, the value it reads is not.
  wait_private "${private}"
  [[ "$(psql_as "${private}" "${DB_USER}" "${DB_PASSWORD}" --tuples-only --no-align --command 'show max_connections')" == 200 ]] ||
    fail "the operation of the patch is DONE, and max_connections is not 200"
  echo "flag:    max_connections is 200 as soon as the operation is DONE"
}

#######################################
# CloudNativePG makes a role owning the database it initialises a database cluster with, and keeps
# its password in clear in a Secret. The platform names both cloudsqladmin and declares the role
# unable to log in, so that no login is left that the API does not list.
# Globals:
#   NAMESPACE
# Arguments:
#   Cluster name.
#######################################
check_no_initial_login() {
  local primary
  step "initialisation: the role CloudNativePG makes to own its database cannot log in"
  primary="$(cluster_field "$1" .status.currentPrimary)"
  [[ -n "${primary}" ]] || fail "cluster $1 reports no primary"
  [[ "$(primary_sql "${primary}" "select count(*) from pg_roles where rolname = 'cloudsqladmin' and not rolcanlogin")" == 1 ]] ||
    fail "the role cloudsqladmin of $1 is missing or can log in"
  [[ "$(primary_sql "${primary}" "select count(*) from pg_roles where rolname = 'app'")" == 0 ]] ||
    fail "cluster $1 holds a role app no caller asked for"
  echo "closed:  cloudsqladmin cannot log in on $1, and no role app exists"
}

#######################################
# Prints when the PostgreSQL server of an instance was started, in seconds.
# Globals:
#   DB_USER, DB_PASSWORD
# Arguments:
#   The private address of the instance.
#######################################
server_start_time() {
  psql_as "$1" "${DB_USER}" "${DB_PASSWORD}" --tuples-only --no-align --command 'select extract(epoch from pg_postmaster_start_time())::bigint'
}

#######################################
# Restarts the instance: the server starts again, and the row written before and the addresses
# are the same.
# Globals:
#   INSTANCE, DB_USER, DB_PASSWORD, RECONNECT_TIMEOUT
# Arguments:
#   The private address of the instance, its public address.
#######################################
check_restart() {
  local private="$1" public="$2" addresses started
  addresses="$(addresses_of "${INSTANCE}")"

  step "gcloud: the instance is restarted: the server starts again, the row and the addresses are kept"
  psql_as "${private}" "${DB_USER}" "${DB_PASSWORD}" --command 'create table r (id integer primary key, note text)'
  psql_as "${private}" "${DB_USER}" "${DB_PASSWORD}" --command "insert into r values (1, 'before-restart')"
  started="$(server_start_time "${private}")"
  run_async gcloud sql instances restart "${INSTANCE}" --project="${PROJECT}"
  wait_runnable "${INSTANCE}"
  wait_private "${private}"
  wait_outside "${public}" "${RECONNECT_TIMEOUT}"
  [[ "$(server_start_time "${private}")" -gt "${started}" ]] || fail "the server of ${INSTANCE} was not restarted"
  [[ "$(psql_as "${private}" "${DB_USER}" "${DB_PASSWORD}" --tuples-only --no-align --command 'select note from r where id = 1')" == before-restart ]] ||
    fail "the row written before the restart is not there"
  [[ "$(addresses_of "${INSTANCE}")" == "${addresses}" ]] || fail "the addresses of ${INSTANCE} changed across the restart"
  echo "restart: the server started again, the row and ${private} / ${public} are the same"
}

#######################################
# Grows the data disk of the instance from 10 to 20 GB: its volume reports 20Gi. A storage class
# that cannot expand a volume leaves the volume as it is, and the check is not made.
# Globals:
#   NAMESPACE, INSTANCE
# Arguments:
#   The instance's cluster name.
#######################################
check_disk_growth() {
  local cluster="$1" selector class expandable capacity
  selector="cnpg.io/cluster=${cluster},cnpg.io/pvcRole=PG_DATA"
  class="$(kubectl --namespace "${NAMESPACE}" get persistentvolumeclaims --selector "${selector}" --output 'jsonpath={.items[0].spec.storageClassName}')"
  expandable="$(kubectl get storageclass "${class}" --output 'jsonpath={.allowVolumeExpansion}')"
  if [[ "${expandable}" != true ]]; then
    echo "NOT CHECKED: the data disk grows, the storage class ${class} cannot expand a volume"
    return
  fi
  step "gcloud: the data disk is grown from 10 to 20 GB: the volume is 20Gi"
  patch_instance "${INSTANCE}" --storage-size=20
  [[ "$(instance_field "${INSTANCE}" settings.dataDiskSizeGb)" == 20 ]] || fail "the instance does not report a 20 GB disk"
  capacity="$(kubectl --namespace "${NAMESPACE}" get persistentvolumeclaims --selector "${selector}" --output 'jsonpath={.items[*].status.capacity.storage}')"
  [[ "${capacity}" == 20Gi ]] || fail "the volume of ${cluster} is '${capacity}', not 20Gi, after the operation ended"
  echo "disk:    the volume of ${cluster} is ${capacity}"
}

#######################################
# Prints the name of the database cluster of an instance.
# Globals:
#   NAMESPACE
# Arguments:
#   Instance name.
#######################################
backend_of() {
  local backend
  backend="$(kubectl --namespace "${NAMESPACE}" get sqlinstances.cloudk8s.dev "$1" --output 'jsonpath={.spec.backendName}')"
  [[ -n "${backend}" ]] || fail "the instance $1 names no database cluster"
  echo "${backend}"
}

#######################################
# Prints the notes of the table the backup checks write to, in the order of their ids and comma
# separated, as the authorized client outside the cluster reads them at a public address.
# Globals:
#   OUTSIDE_ALLOWED
# Arguments:
#   Public address.
#######################################
backup_notes() {
  psql_outside "${OUTSIDE_ALLOWED}" "$1" --tuples-only --no-align --command "select string_agg(note, ',' order by id) from b"
}

#######################################
# Prints the server CA certificate an instance reports.
# Globals:
#   PROJECT
# Arguments:
#   Instance name.
#######################################
server_ca_of() {
  gcloud sql instances describe "$1" --project="${PROJECT}" --format=json | jq --raw-output '.serverCaCert.cert // empty'
}

#######################################
# Gives the clients outside the cluster the CA certificate an instance reports now.
# Globals:
#   WORK_DIR
# Arguments:
#   Instance name, its public address.
#######################################
refresh_ca_outside() {
  local file="${WORK_DIR}/ca-refreshed-$2.crt"
  server_ca_of "$1" >"${file}"
  [[ -s "${file}" ]] || fail "the instance $1 reports no server CA certificate"
  give_ca_outside "$2" "${file}"
}

#######################################
# Prints the id of the newest on-demand backup run of an instance.
# Globals:
#   PROJECT
# Arguments:
#   Instance name.
#######################################
newest_on_demand_run() {
  gcloud sql backups list --instance="$1" --project="${PROJECT}" --format=json |
    jq --raw-output '[.[] | select(.type == "ON_DEMAND")][0].id // empty'
}

#######################################
# Prints the ids of the backup runs of an instance, one per line.
# Globals:
#   PROJECT
# Arguments:
#   Instance name.
#######################################
backup_run_ids() {
  gcloud sql backups list --instance="$1" --project="${PROJECT}" --format='value(id)'
}

#######################################
# Runs SQL on the primary server of a database cluster, as postgres on the server's own socket:
# the one place a database user has no access to, and where write-ahead log files can be switched.
# Globals:
#   NAMESPACE
# Arguments:
#   Pod name, the statement.
#######################################
primary_sql() {
  kubectl --namespace "${NAMESPACE}" exec "$1" --container postgres -- \
    psql --username postgres --dbname postgres --no-psqlrc --quiet --tuples-only --no-align --command "$2"
}

#######################################
# Ends the segment of write-ahead log the primary of a database cluster is writing, and waits
# until the archive holds it: a recovery to a point in time needs the log past that point, and a
# segment is archived when it is full or when the archive timeout, minutes long, passes.
# Globals:
#   CLUSTER_TIMEOUT
# Arguments:
#   Cluster name.
#######################################
archive_log() {
  local primary segment deadline=$((SECONDS + CLUSTER_TIMEOUT))
  primary="$(cluster_field "$1" .status.currentPrimary)"
  [[ -n "${primary}" ]] || fail "cluster $1 reports no primary"
  segment="$(primary_sql "${primary}" 'select pg_walfile_name(pg_current_wal_insert_lsn())')"
  [[ "${segment}" =~ ^[0-9A-F]{24}$ ]] || fail "the segment of log of ${primary} is '${segment}'"
  primary_sql "${primary}" 'select pg_switch_wal()' >/dev/null
  until [[ "$(primary_sql "${primary}" "select coalesce(last_archived_wal collate \"C\" >= '${segment}', false) from pg_stat_archiver")" == t ]]; do
    ((SECONDS < deadline)) || fail "the log of ${primary} up to ${segment} is not archived within ${CLUSTER_TIMEOUT}s"
    sleep 2
  done
}

#######################################
# Takes an on-demand backup of the instance and checks that its run is listed and described as
# a successful one. Prints the id of the run.
# Globals:
#   PROJECT
# Arguments:
#   Instance name.
#######################################
take_backup() {
  local name="$1" run_id
  run_async gcloud sql backups create --instance="${name}" --project="${PROJECT}" >&2
  run_id="$(newest_on_demand_run "${name}")"
  [[ "${run_id}" =~ ^[0-9]+$ ]] || fail "the on-demand backup run has no numeric id, got: '${run_id}'"
  [[ "$(gcloud sql backups describe "${run_id}" --instance="${name}" --project="${PROJECT}" --format='value(status)')" == SUCCESSFUL ]] ||
    fail "the backup run ${run_id} did not end SUCCESSFUL"
  [[ "$(gcloud sql backups describe "${run_id}" --instance="${name}" --project="${PROJECT}" --format='value(type)')" == ON_DEMAND ]] ||
    fail "the backup run ${run_id} is not an on-demand one"
  grep -qx "${run_id}" <<<"$(backup_run_ids "${name}")" || fail "the backup run ${run_id} is not listed"
  echo "${run_id}"
}

#######################################
# Clones the instance as it was at a moment between the insertion of a row and its deletion, and
# looks for the row in the clone, and not in the source. The clone is deleted afterwards.
# Globals:
#   OUTSIDE_ALLOWED, WORK_DIR, CLONE_INSTANCE, CLONE_NOTES, BACKUP_NOTES
# Arguments:
#   Instance name, its cluster name, its public address.
#######################################
check_point_in_time_clone() {
  local name="$1" cluster="$2" address="$3" moment clone_address
  step "point in time: a row is inserted and deleted, the clone has it"
  psql_outside "${OUTSIDE_ALLOWED}" "${address}" --command "insert into b values (2, 'kept')"
  # The moment sits whole seconds away from both writes: the API takes it to the second.
  sleep 2
  moment="$(date -u +%Y-%m-%dT%H:%M:%SZ)"
  sleep 2
  psql_outside "${OUTSIDE_ALLOWED}" "${address}" --command 'delete from b where id = 2'
  [[ "$(backup_notes "${address}")" == "${BACKUP_NOTES}" ]] || fail "the row was not deleted at ${address}"
  archive_log "${cluster}"

  run_async gcloud sql instances clone "${name}" "${CLONE_INSTANCE}" --project="${PROJECT}" --point-in-time="${moment}"
  wait_runnable "${CLONE_INSTANCE}"
  clone_address="$(gcloud sql instances describe "${CLONE_INSTANCE}" --project="${PROJECT}" --format=json |
    jq --raw-output '[.ipAddresses[]? | select(.type == "PRIMARY") | .ipAddress][0] // empty')"
  [[ -n "${clone_address}" ]] || fail "the clone reports no public address"
  refresh_ca_outside "${CLONE_INSTANCE}" "${clone_address}"
  wait_outside "${clone_address}" "${RECONNECT_TIMEOUT}"
  [[ "$(backup_notes "${clone_address}")" == "${CLONE_NOTES}" ]] ||
    fail "the clone to ${moment} holds '$(backup_notes "${clone_address}")', not '${CLONE_NOTES}'"
  [[ "$(backup_notes "${address}")" == "${BACKUP_NOTES}" ]] || fail "the source holds the row the clone was made with"
  echo "clone:   ${CLONE_INSTANCE} at ${clone_address}, as ${name} was at ${moment}, has the row that ${name} has deleted since"
  check_no_initial_login "$(backend_of "${CLONE_INSTANCE}")"
  gcloud sql instances delete "${CLONE_INSTANCE}" --project="${PROJECT}"
}

#######################################
# Drops the table of the instance and restores the backup run: the table is back, at the same
# addresses, under a server CA certificate that is not the one it had.
# Globals:
#   OUTSIDE_ALLOWED, RECONNECT_TIMEOUT, BACKUP_NOTES
# Arguments:
#   Instance name, its public address, the id of the run.
#######################################
check_restore() {
  local name="$1" address="$2" run_id="$3" addresses ca
  addresses="$(addresses_of "${name}")"
  ca="$(server_ca_of "${name}")"

  step "restore: the table is dropped, the backup run ${run_id} is restored, the table is back"
  psql_outside "${OUTSIDE_ALLOWED}" "${address}" --command 'drop table b'
  run_async gcloud sql instances restore-backup "${name}" --backup-id="${run_id}" --project="${PROJECT}"
  wait_runnable "${name}"
  [[ "$(server_ca_of "${name}")" != "${ca}" ]] || fail "the server CA certificate of ${name} is the one it had before the restore"
  # The clients hold the certificate of the former servers: each one is given the new one.
  refresh_ca_outside "${name}" "${address}"
  wait_outside "${address}" "${RECONNECT_TIMEOUT}"
  [[ "$(backup_notes "${address}")" == "${BACKUP_NOTES}" ]] || fail "the table is not back at ${address} after the restore"
  [[ "$(addresses_of "${name}")" == "${addresses}" ]] || fail "the addresses of ${name} changed across the restore"
  echo "restore: the table is back at ${address}, which is the same address, under a new server CA certificate"
  check_no_initial_login "$(backend_of "${name}")"
}

#######################################
# Backups of an instance that is backed up, with point-in-time recovery: an on-demand backup run,
# a clone to a point in time, a restore, and the deletion of the run.
# Globals:
#   PROJECT, OUTSIDE_ALLOWED, BACKUP_NOTES
# Arguments:
#   Instance name, its public address.
#######################################
check_backups() {
  local name="$1" address="$2" cluster run_id output
  cluster="$(backend_of "${name}")"

  step "backup: a table is written, an on-demand backup run is taken, listed and described"
  psql_outside "${OUTSIDE_ALLOWED}" "${address}" --command 'create table b (id integer primary key, note text)'
  psql_outside "${OUTSIDE_ALLOWED}" "${address}" --command "insert into b values (1, 'before-backup')"
  run_id="$(take_backup "${name}")"
  echo "backup:  run ${run_id} of ${name} is ON_DEMAND and SUCCESSFUL"

  check_point_in_time_clone "${name}" "${cluster}" "${address}"
  check_restore "${name}" "${address}" "${run_id}"

  step "backup: the run is deleted, it is not listed and cannot be restored"
  run_async gcloud sql backups delete "${run_id}" --instance="${name}" --project="${PROJECT}"
  if grep -qx "${run_id}" <<<"$(backup_run_ids "${name}")"; then
    fail "the deleted backup run ${run_id} is still listed"
  fi
  if output="$(gcloud sql instances restore-backup "${name}" --backup-id="${run_id}" --project="${PROJECT}" --async 2>&1)"; then
    fail "the deleted backup run ${run_id} was restored"
  fi
  grep -qi 'not found\|does not exist\|notFound' <<<"${output}" || fail "expected the deleted run to be named as missing, got: ${output}"
  echo "deleted: run ${run_id} is not listed and not restorable"
}

#######################################
# An instance on a network that holds no private services connection is refused, and the
# refusal says what is missing.
# Globals:
#   PROJECT, REGION
#######################################
check_without_connection() {
  local output
  step "gcloud: an instance on a network without a private services connection is refused"
  if output="$(gcloud sql instances create e2e-sql-lonely --project="${PROJECT}" --region="${REGION}" \
    --database-version=POSTGRES_17 --tier=db-f1-micro --network=e2e-net-lonely --no-assign-ip 2>&1)"; then
    fail "an instance was created on a network with no private services connection"
  fi
  grep -q 'needs a private services connection' <<<"${output}" ||
    fail "expected the refusal to say the network needs a private services connection, got: ${output}"
  echo "refused: ${output##*$'\n'}"
  gcloud sql instances delete e2e-sql-lonely --project="${PROJECT}"
}

#######################################
# What the tenant client can do: log in as the user over verified TLS, create a table, and not
# log in as postgres, nor run a program on the server.
# Globals:
#   DATABASE, DB_USER, DB_PASSWORD
# Arguments:
#   The private address of the instance.
#######################################
check_client() {
  local address="$1" output

  step "client: verified TLS, a login as the user, a table"
  psql_as "${address}" "${DB_USER}" "${DB_PASSWORD}" --command 'create table t (id integer primary key, note text)'
  psql_as "${address}" "${DB_USER}" "${DB_PASSWORD}" --command "insert into t values (1, 'hello')"
  [[ "$(psql_as "${address}" "${DB_USER}" "${DB_PASSWORD}" --tuples-only --no-align --command 'select note from t where id = 1')" == hello ]] ||
    fail "the row written by the user was not read back"
  echo "login:   ${DB_USER} created a table and read a row back over TLS verified against the instance CA"
  [[ "$(psql_as "${address}" "${DB_USER}" "${DB_PASSWORD}" --tuples-only --no-align --command 'show ssl')" == on ]] ||
    fail "the connection did not use TLS"

  step "client: what a tenant cannot do"
  if output="$(psql_as "${address}" "${DB_USER}" wrong-passw0rd --command 'select 1' 2>&1)"; then
    fail "a login with a wrong password succeeded"
  fi
  grep -q 'password authentication failed' <<<"${output}" || fail "expected the password to be refused, got: ${output}"
  echo "closed:  a wrong password"
  if output="$(psql_as "${address}" postgres anything --command 'select 1' 2>&1)"; then
    fail "the postgres user logged in"
  fi
  grep -q 'rejects connection' <<<"${output}" || fail "expected pg_hba.conf to reject postgres, got: ${output}"
  echo "closed:  a login as postgres"
  if output="$(psql_as "${address}" "${DB_USER}" "${DB_PASSWORD}" --command "copy t from program 'id'" 2>&1)"; then
    fail "the user ran a program on the server"
  fi
  grep -q 'permission denied' <<<"${output}" || fail "expected COPY FROM PROGRAM to be refused, got: ${output}"
  echo "closed:  COPY FROM PROGRAM"
  if output="$(kubectl --namespace "${NAMESPACE}" exec client-sql -- env "PGPASSWORD=${DB_PASSWORD}" PGCONNECT_TIMEOUT=10 \
    psql "host=${address} port=${SQL_PORT} dbname=${DATABASE} user=${DB_USER} sslmode=disable" --no-psqlrc --quiet --command 'select 1' 2>&1)"; then
    fail "a connection without TLS succeeded"
  fi
  echo "closed:  a connection without TLS"
}

#######################################
# Fails unless psql is refused a statement as a user, with PostgreSQL's reason in the output.
# Globals:
#   SQL_PORT
# Arguments:
#   Private address, user, password, the reason expected in the output, the statement.
#######################################
expect_refused() {
  local address="$1" user="$2" password="$3" reason="$4" statement="$5" output
  if output="$(psql_as "${address}" "${user}" "${password}" --command "${statement}" 2>&1)"; then
    fail "${user} was allowed: ${statement}"
  fi
  grep -q "${reason}" <<<"${output}" || fail "expected '${statement}' to be refused with '${reason}', got: ${output}"
}

#######################################
# What a user created through the API can do: create a database and a role, and read the table
# another user owns; and what it cannot: make a role a superuser or give it the right to run
# programs. Its password is changed, the new one logs in and the old one does not, and once it is
# deleted it cannot log in.
# Globals:
#   PROJECT, INSTANCE, RIGHTS_OWNER, RIGHTS_APP, RIGHTS_PASSWORD, RIGHTS_NEW_PASSWORD
# Arguments:
#   The private address of the instance.
#######################################
check_user_rights() {
  local address="$1" user
  for user in "${RIGHTS_OWNER}" "${RIGHTS_APP}"; do
    gcloud sql users create "${user}" --instance="${INSTANCE}" --project="${PROJECT}" --password="${RIGHTS_PASSWORD}"
  done

  step "users: a user created through the API creates a database and a role, and reads another user's table"
  psql_as "${address}" "${RIGHTS_OWNER}" "${RIGHTS_PASSWORD}" --command 'create table owned (id integer primary key, note text)'
  psql_as "${address}" "${RIGHTS_OWNER}" "${RIGHTS_PASSWORD}" --command "insert into owned values (1, 'owner-row')"
  psql_as "${address}" "${RIGHTS_APP}" "${RIGHTS_PASSWORD}" --command 'create database rights_db'
  psql_as "${address}" "${RIGHTS_APP}" "${RIGHTS_PASSWORD}" --command 'create role rights_made'
  [[ "$(psql_as "${address}" "${RIGHTS_APP}" "${RIGHTS_PASSWORD}" --tuples-only --no-align --command 'select note from owned where id = 1')" == owner-row ]] ||
    fail "${RIGHTS_APP} did not read the table that ${RIGHTS_OWNER} owns"
  echo "allowed: ${RIGHTS_APP} created a database and a role, and read a table of ${RIGHTS_OWNER}"

  step "users: it cannot make a role a superuser nor give it the right to run programs"
  expect_refused "${address}" "${RIGHTS_APP}" "${RIGHTS_PASSWORD}" 'permission denied' 'grant pg_execute_server_program to rights_made'
  expect_refused "${address}" "${RIGHTS_APP}" "${RIGHTS_PASSWORD}" 'permission denied' 'alter role rights_made superuser'
  echo "closed:  GRANT pg_execute_server_program and ALTER ROLE ... SUPERUSER"
  psql_as "${address}" "${RIGHTS_APP}" "${RIGHTS_PASSWORD}" --command 'drop database rights_db'
  psql_as "${address}" "${RIGHTS_APP}" "${RIGHTS_PASSWORD}" --command 'drop role rights_made'
  psql_as "${address}" "${RIGHTS_OWNER}" "${RIGHTS_PASSWORD}" --command 'drop table owned'

  step "users: its password is changed, the new one logs in and the old one does not"
  gcloud sql users set-password "${RIGHTS_APP}" --instance="${INSTANCE}" --project="${PROJECT}" --password="${RIGHTS_NEW_PASSWORD}"
  psql_as "${address}" "${RIGHTS_APP}" "${RIGHTS_NEW_PASSWORD}" --command 'select 1' >/dev/null
  expect_refused "${address}" "${RIGHTS_APP}" "${RIGHTS_PASSWORD}" 'password authentication failed' 'select 1'
  echo "changed: ${RIGHTS_APP} logs in with its new password only"

  step "users: it is deleted and cannot log in"
  gcloud sql users delete "${RIGHTS_APP}" --instance="${INSTANCE}" --project="${PROJECT}"
  expect_refused "${address}" "${RIGHTS_APP}" "${RIGHTS_NEW_PASSWORD}" 'password authentication failed' 'select 1'
  gcloud sql users delete "${RIGHTS_OWNER}" --instance="${INSTANCE}" --project="${PROJECT}"
  echo "deleted: ${RIGHTS_APP} and ${RIGHTS_OWNER} cannot log in"
}

main() {
  if (($# != 2)); then
    err "usage: run.sh <gateway-url> <admin-key-file>"
    exit 2
  fi
  local gateway_url="${1%/}"
  GATEWAY_URL="${gateway_url}"
  readonly GATEWAY_URL
  local admin_key
  admin_key="$(cd "$(dirname "$2")" && pwd)/$(basename "$2")"

  WORK_DIR="$(mktemp -d)"
  readonly WORK_DIR
  trap 'rm -rf "${WORK_DIR}"' EXIT

  # An isolated gcloud configuration: the caller's own accounts and settings are never touched.
  export CLOUDSDK_CONFIG="${WORK_DIR}/gcloud"
  export CLOUDSDK_CORE_DISABLE_PROMPTS=1
  export CLOUDSDK_CORE_DISABLE_USAGE_REPORTING=true
  export CLOUDSDK_COMPONENT_MANAGER_DISABLE_UPDATE_CHECK=true
  export CLOUDSDK_API_ENDPOINT_OVERRIDES_CLOUDRESOURCEMANAGER="${gateway_url}/cloudresourcemanager/"
  export CLOUDSDK_API_ENDPOINT_OVERRIDES_COMPUTE="${gateway_url}/compute/v1/"
  # gcloud appends sql/v1beta4/ to the override of the SQL API, unlike the others, which end the paths.
  export CLOUDSDK_API_ENDPOINT_OVERRIDES_SQL="${gateway_url}/"

  PROJECT="sql-e2e-$(date +%s)"
  NAMESPACE="cloud-${PROJECT}"
  readonly PROJECT NAMESPACE

  step "gcloud: project ${PROJECT}, networks, a range and a private services connection"
  gcloud auth activate-service-account --key-file="${admin_key}" --quiet
  gcloud projects create "${PROJECT}" --no-enable-cloud-apis
  local network
  for network in e2e-net-a e2e-net-b e2e-net-lonely; do
    gcloud compute networks create "${network}" --project="${PROJECT}" --subnet-mode=custom
  done
  gcloud compute networks subnets create e2e-sub-a --project="${PROJECT}" --region="${REGION}" \
    --network=e2e-net-a --range=10.10.0.0/24
  # The same range in another network: networks do not share an address space.
  gcloud compute networks subnets create e2e-sub-x --project="${PROJECT}" --region="${REGION}" \
    --network=e2e-net-b --range=10.10.0.0/24
  gcloud compute networks subnets create e2e-sub-lonely --project="${PROJECT}" --region="${REGION}" \
    --network=e2e-net-lonely --range=10.30.0.0/24
  gcloud compute addresses create "${RANGE}" --project="${PROJECT}" --global --purpose=VPC_PEERING \
    --addresses=10.60.0.0 --prefix-length=16 --network=e2e-net-a
  local network_path
  network_path="projects/$(gcloud projects describe "${PROJECT}" --format='value(projectNumber)')/global/networks/e2e-net-a"
  service_networking POST services/servicenetworking.googleapis.com/connections \
    "$(jq --null-input --compact-output --arg network "${network_path}" --arg range "${RANGE}" \
      '{network: $network, reservedPeeringRanges: [$range]}')"

  check_without_connection

  [[ -n "${OUTSIDE_ALLOWED}" && -n "${OUTSIDE_ALLOWED_ADDRESS}" && -n "${OUTSIDE_DENIED}" ]] ||
    fail "E2E_OUTSIDE_ALLOWED, E2E_OUTSIDE_ALLOWED_ADDRESS and E2E_OUTSIDE_DENIED are required"

  step "gcloud: an instance with a private and a public address, one with a public address only"
  # Asynchronous: gcloud would wait on the operation with no deadline, wait_runnable has one.
  # Only the first client is authorized to reach the public addresses.
  gcloud sql instances create "${INSTANCE}" --project="${PROJECT}" --region="${REGION}" \
    --database-version=POSTGRES_17 --tier=db-f1-micro --network=e2e-net-a --assign-ip \
    --authorized-networks="${OUTSIDE_ALLOWED_ADDRESS}/32" --ssl-mode=ENCRYPTED_ONLY --async
  # The second one is backed up, with point-in-time recovery: the backup checks run on it.
  gcloud sql instances create "${PUBLIC_INSTANCE}" --project="${PROJECT}" --region="${REGION}" \
    --database-version=POSTGRES_17 --tier=db-f1-micro --assign-ip \
    --authorized-networks="${OUTSIDE_ALLOWED_ADDRESS}/32" --ssl-mode=ENCRYPTED_ONLY \
    --backup --backup-start-time=03:00 --retained-backups-count=7 --enable-point-in-time-recovery --async
  wait_runnable "${INSTANCE}"
  wait_runnable "${PUBLIC_INSTANCE}"
  local name
  for name in "${INSTANCE}" "${PUBLIC_INSTANCE}"; do
    gcloud sql databases create "${DATABASE}" --instance="${name}" --project="${PROJECT}"
    gcloud sql users create "${DB_USER}" --instance="${name}" --project="${PROJECT}" --password="${DB_PASSWORD}"
  done
  local description address public_address public_only_address
  description="$(gcloud sql instances describe "${INSTANCE}" --project="${PROJECT}" --format=json)"
  address="$(jq --raw-output '[.ipAddresses[]? | select(.type == "PRIVATE") | .ipAddress][0] // empty' <<<"${description}")"
  public_address="$(jq --raw-output '[.ipAddresses[]? | select(.type == "PRIMARY") | .ipAddress][0] // empty' <<<"${description}")"
  [[ -n "${address}" ]] || fail "the instance reports no private address: ${description}"
  [[ -n "${public_address}" ]] || fail "the instance reports no public address: ${description}"
  jq --raw-output '.serverCaCert.cert // empty' <<<"${description}" >"${WORK_DIR}/ca.crt"
  [[ -s "${WORK_DIR}/ca.crt" ]] || fail "the instance reports no server CA certificate"
  description="$(gcloud sql instances describe "${PUBLIC_INSTANCE}" --project="${PROJECT}" --format=json)"
  public_only_address="$(jq --raw-output '[.ipAddresses[]? | select(.type == "PRIMARY") | .ipAddress][0] // empty' <<<"${description}")"
  [[ -n "${public_only_address}" ]] || fail "the instance with a public address only reports none: ${description}"
  [[ "$(jq --raw-output '[.ipAddresses[]? | select(.type == "PRIVATE")] | length' <<<"${description}")" == 0 ]] ||
    fail "an instance with no private network reports a private address"
  jq --raw-output '.serverCaCert.cert // empty' <<<"${description}" >"${WORK_DIR}/ca-public.crt"
  [[ -s "${WORK_DIR}/ca-public.crt" ]] || fail "the instance with a public address only reports no server CA certificate"
  echo "address: ${INSTANCE} is reached at ${address} and at ${public_address}, ${PUBLIC_INSTANCE} at ${public_only_address}"

  step "kubectl: a client on the subnetwork, a probe on another network"
  sql_client client-sql e2e-net-a e2e-sub-a
  probe client-other e2e-net-b e2e-sub-x "" 10.0.0.0/8
  kubectl --namespace "${NAMESPACE}" wait --for=condition=Ready pod --all --timeout=300s
  kubectl --namespace "${NAMESPACE}" exec -i client-sql -- sh -c 'cat > /tmp/ca.crt' <"${WORK_DIR}/ca.crt"

  check_client "${address}"
  check_user_rights "${address}"
  check_public "${public_address}" "${WORK_DIR}/ca.crt"
  check_private_closed_outside "${address}" "${WORK_DIR}/ca.crt"

  step "public address ${public_only_address}: an instance with no private network"
  give_ca_outside "${public_only_address}" "${WORK_DIR}/ca-public.crt"
  wait_outside "${public_only_address}" 120
  psql_outside "${OUTSIDE_ALLOWED}" "${public_only_address}" --command 'create table t (id integer primary key, note text)'
  psql_outside "${OUTSIDE_ALLOWED}" "${public_only_address}" --command "insert into t values (1, 'hello')"
  [[ "$(psql_outside "${OUTSIDE_ALLOWED}" "${public_only_address}" --tuples-only --no-align --command 'select note from t where id = 1')" == hello ]] ||
    fail "the row written at the public address of ${PUBLIC_INSTANCE} was not read back"
  echo "login:   a table was created and a row read back at ${public_only_address}"
  check_public "${public_only_address}" "${WORK_DIR}/ca-public.crt"

  check_proxy_replacement "${public_address}" "${address}" "${public_only_address}"

  step "isolation: another network with the same subnetwork range reaches nothing"
  expect_closed "a pod of another network does not reach the instance" client-other "${address}:${SQL_PORT}"

  local cluster
  cluster="$(backend_of "${INSTANCE}")"
  check_no_initial_login "${cluster}"
  check_database_flags "${address}"
  check_restart "${address}" "${public_address}"
  check_disk_growth "${cluster}"

  check_backups "${PUBLIC_INSTANCE}" "${public_only_address}"

  # The kind node is small: the instance with a public address only is not needed any more, and
  # its server leaves room for the second server of the regional instance.
  step "gcloud: the instance with a public address only is deleted"
  gcloud sql instances delete "${PUBLIC_INSTANCE}" --project="${PROJECT}"

  check_regional "${cluster}"
  check_failover "${cluster}" "${address}" "${public_address}"
  check_stop_start "${cluster}" "${address}" "${public_address}"

  step "teardown: the instance, then the project and everything made for it"
  kubectl --namespace "${NAMESPACE}" delete pod --all --wait --timeout=120s
  gcloud sql instances delete "${INSTANCE}" --project="${PROJECT}"
  local attempt remaining
  for ((attempt = 0; attempt < 60; attempt++)); do
    remaining="$(kubectl get deployments.apps,clusters.postgresql.cnpg.io,producersubnetworks.cloudk8s.dev,vips.kubeovn.io \
      --all-namespaces --selector "cloudk8s.dev/project-id=${PROJECT}" --output name)"
    [[ -z "${remaining}" ]] && break
    sleep 5
  done
  [[ -z "${remaining}" ]] || fail "deleting the instance left objects behind: ${remaining}"
  echo "removed: the servers, their proxies, their private block and their public addresses"
  gcloud projects delete "${PROJECT}"
  for ((attempt = 0; attempt < 60; attempt++)); do
    remaining="$(kubectl get vpcs.kubeovn.io,subnets.kubeovn.io,security-groups.kubeovn.io,network-attachment-definitions.k8s.cni.cncf.io \
      --all-namespaces --selector "cloudk8s.dev/project-id=${PROJECT}" --output name)"
    if [[ -z "${remaining}" ]] && ! kubectl get namespace "${NAMESPACE}" >/dev/null 2>&1; then
      echo
      echo "sql e2e: PASSED"
      return
    fi
    sleep 5
  done
  fail "deleting the project left objects behind: ${remaining:-namespace ${NAMESPACE}}"
}

# Run only when executed, so that the checks above can be sourced and exercised on their own.
if [[ "${BASH_SOURCE[0]}" == "$0" ]]; then
  main "$@"
fi
