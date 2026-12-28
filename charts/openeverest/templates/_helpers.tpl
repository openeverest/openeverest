{{/*
Expand the name of the chart.
*/}}
{{- define "chart.name" -}}
{{- default .Chart.Name .Values.nameOverride | trunc 63 | trimSuffix "-" }}
{{- end }}


{{/*
Mutual exclusion validation
*/}}
{{- define "everest.validateInputs" -}}
{{- if and .Values.pmm.enabled .Values.pmm3.enabled -}}
{{ fail "Only one of pmm.enabled or pmm3.enabled may be true. They are mutually exclusive." }}
{{- end }}
{{- end }}


{{/*
Whether the target cluster is OpenShift: forced by compatibility.openshift,
otherwise detected from the SecurityContextConstraints API.
*/}}
{{- define "everest.isOpenShift" -}}
{{- if or (dig "compatibility" "openshift" false .Values.AsMap) (.Capabilities.APIVersions.Has "security.openshift.io/v1/SecurityContextConstraints") -}}
true
{{- end -}}
{{- end }}

{{/*
Pod runAsUser for the scratch-based Everest image, which declares no USER.
Omitted on OpenShift: its restricted-v2 SCC assigns a UID from the namespace
range and rejects any other.
*/}}
{{- define "everest.podRunAsUser" -}}
{{- if not (include "everest.isOpenShift" .) }}
runAsUser: 65532
{{- end }}
{{- end }}

{{/*
Allows overriding the install namespace in combined charts.
*/}}
{{- define "everest.namespace" -}}
{{- default .Release.Namespace .Values.namespaceOverride | trunc 63 | trimSuffix "-" }}
{{- end }}

{{/*
Create a default fully qualified app name.
We truncate at 63 chars because some Kubernetes name fields are limited to this (by the DNS naming spec).
If release name contains chart name it will be used as a full name.
*/}}
{{- define "chart.fullname" -}}
{{- if .Values.fullnameOverride }}
{{- .Values.fullnameOverride | trunc 63 | trimSuffix "-" }}
{{- else }}
{{- $name := default .Chart.Name .Values.nameOverride }}
{{- if contains $name .Release.Name }}
{{- .Release.Name | trunc 63 | trimSuffix "-" }}
{{- else }}
{{- printf "%s-%s" .Release.Name $name | trunc 63 | trimSuffix "-" }}
{{- end }}
{{- end }}
{{- end }}

{{/*
Create chart name and version as used by the chart label.
*/}}
{{- define "chart.chart" -}}
{{- printf "%s-%s" .Chart.Name .Chart.Version | replace "+" "_" | trunc 63 | trimSuffix "-" }}
{{- end }}

{{/*
Common labels
*/}}
{{- define "chart.labels" -}}
helm.sh/chart: {{ include "chart.chart" . }}
{{ include "chart.selectorLabels" . }}
{{- if .Chart.AppVersion }}
app.kubernetes.io/version: {{ .Chart.AppVersion | quote }}
{{- end }}
app.kubernetes.io/managed-by: {{ .Release.Service }}
{{- end }}

{{/*
Selector labels
*/}}
{{- define "chart.selectorLabels" -}}
app.kubernetes.io/name: {{ include "chart.name" . }}
app.kubernetes.io/instance: {{ .Release.Name }}
{{- end }}

{{/*
The labels of the server's and the controller's objects, given the
component: server, controller or one of their parts. Their names are
fixed, openeverest-<component>[-<purpose>], whatever the release is called.
openeverest.selectorLabels are the ones the Deployments select their pods
by, which can't change once a Deployment exists.
*/}}
{{- define "openeverest.selectorLabels" -}}
app.kubernetes.io/name: openeverest
app.kubernetes.io/component: {{ . }}
{{- end }}

{{- define "openeverest.labels" -}}
{{ include "openeverest.selectorLabels" . }}
app.kubernetes.io/part-of: openeverest
{{- end }}

{{/*
The names of the CRDs this chart ships in crds/, as a JSON list, read at
render time so that the list cannot drift from them. The CRDs come from
crds/, which Helm installs but never templates. A rule without
resourceNames would cover every CRD in the cluster, so an empty list fails
the render instead.
*/}}
{{- define "openeverest.coreCRDNames" -}}
{{- $names := list }}
{{- range $path, $_ := .Files.Glob "crds/*.yaml" }}
  {{- $name := dig "metadata" "name" "" ($.Files.Get $path | fromYaml) }}
  {{- if not $name }}
    {{- fail (printf "cannot read the CRD name from %s" $path) }}
  {{- end }}
  {{- $names = append $names $name }}
{{- end }}
{{- if not $names }}
  {{- fail "no CRDs found in crds/; run make link-crds" }}
{{- end }}
{{- sortAlpha $names | toJson }}
{{- end }}

