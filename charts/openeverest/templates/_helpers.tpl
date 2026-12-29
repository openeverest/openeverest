{{/*
Whether the target cluster is OpenShift: forced by compatibility.openshift,
otherwise detected from the SecurityContextConstraints API.
*/}}
{{- define "openeverest.isOpenShift" -}}
{{- if or (dig "compatibility" "openshift" false .Values.AsMap) (.Capabilities.APIVersions.Has "security.openshift.io/v1/SecurityContextConstraints") -}}
true
{{- end -}}
{{- end }}

{{/*
Pod runAsUser for the scratch-based Everest image, which declares no USER.
Omitted on OpenShift: its restricted-v2 SCC assigns a UID from the namespace
range and rejects any other.
*/}}
{{- define "openeverest.podRunAsUser" -}}
{{- if not (include "openeverest.isOpenShift" .) }}
runAsUser: 65532
{{- end }}
{{- end }}

{{/*
The labels of the chart's objects. Their names are fixed,
openeverest-<component>[-<purpose>], whatever the release is called.

openeverest.selectorLabels, given the component (server, controller or one of
their parts), are the ones the Deployments, Services and PDBs select pods by,
which can't change once a Deployment exists: they name no release or
version.

openeverest.labels, given a list of the root context and the component, are
the recommended labels (https://helm.sh/docs/chart_best_practices/labels/),
which every object of the chart carries.
*/}}
{{- define "openeverest.selectorLabels" -}}
app.kubernetes.io/name: openeverest
app.kubernetes.io/component: {{ . }}
{{- end }}

{{- define "openeverest.labels" -}}
{{- $root := index . 0 -}}
{{ include "openeverest.selectorLabels" (index . 1) }}
app.kubernetes.io/part-of: openeverest
app.kubernetes.io/instance: {{ $root.Release.Name }}
app.kubernetes.io/version: {{ $root.Chart.AppVersion | quote }}
app.kubernetes.io/managed-by: {{ $root.Release.Service }}
helm.sh/chart: {{ printf "%s-%s" $root.Chart.Name $root.Chart.Version | replace "+" "_" | trunc 63 | trimSuffix "-" }}
{{- end }}

{{/*
"true" when telemetry is on. telemetry is a map; the boolean it used to be is still accepted.
*/}}
{{- define "openeverest.telemetryEnabled" -}}
{{- if kindIs "bool" .Values.telemetry -}}
{{- .Values.telemetry -}}
{{- else -}}
{{- dig "enabled" true (.Values.telemetry | default dict) -}}
{{- end -}}
{{- end }}

{{/*
The names of the Services the chart renders. Every template that names one
of them, and the certificates for them, takes it from here.
*/}}
{{- define "openeverest.serverServiceName" -}}
{{- .Values.server.service.name }}
{{- end }}

{{- define "openeverest.webhookServiceName" -}}
openeverest-controller-webhook
{{- end }}

{{/*
The DNS names of a Service, as a JSON list, given a dict with its "name"
and "namespace": what a certificate for it must be valid for.
*/}}
{{- define "openeverest.serviceDNSNames" -}}
{{- $withNS := printf "%s.%s" .name .namespace }}
{{- list .name $withNS (printf "%s.svc" $withNS) (printf "%s.svc.cluster.local" $withNS) | toJson }}
{{- end }}

{{/*
The port of the server's Service: server.service.port, or 8080, 443 with TLS.
*/}}
{{- define "openeverest.serverServicePort" -}}
{{- .Values.server.service.port | default (ternary 443 8080 .Values.server.tls.enabled) -}}
{{- end }}

{{/*
The annotations of an object the chart renders only while values set it, such
as openeverest-rbac: the release keeps it when the values stop setting it, and
so does Argo CD, which ignores helm.sh/resource-policy. Deleted, the server
and the controller would put a default in its place, which for
openeverest-rbac turns RBAC off.
*/}}
{{- define "openeverest.valuesManagedAnnotations" -}}
helm.sh/resource-policy: keep
argocd.argoproj.io/sync-options: Prune=false
{{- end }}

{{/*
TLS certs for the controller's webhooks
*/}}

{{- define "openeverest.controllerTLSCerts" -}}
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
{{- $svcName := include "openeverest.webhookServiceName" . }}
{{- $altNames := include "openeverest.serviceDNSNames" (dict "name" $svcName "namespace" .Release.Namespace) | fromJsonArray }}
{{- $ca := genCA $svcName 3650 }}
{{- $cert := genSignedCert (index $altNames 2) nil $altNames 3650 $ca }}
tls.key: {{ $cert.Key | b64enc }}
tls.crt: {{ $cert.Cert | b64enc }}
ca.crt: {{ $ca.Cert | b64enc }}
{{- end }}
{{- end }}

{{/*
The image of a container, given a list of the root context and the image
values: server.image, or controller.image, which defaults to the server's.
A digest, when set, pins the image instead of the tag.
*/}}
{{- define "openeverest.image" -}}
{{- $root := index . 0 -}}
{{- $image := index . 1 -}}
{{- $server := $root.Values.server.image -}}
{{- $repository := $image.repository | default $server.repository -}}
{{- /* The server's digest names the server's repository only. */ -}}
{{- $digest := $image.digest | default (ternary $server.digest "" (empty $image.repository)) -}}
{{- if $digest -}}
{{ $repository }}@{{ $digest }}
{{- else -}}
{{ $repository }}:{{ $image.tag | default $server.tag | default $root.Chart.AppVersion }}
{{- end -}}
{{- end }}

{{/*
The labels of a component's pods, given a list of the root context, the
component and the extra labels its podLabels value sets: the chart's labels
win over the extra ones, so that the Deployment still selects its pods.
*/}}
{{- define "openeverest.podLabels" -}}
{{- $labels := include "openeverest.labels" (list (index . 0) (index . 1)) | fromYaml -}}
{{- toYaml (merge $labels (index . 2 | default dict)) -}}
{{- end }}

{{/*
The pod spec fields that the server, the controller and the controller's
hook share, given the root context: the image pull secrets.
*/}}
{{- define "openeverest.imagePullSecrets" -}}
{{- with .Values.imagePullSecrets }}
imagePullSecrets:
  {{- toYaml . | nindent 2 }}
{{- end }}
{{- end }}
