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
{{- dict "regions" .Values.compute.regions "reservedRanges" (.Values.compute.reservedRanges | default list) "networkBackend" (dict "enabled" .Values.networkBackend.enabled "externalSubnet" .Values.networkBackend.externalSubnet) "quotas" .Values.compute.quotas "computeBackend" (dict "enabled" .Values.computeBackend.enabled) "machineTypes" (.Values.compute.machineTypes | default list) "diskTypes" (.Values.compute.diskTypes | default list) "images" (.Values.compute.images | default list) "maxDiskSizeGb" .Values.compute.maxDiskSizeGb "compute" (dict "dnsServers" .Values.compute.dnsServers) | toJson -}}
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
