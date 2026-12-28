{{- define "cloud-in-k8s.labels" -}}
app.kubernetes.io/name: cloud-in-k8s
app.kubernetes.io/instance: {{ .Release.Name }}
app.kubernetes.io/version: {{ .Chart.AppVersion | quote }}
app.kubernetes.io/managed-by: {{ .Release.Service }}
{{- end }}

{{- define "cloud-in-k8s.selector" -}}
app.kubernetes.io/name: cloud-in-k8s
app.kubernetes.io/instance: {{ .Release.Name }}
app.kubernetes.io/component: {{ .component }}
{{- end }}

{{- define "cloud-in-k8s.image" -}}
{{ .Values.image.repository }}:{{ .Values.image.tag | default .Chart.AppVersion }}
{{- end }}

{{- define "cloud-in-k8s.externalURL" -}}
{{- required "gateway.externalURL is required, e.g. https://cloud.example.com" .Values.gateway.externalURL -}}
{{- end }}

{{- define "cloud-in-k8s.host" -}}
{{- (urlParse (include "cloud-in-k8s.externalURL" .)).host -}}
{{- end }}

{{/* Pod-level settings shared by every workload: restricted Pod Security Standard. */}}
{{- define "cloud-in-k8s.podSecurity" -}}
securityContext:
  runAsNonRoot: true
  runAsUser: 65532
  runAsGroup: 65532
  seccompProfile:
    type: RuntimeDefault
{{- with .Values.imagePullSecrets }}
imagePullSecrets:
  {{- toYaml . | nindent 2 }}
{{- end }}
{{- end }}

{{- define "cloud-in-k8s.containerSecurity" -}}
securityContext:
  allowPrivilegeEscalation: false
  readOnlyRootFilesystem: true
  capabilities:
    drop: ["ALL"]
{{- end }}

{{- define "cloud-in-k8s.namespaceEnv" -}}
- name: POD_NAMESPACE
  valueFrom:
    fieldRef:
      fieldPath: metadata.namespace
{{- end }}

{{/*
Bounds of an IPv4 range as "<first address> <last address>", both as integers. Fails, naming
what the range is for, unless it is an IPv4 CIDR block written at its network address.
*/}}
{{- define "cloud-in-k8s.rangeBounds" -}}
{{- $cidr := .cidr | toString -}}
{{- if not (regexMatch "^([0-9]{1,3}\\.){3}[0-9]{1,3}/[0-9]{1,2}$" $cidr) -}}
{{- fail (printf "%s: %q is not an IPv4 range such as 10.128.0.0/20" .what $cidr) -}}
{{- end -}}
{{- $parts := splitList "/" $cidr -}}
{{- $bits := index $parts 1 | atoi -}}
{{- $address := 0 -}}
{{- range $octet := splitList "." (index $parts 0) -}}
{{- if gt (atoi $octet) 255 -}}
{{- fail (printf "%s: %q is not an IPv4 range such as 10.128.0.0/20" $.what $cidr) -}}
{{- end -}}
{{- $address = add (mul $address 256) (atoi $octet) -}}
{{- end -}}
{{- if gt $bits 32 -}}
{{- fail (printf "%s: %q is not an IPv4 range such as 10.128.0.0/20" .what $cidr) -}}
{{- end -}}
{{- $size := 1 -}}
{{- range until (int (sub 32 $bits)) -}}
{{- $size = mul $size 2 -}}
{{- end -}}
{{- if ne (mod $address $size) 0 -}}
{{- fail (printf "%s: %q has host bits set; write the range at its network address" .what $cidr) -}}
{{- end -}}
{{- printf "%d %d" $address (sub (add $address $size) 1) -}}
{{- end }}

{{/*
Fails, naming the issuer and where it is set, unless an issuer is an https URL with a host and
without credentials, query or fragment. Takes the issuer and what sets it.
*/}}
{{- define "cloud-in-k8s.checkIssuer" -}}
{{- $issuer := .issuer | default "" | toString -}}
{{- if not (regexMatch "^https://[^/?#@]+(/[^?#]*)?$" $issuer) -}}
{{- fail (printf "%s: issuer %q must be an https URL, without credentials, query or fragment" .what $issuer) -}}
{{- end -}}
{{- end }}

