{{- define "gcp-in-k8s.labels" -}}
app.kubernetes.io/name: gcp-in-k8s
app.kubernetes.io/instance: {{ .Release.Name }}
app.kubernetes.io/version: {{ .Chart.AppVersion | quote }}
app.kubernetes.io/managed-by: {{ .Release.Service }}
{{- end }}

{{- define "gcp-in-k8s.selector" -}}
app.kubernetes.io/name: gcp-in-k8s
app.kubernetes.io/instance: {{ .Release.Name }}
app.kubernetes.io/component: {{ .component }}
{{- end }}

{{- define "gcp-in-k8s.image" -}}
{{ .Values.image.repository }}:{{ .Values.image.tag | default .Chart.AppVersion }}
{{- end }}

{{- define "gcp-in-k8s.externalURL" -}}
{{- required "gateway.externalURL is required, e.g. https://cloud.example.com" .Values.gateway.externalURL -}}
{{- end }}

{{- define "gcp-in-k8s.host" -}}
{{- (urlParse (include "gcp-in-k8s.externalURL" .)).host -}}
{{- end }}

{{/* Pod-level settings shared by every workload: restricted Pod Security Standard. */}}
{{- define "gcp-in-k8s.podSecurity" -}}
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

{{- define "gcp-in-k8s.containerSecurity" -}}
securityContext:
  allowPrivilegeEscalation: false
  readOnlyRootFilesystem: true
  capabilities:
    drop: ["ALL"]
{{- end }}

{{- define "gcp-in-k8s.namespaceEnv" -}}
- name: POD_NAMESPACE
  valueFrom:
    fieldRef:
      fieldPath: metadata.namespace
{{- end }}
