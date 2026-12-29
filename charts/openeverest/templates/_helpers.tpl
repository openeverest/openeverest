{{/*
Expand the name of the chart.
*/}}
{{- define "chart.name" -}}
{{- default .Chart.Name .Values.nameOverride | trunc 63 | trimSuffix "-" }}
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
Create the name of the service account to use
*/}}
{{- define "chart.serviceAccountName" -}}
{{- if .Values.serviceAccount.create }}
{{- default (include "chart.fullname" .) .Values.serviceAccount.name }}
{{- else }}
{{- default "default" .Values.serviceAccount.name }}
{{- end }}
{{- end }}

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
The port of the server's Service: server.service.port, or 8080, 443 with TLS.
*/}}
{{- define "everest.serverServicePort" -}}
{{- .Values.server.service.port | default (ternary 443 8080 .Values.server.tls.enabled) -}}
{{- end }}

{{/*
The annotations of an object the chart renders only while values set it, such
as openeverest-rbac: the release keeps it when the values stop setting it, and
so does Argo CD, which ignores helm.sh/resource-policy. Deleted, the server
and the controller would put a default in its place, which for
openeverest-rbac turns RBAC off.
*/}}
{{- define "everest.valuesManagedAnnotations" -}}
helm.sh/resource-policy: keep
argocd.argoproj.io/sync-options: Prune=false
{{- end }}

{{/*
TLS certs for the controller's webhooks
*/}}

{{- define "everestController.tlsCerts" -}}
{{- $currentSecret := lookup "v1" "Secret" .Release.Namespace "openeverest-controller-webhook-tls" -}}
{{- $tlsCerts := .Values.controller.webhook.certs }}

{{- if (and (get $tlsCerts "tls.key" ) (get $tlsCerts "tls.crt") (get $tlsCerts "ca.crt") )}}
tls.key: {{ index $tlsCerts "tls.key" | b64enc }}
tls.crt: {{ index $tlsCerts "tls.crt" | b64enc }}
ca.crt: {{ index $tlsCerts "ca.crt" | b64enc }}

{{- else if (and .Release.IsUpgrade .Values.controller.webhook.preserveTLSCerts $currentSecret ) }}
tls.key: {{ index $currentSecret.data "tls.key" }}
tls.crt: {{ index $currentSecret.data "tls.crt" }}
ca.crt: {{ index $currentSecret.data "ca.crt" }}

{{- else }}
{{- $svcName := printf "openeverest-controller-webhook" }}
{{- $svcNameWithNS := ( printf "%s.%s" $svcName .Release.Namespace ) }}
{{- $fullName := ( printf "%s.svc" $svcNameWithNS ) }}
{{- $altNames := list $svcName $svcNameWithNS $fullName }}
{{- $ca := genCA $svcName 3650 }}
{{- $cert := genSignedCert $fullName nil $altNames 3650 $ca }}
tls.key: {{ $cert.Key | b64enc }}
tls.crt: {{ $cert.Cert | b64enc }}
ca.crt: {{ $ca.Cert | b64enc }}
{{- end }}
{{- end }}