{{/*
The workforce pool a federated administrator names. Fails unless the member follows the member
grammar of the API: principal://…/workforcePools/<pool>/subject/<subject>, or
principalSet://…/workforcePools/<pool>/ followed by group/<group>, attribute.<name>/<value> or
*, where the pool id follows the pool id rules, the subject holds 1 to 127 bytes and a group or
an attribute value 1 to 2048 bytes, none of them with a control character. Takes the member.
*/}}
{{- define "cloud-in-k8s.memberPool" -}}
{{- $member := . -}}
{{- $poolsPath := "iam.googleapis.com/locations/global/workforcePools/" -}}
{{- $subjectPrefix := printf "principal://%s" $poolsPath -}}
{{- $setPrefix := printf "principalSet://%s" $poolsPath -}}
{{- $isSubject := hasPrefix $subjectPrefix $member -}}
{{- $rest := "" -}}
{{- if $isSubject -}}
{{- $rest = trimPrefix $subjectPrefix $member -}}
{{- else if hasPrefix $setPrefix $member -}}
{{- $rest = trimPrefix $setPrefix $member -}}
{{- end -}}
{{- $poolID := regexFind "^[^/]*" $rest -}}
{{- $valid := and (hasPrefix (printf "%s/" $poolID) $rest) (regexMatch "^[a-z][a-z0-9-]{4,61}[a-z0-9]$" $poolID) (not (hasPrefix "gcp-" $poolID)) -}}
{{- $selector := trimPrefix (printf "%s/" $poolID) $rest -}}
{{- $value := "" -}}
{{- $maxBytes := 2048 -}}
{{- if $isSubject -}}
{{- $valid = and $valid (hasPrefix "subject/" $selector) -}}
{{- $value = trimPrefix "subject/" $selector -}}
{{- $maxBytes = 127 -}}
{{- else if eq $selector "*" -}}
{{- $value = $selector -}}
{{- else if hasPrefix "group/" $selector -}}
{{- $value = trimPrefix "group/" $selector -}}
{{- else if regexMatch "^attribute\\.[a-z0-9_]{1,50}/" $selector -}}
{{- $value = regexReplaceAll "^attribute\\.[a-z0-9_]{1,50}/" $selector "" -}}
{{- else -}}
{{- $valid = false -}}
{{- end -}}
{{- if not (and $valid $value (le (len $value) $maxBytes) (regexMatch "^[^\\p{Cc}]+$" $value)) -}}
{{- fail (printf "federation.administrators: %q is not a principal:// or principalSet:// workforce member (subject of 1 to 127 bytes, group, attribute or whole pool, of a valid pool id, without control characters)" $member) -}}
{{- end -}}
{{- $poolID -}}
{{- end }}

