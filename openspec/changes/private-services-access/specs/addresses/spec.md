## MODIFIED Requirements

### Requirement: Unsupported address features are refused
The Compute API SHALL answer `UNIMPLEMENTED`, naming the feature, to a regional address of type
`INTERNAL`, one that states its IP, a `purpose`, a subnetwork or network, IPv6, and to a global
address other than an `INTERNAL` one with `purpose` `VPC_PEERING`, which private services access
serves; it SHALL store and return `networkTier` without acting on it.

#### Scenario: Internal address
- **WHEN** a caller inserts a regional address with `addressType` `INTERNAL`
- **THEN** the API answers HTTP 501 and creates nothing

#### Scenario: Address stating its IP
- **WHEN** a caller inserts a regional address whose `address` field holds an IP
- **THEN** the API answers HTTP 501 naming the promotion of an address, and creates nothing

#### Scenario: Global address
- **WHEN** a caller inserts a global address of type `EXTERNAL`
- **THEN** the API answers HTTP 501 and creates nothing

#### Scenario: Global address for Private Service Connect
- **WHEN** a caller inserts a global address with `purpose` `PRIVATE_SERVICE_CONNECT`
- **THEN** the API answers HTTP 501 naming Private Service Connect, and creates nothing
