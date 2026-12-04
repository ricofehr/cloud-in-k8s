# firewall-rules Specification

## Purpose
Firewall rules decide which connections the workloads of a VPC network accept and open, by
direction, priority, protocol, port, address range and network tag.

## Requirements

### Requirement: Firewall rule lifecycle
The Compute API SHALL let callers insert, get, list, patch, update and delete firewall rules of a
project, each belonging to one network. Every mutation SHALL return a global operation that is
done once the rule is in force. Creating, changing or deleting a rule SHALL also require
`compute.networks.updatePolicy`.

#### Scenario: Create a rule
- **WHEN** a permitted caller inserts a rule allowing `tcp:22` from `10.10.0.0/24` in network
  `net-a`
- **THEN** an operation is returned and, once done, getting the rule shows those values

#### Scenario: Patch keeps unspecified fields
- **WHEN** a caller patches only the `sourceRanges` of a rule
- **THEN** the other fields of the rule are unchanged

#### Scenario: Rule without a network
- **WHEN** a caller inserts a rule that names no network
- **THEN** the API answers HTTP 404, since the project has no `default` network

### Requirement: Firewall rule defaults
A rule inserted without them SHALL get priority 1000, direction `INGRESS` and, with neither
source ranges nor source tags on ingress or without destination ranges on egress, the range
`0.0.0.0/0`.

#### Scenario: Minimal rule
- **WHEN** a caller inserts a rule holding only a name, a network and `allowed` `tcp:80`
- **THEN** the rule reports priority 1000, direction `INGRESS` and source range `0.0.0.0/0`

### Requirement: Firewall rule validation
A rule SHALL hold either `allowed` or `denied` entries and not both, a priority from 0 to 65535,
valid IPv4 ranges, ports written as a number or a `low-high` range and only on `tcp` and `udp`,
and tags that are valid resource names. Source fields SHALL be refused on egress rules and
destination ranges on ingress rules.

#### Scenario: Allowed and denied together
- **WHEN** a caller inserts a rule with both `allowed` and `denied`
- **THEN** the API answers HTTP 400

#### Scenario: Ports on a protocol without ports
- **WHEN** a caller inserts a rule with `icmp` and a port
- **THEN** the API answers HTTP 400

### Requirement: Implied rules
A network SHALL refuse every incoming connection and allow every outgoing connection unless a
firewall rule decides otherwise.

#### Scenario: Network without rules
- **WHEN** two workloads share a subnetwork of a network that has no firewall rule
- **THEN** a connection from one to the other does not succeed

#### Scenario: Egress allowed by default
- **WHEN** an ingress rule allows `tcp:80` to workload B and no egress rule exists
- **THEN** workload A of the same network connects to B on port 80

### Requirement: Rule evaluation
For a given connection the applicable rule with the lowest priority number SHALL decide, a deny
rule winning over an allow rule of the same priority, and replies to an allowed connection SHALL
pass without a rule of their own. A disabled rule SHALL have no effect.

#### Scenario: Deny overrides a broader allow
- **WHEN** a rule of priority 1000 allows `tcp:80` from `0.0.0.0/0` and a rule of priority 900
  denies `tcp:80` from the range of workload A
- **THEN** workload A cannot connect to port 80 while a workload outside that range can

#### Scenario: Disabled rule
- **WHEN** the deny rule is patched to `disabled` true
- **THEN** workload A connects to port 80

#### Scenario: Deleted rule
- **WHEN** the only rule allowing a connection is deleted and its operation is done
- **THEN** new connections of that kind do not succeed

### Requirement: Targets and sources by tag
A rule with `targetTags` SHALL apply only to workloads carrying one of those tags, a rule without
them to every workload of the network. A rule with `sourceTags` SHALL match connections coming
from workloads of the same network carrying one of those tags.

#### Scenario: Target tag
- **WHEN** a rule allows `tcp:80` with target tag `web`
- **THEN** a workload tagged `web` accepts connections on port 80 and an untagged workload of the
  same network does not

#### Scenario: Source tag
- **WHEN** a rule allows `tcp:5432` to target tag `db` from source tag `web`
- **THEN** a workload tagged `web` connects to a `db` workload on port 5432 and an untagged
  workload does not

### Requirement: Limits of firewall rules
The Compute API SHALL refuse, naming the limit, a rule the platform cannot enforce: a protocol
other than `tcp`, `udp`, `icmp` or `all`; IPv6 ranges; source or target service accounts; a
priority that would give one network more than 99 distinct priority values; logging enabled.

#### Scenario: Unsupported protocol
- **WHEN** a caller inserts a rule allowing `sctp`
- **THEN** the API answers HTTP 501 with status `UNIMPLEMENTED` and names the protocol

#### Scenario: Too many distinct priorities
- **WHEN** a network already holds rules with 99 distinct priorities and a caller inserts a rule
  with a hundredth
- **THEN** the API answers HTTP 400 and names the limit

### Requirement: Size limits of firewall rules
The Compute API SHALL refuse, before storing anything and naming the limit, a rule larger than
the platform bounds: 32 protocol entries, 32 ports per entry, 256 source or destination ranges,
30 source tags, 70 target tags, or 512 combinations of port range and source or destination. It
SHALL likewise refuse a rule that would give its network more than 64 distinct tags, or more
than 2000 backend rules applying to the same workloads.

#### Scenario: Too many source ranges
- **WHEN** a caller inserts a rule with 257 source ranges
- **THEN** the API answers HTTP 400, names the limit, and stores nothing

#### Scenario: A rule that would expand too far
- **WHEN** a caller inserts a rule whose port ranges multiplied by its sources exceed 512
- **THEN** the API answers HTTP 400 and names the limit

#### Scenario: Rules written past the limits at the same moment
- **WHEN** two calls made at once together exceed a limit of their network that each respects
- **THEN** the later rule's operation completes with an error, the earlier rules stay in force,
  and nothing past the limit reaches the backend