{{/*
The organization and federation settings of the configuration file, as JSON: the organization
id and display name, the allowed issuers, the declared workforce pools with their providers and the federated
administrators. Every refusal names the pool, the provider and the field, or the member.
*/}}
{{- define "cloud-in-k8s.federation" -}}
{{- /* A release installed before federation, upgraded with --reuse-values, has neither value. */ -}}
{{- $organization := (.Values.organization | default dict).id | default "0" | toString -}}
{{- if not (regexMatch "^[0-9]{1,19}$" $organization) -}}
{{- fail (printf "organization.id %q must be 1 to 19 digits" $organization) -}}
{{- end -}}
{{- $federation := .Values.federation | default dict -}}
{{- range $issuer := $federation.allowedIssuers -}}
{{- include "cloud-in-k8s.checkIssuer" (dict "issuer" $issuer "what" "federation.allowedIssuers") -}}
{{- end -}}
{{- if and (or $federation.workforcePools $federation.administrators) (not .Values.bootstrap.enabled) -}}
{{- fail "federation.workforcePools and federation.administrators are kept by the bootstrap: they need bootstrap.enabled" -}}
{{- end -}}
{{- $pools := dict -}}
{{- $declared := list -}}
{{- range $pool := $federation.workforcePools -}}
{{- $poolID := $pool.id | default "" | toString -}}
{{- $what := printf "federation.workforcePools: pool %q" $poolID -}}
{{- if or (not (regexMatch "^[a-z][a-z0-9-]{4,61}[a-z0-9]$" $poolID)) (hasPrefix "gcp-" $poolID) -}}
{{- fail (printf "%s: id must be 6 to 63 lowercase letters, digits or hyphens, start with a letter, not end with a hyphen and not start with gcp-" $what) -}}
{{- end -}}
{{- if hasKey $pools $poolID -}}
{{- fail (printf "%s is listed twice" $what) -}}
{{- end -}}
{{- $_ := set $pools $poolID true -}}
{{- $session := $pool.sessionDuration | default "3600s" | toString -}}
{{- if not (regexMatch "^[0-9]+s$" $session) -}}
{{- fail (printf "%s: sessionDuration %q must be a number of seconds such as 3600s" $what $session) -}}
{{- end -}}
{{- $seconds := trimSuffix "s" $session | atoi -}}
{{- if or (lt $seconds 900) (gt $seconds 43200) -}}
{{- fail (printf "%s: sessionDuration %s must be between 900s and 43200s" $what $session) -}}
{{- end -}}
{{- $providers := dict -}}
{{- $declaredProviders := list -}}
{{- range $provider := $pool.providers -}}
{{- $providerID := $provider.id | default "" | toString -}}
{{- $where := printf "%s: provider %q" $what $providerID -}}
{{- if or (not (regexMatch "^[a-z0-9][a-z0-9-]{2,30}[a-z0-9]$" $providerID)) (hasPrefix "gcp-" $providerID) -}}
{{- fail (printf "%s: id must be 4 to 32 lowercase letters, digits or hyphens, start and end with a letter or a digit and not start with gcp-" $where) -}}
{{- end -}}
{{- if hasKey $providers $providerID -}}
{{- fail (printf "%s is listed twice" $where) -}}
{{- end -}}
{{- $_ := set $providers $providerID true -}}
{{- if not $provider.issuerUri -}}
{{- fail (printf "%s: issuerUri is required" $where) -}}
{{- end -}}
{{- include "cloud-in-k8s.checkIssuer" (dict "issuer" $provider.issuerUri "what" (printf "%s: issuerUri" $where)) -}}
{{- if not $provider.clientId -}}
{{- fail (printf "%s: clientId is required" $where) -}}
{{- end -}}
{{- $mapping := $provider.attributeMapping | default dict -}}
{{- if not (hasKey $mapping "google.subject") -}}
{{- fail (printf "%s: attributeMapping must map google.subject" $where) -}}
{{- end -}}
{{- range $key, $value := $mapping -}}
{{- if not (regexMatch "^(google\\.subject|google\\.groups|google\\.display_name|attribute\\.[a-z0-9_]{1,50})$" $key) -}}
{{- fail (printf "%s: attributeMapping key %q is not supported: use google.subject, google.groups, google.display_name or attribute.<name>" $where $key) -}}
{{- end -}}
{{- if not (regexMatch "^assertion\\.[A-Za-z_][A-Za-z0-9_]{0,127}$" (toString $value)) -}}
{{- fail (printf "%s: attributeMapping %q = %q: only assertion.<claim>, naming one top-level claim, is supported" $where $key (toString $value)) -}}
{{- end -}}
{{- end -}}
{{- $declaredProviders = append $declaredProviders (dict "id" $providerID "issuerUri" $provider.issuerUri "clientId" (toString $provider.clientId) "attributeMapping" $mapping "jwksJson" ($provider.jwksJson | default "") "disabled" ($provider.disabled | default false)) -}}
{{- end -}}
{{- $declared = append $declared (dict "id" $poolID "displayName" ($pool.displayName | default "") "description" ($pool.description | default "") "sessionDuration" $session "disabled" ($pool.disabled | default false) "providers" $declaredProviders) -}}
{{- end -}}
{{- range $member := $federation.administrators -}}
{{- $poolID := include "cloud-in-k8s.memberPool" (toString $member) -}}
{{- if not (hasKey $pools $poolID) -}}
{{- fail (printf "federation.administrators: %q names workforce pool %q, which federation.workforcePools does not declare" (toString $member) $poolID) -}}
{{- end -}}
{{- end -}}
{{- dict "organization" (dict "id" $organization "displayName" ((.Values.organization | default dict).displayName | default "" | toString)) "federation" (dict "allowedIssuers" ($federation.allowedIssuers | default list) "workforcePools" $declared "administrators" ($federation.administrators | default list)) | toJson -}}
{{- end }}