{{/*
The in-cluster base URL of the API server, from the values its Service is
rendered with: port 443 when TLS is on, server.service.port otherwise.
openeverest-info publishes it.
*/}}
{{- define "openeverest.serverURL" -}}
{{- $host := printf "%s.%s.svc" .Values.server.service.name (include "everest.namespace" .) }}
{{- if .Values.server.tls.enabled }}
{{- printf "https://%s" $host }}
{{- else }}
{{- printf "http://%s:%v" $host .Values.server.service.port }}
{{- end }}
{{- end }}

{{/*
Create the name of the service account to use
*/}}
{{- define "chart.serviceAccountName" -}}
{{- if .Values.serviceAccount.create }}
{{- default (include "chart.fullname" .) .Values.serviceAccount.name }}
{{- else }}
{{- default "default" .Values.serviceAccount.name }}
{{- end }}
{{- end }}

{{- define "chart.everestAdminAccount" }}
admin:
  passwordHash: {{ randAlphaNum 64 }}
  enabled: true
  capabilities:
    - login
{{- end}}

{{/*
"true" when telemetry is on. telemetry is a map; the boolean it used to be is still accepted.
*/}}
{{- define "everest.telemetryEnabled" -}}
{{- if kindIs "bool" .Values.telemetry -}}
{{- .Values.telemetry -}}
{{- else -}}
{{- dig "enabled" true (.Values.telemetry | default dict) -}}
{{- end -}}
{{- end }}

{{/*
The port of the controller's metrics endpoint, or "" when it is off.
*/}}
{{- define "everest.controllerMetricsPort" -}}
{{- $addr := toString .Values.controller.metricsBindAddress -}}
{{- if and $addr (ne $addr "0") -}}
{{- regexReplaceAll "^.*:" $addr "" -}}
{{- end -}}
{{- end }}

{{- define "everest.tlsCerts" -}}
{{- /* The server Service's default name: until its SANs follow the rendered Service, a renamed Service needs certificates of its own. */}}
{{- $svcName := printf "openeverest-server" }}
{{- $svcNameWithNS := ( printf "%s.%s" $svcName (include "everest.namespace" .) ) }}
{{- $fullName := ( printf "%s.svc" $svcNameWithNS ) }}
{{- $altNames := list $svcName $svcNameWithNS $fullName }}
{{- $ca := genCA $svcName 3650 }}
{{- $cert := genSignedCert $fullName nil $altNames 3650 $ca }}
{{- $tlsCerts := .Values.server.tls.secret.certs }}
tls.key: {{ index $tlsCerts "tls.key" | default $cert.Key | b64enc }}
tls.crt: {{ index $tlsCerts "tls.crt" | default $cert.Cert | b64enc }}
{{- end }}

{{/*
TLS certs for the controller's webhooks
*/}}

{{- define "everestController.tlsCerts" -}}
{{- $currentSecret := lookup "v1" "Secret" (include "everest.namespace" .) "openeverest-controller-webhook-tls" -}}
{{- $tlsCerts := .Values.controller.webhook.certs }}

{{- if (and (get $tlsCerts "tls.key" ) (get $tlsCerts "tls.crt") (get $tlsCerts "ca.crt") )}}
tls.key: {{ index $tlsCerts "tls.key" }}
tls.crt: {{ index $tlsCerts "tls.crt" }}
ca.crt: {{ index $tlsCerts "ca.crt" }}

{{- else if (and .Release.IsUpgrade .Values.controller.webhook.preserveTLSCerts $currentSecret ) }}
tls.key: {{ index $currentSecret.data "tls.key" }}
tls.crt: {{ index $currentSecret.data "tls.crt" }}
ca.crt: {{ index $currentSecret.data "ca.crt" }}

{{- else }}
{{- $svcName := printf "openeverest-controller-webhook" }}
{{- $svcNameWithNS := ( printf "%s.%s" $svcName (include "everest.namespace" .) ) }}
{{- $fullName := ( printf "%s.svc" $svcNameWithNS ) }}
{{- $altNames := list $svcName $svcNameWithNS $fullName }}
{{- $ca := genCA $svcName 3650 }}
{{- $cert := genSignedCert $fullName nil $altNames 3650 $ca }}
tls.key: {{ $cert.Key | b64enc }}
tls.crt: {{ $cert.Cert | b64enc }}
ca.crt: {{ $ca.Cert | b64enc }}
{{- end }}
{{- end }}