{{/*
The installation's configuration file, as JSON. It is validated here so that a mistake stops
the install instead of crash-looping the workloads; the binary applies the same rules.
*/}}
{{- define "cloud-in-k8s.config" -}}
{{- if not .Values.compute.regions -}}
{{- fail "compute.regions must name at least one region" -}}
{{- end -}}
{{- if and .Values.networkBackend.enabled (not .Values.compute.reservedRanges) -}}
{{- fail "compute.reservedRanges must name the ranges of the cluster (pods, services, nodes, external network) when networkBackend.enabled is true" -}}
{{- end -}}
{{- $endpoints := .Values.networkBackend.peeringEndpointRange | default "" | toString -}}
{{- $endpointBounds := splitList " " (include "cloud-in-k8s.rangeBounds" (dict "cidr" $endpoints "what" "networkBackend.peeringEndpointRange")) -}}
{{- if or (lt (index $endpointBounds 0 | atoi) 2851995648) (gt (index $endpointBounds 1 | atoi) 2852061183) (gt (index (splitList "/" $endpoints) 1 | atoi) 24) -}}
{{- fail (printf "networkBackend.peeringEndpointRange %s must be a block of 169.254.0.0/16, /24 or larger" $endpoints) -}}
{{- end -}}
{{- range $kind, $quota := .Values.compute.quotas -}}
{{- if lt (int $quota) 1 -}}
{{- fail (printf "compute.quotas.%s must be at least 1" $kind) -}}
{{- end -}}
{{- end -}}
{{- $reserved := list -}}
{{- range $cidr := .Values.compute.reservedRanges -}}
{{- $bounds := include "cloud-in-k8s.rangeBounds" (dict "cidr" $cidr "what" "compute.reservedRanges") -}}
{{- $reserved = append $reserved (dict "cidr" $cidr "bounds" $bounds) -}}
{{- end -}}
{{- $regions := dict -}}
{{- $zones := dict -}}
{{- $autoRanges := list -}}
{{- range $region := .Values.compute.regions -}}
{{- $what := printf "compute.regions: region %q" $region.name -}}
{{- if hasKey $regions $region.name -}}
{{- fail (printf "%s is listed twice" $what) -}}
{{- end -}}
{{- $_ := set $regions $region.name true -}}
{{- if not $region.zones -}}
{{- fail (printf "%s has no zone" $what) -}}
{{- end -}}
{{- range $zone := $region.zones -}}
{{- if hasKey $zones $zone -}}
{{- fail (printf "compute.regions: zone %q is listed twice" $zone) -}}
{{- end -}}
{{- if not (hasPrefix (printf "%s-" $region.name) $zone) -}}
{{- fail (printf "%s: zone %q must be named %s-<suffix>" $what $zone $region.name) -}}
{{- end -}}
{{- $_ := set $zones $zone true -}}
{{- end -}}
{{- $bounds := include "cloud-in-k8s.rangeBounds" (dict "cidr" $region.autoSubnetCidr "what" (printf "%s: autoSubnetCidr" $what)) -}}
{{- $bits := index (splitList "/" $region.autoSubnetCidr) 1 | atoi -}}
{{- if or (lt $bits 8) (gt $bits 29) -}}
{{- fail (printf "%s: autoSubnetCidr %s must be between /8 and /29" $what $region.autoSubnetCidr) -}}
{{- end -}}
{{- range $other := concat $autoRanges $reserved -}}
{{- $mine := splitList " " $bounds -}}
{{- $theirs := splitList " " $other.bounds -}}
{{- if and (le (index $mine 0 | atoi) (index $theirs 1 | atoi)) (le (index $theirs 0 | atoi) (index $mine 1 | atoi)) -}}
{{- fail (printf "%s: autoSubnetCidr %s overlaps %s, which is reserved or the auto mode range of another region" $what $region.autoSubnetCidr $other.cidr) -}}
{{- end -}}
{{- end -}}
{{- $autoRanges = append $autoRanges (dict "cidr" $region.autoSubnetCidr "bounds" $bounds) -}}
{{- end -}}
{{- if not .Values.compute.dnsServers -}}
{{- fail "compute.dnsServers must name at least one DNS server" -}}
{{- end -}}
{{- range $server := .Values.compute.dnsServers -}}
{{- if not (regexMatch "^((25[0-5]|2[0-4][0-9]|1[0-9][0-9]|[1-9]?[0-9])\\.){3}(25[0-5]|2[0-4][0-9]|1[0-9][0-9]|[1-9]?[0-9])$" (toString $server)) -}}
{{- fail (printf "compute.dnsServers: %q is not an IPv4 address" (toString $server)) -}}
{{- end -}}
{{- end -}}
{{- if lt (int .Values.compute.maxDiskSizeGb) 1 -}}
{{- fail "compute.maxDiskSizeGb must be at least 1" -}}
{{- end -}}
{{- if and .Values.computeBackend.enabled (not .Values.compute.diskTypes) -}}
{{- fail "compute.diskTypes must map at least one disk type to a StorageClass when computeBackend.enabled is true" -}}
{{- end -}}
{{- if and .Values.computeBackend.enabled (not .Values.compute.machineTypes) -}}
{{- fail "compute.machineTypes must name at least one machine type when computeBackend.enabled is true" -}}
{{- end -}}
{{- $machineTypes := dict -}}
{{- range $machineType := .Values.compute.machineTypes -}}
{{- if hasKey $machineTypes $machineType.name -}}
{{- fail (printf "compute.machineTypes: machine type %q is listed twice" $machineType.name) -}}
{{- end -}}
{{- $_ := set $machineTypes $machineType.name true -}}
{{- end -}}
{{- $diskTypes := dict -}}
{{- range $diskType := .Values.compute.diskTypes -}}
{{- if hasKey $diskTypes $diskType.name -}}
{{- fail (printf "compute.diskTypes: disk type %q is listed twice" $diskType.name) -}}
{{- end -}}
{{- if not (hasKey $diskType "storageClass") -}}
{{- fail (printf "compute.diskTypes: disk type %q names no storageClass; write an empty one for the cluster's default" $diskType.name) -}}
{{- end -}}
{{- $_ := set $diskTypes $diskType.name true -}}
{{- end -}}
{{- $images := dict -}}
{{- range $image := .Values.compute.images -}}
{{- $what := printf "compute.images: image %q of %q" $image.name $image.project -}}
{{- $key := printf "%s/%s" $image.project $image.name -}}
{{- if hasKey $images $key -}}
{{- fail (printf "%s is listed twice" $what) -}}
{{- end -}}
{{- $_ := set $images $key true -}}
{{- if not (regexMatch "^(sha256:[0-9a-f]{64}|sha512:[0-9a-f]{128})$" ($image.checksum | default "")) -}}
{{- fail (printf "%s needs a checksum written sha256:<hex> or sha512:<hex>" $what) -}}
{{- end -}}
{{- if not (hasPrefix "https://" ($image.url | default "")) -}}
{{- fail (printf "%s: the url must start with https://" $what) -}}
{{- end -}}
{{- end -}}
{{- $store := .Values.sql.backupStore | default dict -}}
{{- if .Values.sqlBackend.enabled -}}
{{- $versions := dict -}}
{{- range $version := .Values.sql.versions -}}
{{- $name := $version.name | default "" | toString -}}
{{- if hasKey $versions $name -}}
{{- fail (printf "sql.versions: version %q is listed twice" $name) -}}
{{- end -}}
{{- $_ := set $versions $name true -}}
{{- if and (regexMatch "^POSTGRES_[0-9]+$" $name) (lt (int (trimPrefix "POSTGRES_" $name)) 16) -}}
{{- fail (printf "sql.versions: %q is older than POSTGRES_16, the oldest version the platform supports" $name) -}}
{{- end -}}
{{- if not (regexMatch "^[^\\s@]+@sha256:[0-9a-f]{64}$" ($version.image | default "" | toString)) -}}
{{- fail (printf "sql.versions: the image of %q must be pinned by digest, written <repository>:<tag>@sha256:<hex>" $name) -}}
{{- end -}}
{{- end -}}
{{- $tiers := dict -}}
{{- range $tier := .Values.sql.tiers -}}
{{- $name := $tier.name | default "" | toString -}}
{{- if hasKey $tiers $name -}}
{{- fail (printf "sql.tiers: tier %q is listed twice" $name) -}}
{{- end -}}
{{- $_ := set $tiers $name true -}}
{{- end -}}
{{- $flags := dict -}}
{{- range $flag := .Values.sql.flags -}}
{{- $name := $flag.name | default "" | toString -}}
{{- if hasKey $flags $name -}}
{{- fail (printf "sql.flags: flag %q is listed twice" $name) -}}
{{- end -}}
{{- $_ := set $flags $name true -}}
{{- end -}}
{{- if or $store.endpoint $store.bucket $store.region $store.credentialsSecret -}}
{{- if not $store.bucket -}}
{{- fail "sql.backupStore: the bucket is missing; set it, or leave the whole store empty to run without backups" -}}
{{- end -}}
{{- if not $store.credentialsSecret -}}
{{- fail "sql.backupStore: credentialsSecret is missing; name the Secret that holds the keys ACCESS_KEY_ID and ACCESS_SECRET_KEY" -}}
{{- end -}}
{{- end -}}
{{- range $cidr := $store.egressCIDRs -}}
{{- if not (regexMatch "^[0-9a-fA-F:.]+/[0-9]{1,3}$" ($cidr | toString)) -}}
{{- fail (printf "sql.backupStore.egressCIDRs: %q is not a CIDR range" $cidr) -}}
{{- end -}}
{{- end -}}
{{- $cnpgNamespace := .Values.sql.cnpgNamespace | default "" | toString -}}
{{- if not (regexMatch "^[a-z0-9]([-a-z0-9]{0,61}[a-z0-9])?$" $cnpgNamespace) -}}
{{- fail (printf "sql.cnpgNamespace %q is not a namespace name" $cnpgNamespace) -}}
{{- end -}}
{{- end -}}
{{- $federation := include "cloud-in-k8s.federation" . | fromJson -}}
{{- dict "organization" $federation.organization "federation" $federation.federation "regions" .Values.compute.regions "reservedRanges" (.Values.compute.reservedRanges | default list) "networkBackend" (dict "enabled" .Values.networkBackend.enabled "externalSubnet" .Values.networkBackend.externalSubnet "peeringEndpointRange" $endpoints) "quotas" .Values.compute.quotas "computeBackend" (dict "enabled" .Values.computeBackend.enabled) "machineTypes" (.Values.compute.machineTypes | default list) "diskTypes" (.Values.compute.diskTypes | default list) "images" (.Values.compute.images | default list) "maxDiskSizeGb" .Values.compute.maxDiskSizeGb "compute" (dict "dnsServers" .Values.compute.dnsServers) "sqlBackend" (dict "enabled" .Values.sqlBackend.enabled) "sql" (dict "instanceQuota" .Values.sql.instanceQuota "storageClass" (.Values.sql.storageClass | default "") "cnpgNamespace" (.Values.sql.cnpgNamespace | default "cnpg-system") "backupStore" (dict "endpoint" ($store.endpoint | default "") "bucket" ($store.bucket | default "") "region" ($store.region | default "") "credentialsSecret" ($store.credentialsSecret | default "") "egressCIDRs" ($store.egressCIDRs | default list)) "versions" .Values.sql.versions "tiers" .Values.sql.tiers "flags" .Values.sql.flags) | toJson -}}
{{- end }}

{{/* Mount of the configuration file, shared by the workloads that read it. */}}
{{- define "cloud-in-k8s.configVolumeMount" -}}
- name: config
  mountPath: /etc/cloud-in-k8s
  readOnly: true
{{- end }}

{{- define "cloud-in-k8s.configVolume" -}}
- name: config
  configMap:
    name: {{ .Release.Name }}-config
{{- end }}
