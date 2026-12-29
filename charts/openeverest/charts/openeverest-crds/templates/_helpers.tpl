{{/*
openeverest-crds.upgradeCheck fails the render when the cluster runs an
OpenEverest release that this one can't upgrade in place. It takes a dict of:

  root         the root context;
  release      the OpenEverest release of the chart, its appVersion;
  annotations  the chart's annotations. openeverest.io/upgradable-from, which
               annotate-chart copies from the CRDs for a release
               (UPGRADE_CHECK=true), lists the releases this one upgrades in
               place, comma-separated; empty, the release needs a fresh
               install. Without it, as in the charts built from main and in
               feature builds, nothing is checked.

The installed release is the openeverest.io/version label of each core CRD in
the cluster, a CRD of an openeverest.io group with the openeverest.io/crd
label. The check passes when there are none, as on a fresh install or a
render without a cluster (helm template, Argo CD), for the release of the
chart, for a listed release, and for the release
upgrade.acknowledgeUnsupportedFrom names. An installed release refused that
is newer than the chart's, by SemVer precedence, is refused as a downgrade.

A CRD of an openeverest.io group that carries the everest.percona.com/crd or
everest.percona.com/version label is stale: an earlier pre-release of
OpenEverest 2 left it, from before the rename to openeverest.io keys. The
check refuses to install over stale CRDs, whatever is acknowledged, and names
them.

It fails before anything is applied, so a refused upgrade leaves no failed
release behind.

The upgrade-check subcommand of the OpenEverest controller, which the hook Job
of openeverest-crds.upgradeCheckHook runs, applies the same rules with the same
messages (pkg/upgrade in the openeverest repository): keep the two in sync.
*/}}
{{- define "openeverest-crds.upgradeCheck" -}}
{{- $release := .release -}}
{{- $declared := false -}}
{{- $upgradableFrom := list -}}
{{- range $key, $value := .annotations -}}
  {{- if eq $key "openeverest.io/upgradable-from" -}}
    {{- $declared = true -}}
    {{- range splitList "," $value -}}
      {{- if trim . -}}
        {{- $upgradableFrom = append $upgradableFrom (trim .) -}}
      {{- end -}}
    {{- end -}}
  {{- end -}}
{{- end -}}
{{- if $declared -}}
  {{- $acknowledged := (.root.Values.upgrade | default dict).acknowledgeUnsupportedFrom | default "" -}}
  {{- $refused := list -}}
  {{- $stale := list -}}
  {{- range (lookup "apiextensions.k8s.io/v1" "CustomResourceDefinition" "" "").items -}}
    {{- $labels := .metadata.labels | default dict -}}
    {{- if hasSuffix ".openeverest.io" .spec.group -}}
      {{- if or (hasKey $labels "everest.percona.com/crd") (hasKey $labels "everest.percona.com/version") -}}
        {{- $stale = append $stale .metadata.name -}}
      {{- else if hasKey $labels "openeverest.io/crd" -}}
        {{- $installed := get $labels "openeverest.io/version" -}}
        {{- if and $installed (ne $installed $release) (not (has $installed $upgradableFrom)) (ne $installed $acknowledged) -}}
          {{- $refused = append $refused $installed | uniq -}}
        {{- end -}}
      {{- end -}}
    {{- end -}}
  {{- end -}}
  {{- if $stale -}}
    {{- fail (printf "OpenEverest %s can't be installed over CRDs that an earlier pre-release of OpenEverest 2 left, which carry the everest.percona.com/crd or everest.percona.com/version label: %s. Back up your databases, uninstall OpenEverest and delete these CRDs, then install %s." $release (join ", " $stale) $release) -}}
  {{- end -}}
  {{- if $refused -}}
    {{- $value := include "openeverest-crds.acknowledgeValue" .root -}}
    {{- $newer := list -}}
    {{- if include "openeverest-crds.validVersion" $release -}}
      {{- range $refused -}}
        {{- if and (include "openeverest-crds.validVersion" .) (eq ((semver .).Compare (semver $release)) 1) -}}
          {{- $newer = append $newer . -}}
        {{- end -}}
      {{- end -}}
    {{- end -}}
    {{- if $newer -}}
      {{- fail (printf "OpenEverest %s is older than OpenEverest %s, which this cluster runs: rolling back or downgrading in place isn't supported. To try it anyway, set %s=%s." $release (join ", " $newer) $value (first $newer)) -}}
    {{- end -}}
    {{- $anyway := printf "To try the upgrade anyway, set %s=%s." $value (first $refused) -}}
    {{- if $upgradableFrom -}}
      {{- fail (printf "OpenEverest %s upgrades in place only from %s, and this cluster runs OpenEverest %s: upgrade to one of those releases first. %s" $release (join ", " $upgradableFrom) (join ", " $refused) $anyway) -}}
    {{- else -}}
      {{- fail (printf "OpenEverest %s needs a fresh install: it can't upgrade OpenEverest %s in place. Back up your databases, uninstall OpenEverest and its CRDs, then install %s. %s" $release (join ", " $refused) $release $anyway) -}}
    {{- end -}}
  {{- end -}}
{{- end -}}
{{- end -}}

{{/*
openeverest-crds.upgradeCheckHook renders a Job that runs the upgrade check of
openeverest-crds.upgradeCheck against the cluster as a pre-install, pre-upgrade
and pre-rollback hook, with a ServiceAccount that may only read CRDs, and
the Deployment and Namespace of OpenEverest v1 that the check refuses to run
next to. It
takes the same dict, and renders nothing without the
openeverest.io/upgradable-from annotation or with
upgrade.check.hook.enabled=false.

The render-time check can't see the cluster when Argo CD renders the chart
with helm template, and doesn't run when helm rollback re-applies a stored
manifest. Argo CD runs pre-install and pre-upgrade hooks as PreSync hooks, and
helm rollback runs the pre-rollback hooks of the revision it rolls back to, so
the Job checks both before anything is applied. The Job runs the
upgrade-check subcommand of the OpenEverest controller, from the image of
upgrade.check.image.
*/}}
{{- define "openeverest-crds.upgradeCheckHook" -}}
{{- $declared := false -}}
{{- $upgradableFrom := "" -}}
{{- range $key, $value := .annotations -}}
  {{- if eq $key "openeverest.io/upgradable-from" -}}
    {{- $declared = true -}}
    {{- $upgradableFrom = $value -}}
  {{- end -}}
{{- end -}}
{{- $check := .root.Values.upgrade.check -}}
{{- if and $declared $check.hook.enabled -}}
{{- $name := printf "%s-upgrade-check" .root.Release.Name | trunc 63 | trimSuffix "-" -}}
{{- $namespace := .root.Release.Namespace -}}
apiVersion: v1
kind: ServiceAccount
metadata:
  name: {{ $name }}
  namespace: {{ $namespace }}
  annotations:
    helm.sh/hook: pre-install,pre-upgrade,pre-rollback
    helm.sh/hook-weight: "-10"
    helm.sh/hook-delete-policy: before-hook-creation,hook-succeeded
---
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRole
metadata:
  name: {{ $name }}
  annotations:
    helm.sh/hook: pre-install,pre-upgrade,pre-rollback
    helm.sh/hook-weight: "-10"
    helm.sh/hook-delete-policy: before-hook-creation,hook-succeeded
rules:
- apiGroups:
  - apiextensions.k8s.io
  resources:
  - customresourcedefinitions
  verbs:
  - get
  - list
# The check refuses running next to OpenEverest v1, whose operator
# Deployment it looks for in v1's system Namespace, and whose Namespace it
# reads for the migration's annotation (internal/upgrade.CheckV1).
- apiGroups:
  - apps
  resources:
  - deployments
  resourceNames:
  - everest-operator
  verbs:
  - get
- apiGroups:
  - ""
  resources:
  - namespaces
  resourceNames:
  - everest-system
  verbs:
  - get
---
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRoleBinding
metadata:
  name: {{ $name }}
  annotations:
    helm.sh/hook: pre-install,pre-upgrade,pre-rollback
    helm.sh/hook-weight: "-10"
    helm.sh/hook-delete-policy: before-hook-creation,hook-succeeded
roleRef:
  apiGroup: rbac.authorization.k8s.io
  kind: ClusterRole
  name: {{ $name }}
subjects:
- kind: ServiceAccount
  name: {{ $name }}
  namespace: {{ $namespace }}
---
apiVersion: batch/v1
kind: Job
metadata:
  name: {{ $name }}
  namespace: {{ $namespace }}
  annotations:
    helm.sh/hook: pre-install,pre-upgrade,pre-rollback
    helm.sh/hook-weight: "0"
    helm.sh/hook-delete-policy: before-hook-creation,hook-succeeded
spec:
  # The check is a single read; running it again would not change its answer.
  backoffLimit: 0
  activeDeadlineSeconds: 120
  template:
    spec:
      containers:
      - name: upgrade-check
        image: {{ printf "%s:%s" $check.image.repository ($check.image.tag | default .release) | quote }}
        imagePullPolicy: {{ $check.image.pullPolicy }}
        command:
        - /openeverest-controller
        args:
        - upgrade-check
        - {{ printf "--release=%s" .release | quote }}
        - {{ printf "--upgradable-from=%s" $upgradableFrom | quote }}
        - {{ printf "--acknowledge-unsupported-from=%s" (.root.Values.upgrade.acknowledgeUnsupportedFrom | default "") | quote }}
        - {{ printf "--acknowledge-value=%s" (include "openeverest-crds.acknowledgeValue" .root) | quote }}
        resources:
          {{- toYaml $check.resources | nindent 10 }}
        securityContext:
          allowPrivilegeEscalation: false
          capabilities:
            drop:
            - ALL
          readOnlyRootFilesystem: true
        # Shows why the check refused in the pod's status too.
        terminationMessagePolicy: FallbackToLogsOnError
      restartPolicy: Never
      securityContext:
        runAsNonRoot: true
        {{- include "openeverest-crds.podRunAsUser" .root | nindent 8 }}
        seccompProfile:
          type: RuntimeDefault
      serviceAccountName: {{ $name }}
      terminationGracePeriodSeconds: 10
{{- end -}}
{{- end -}}

{{/*
openeverest-crds.acknowledgeValue is the value that acknowledges an upgrade the
check refuses: upgrade.acknowledgeUnsupportedFrom, under openeverest-crds. when the
openeverest chart installs this one as its subchart. It takes the root
context.
*/}}
{{- define "openeverest-crds.acknowledgeValue" -}}
{{- if contains "/charts/" .Template.BasePath -}}
openeverest-crds.upgrade.acknowledgeUnsupportedFrom
{{- else -}}
upgrade.acknowledgeUnsupportedFrom
{{- end -}}
{{- end -}}

{{/*
openeverest-crds.validVersion returns "true" when its argument is a SemVer 2.0.0
version: MAJOR.MINOR.PATCH, optional pre-release and build metadata, no "v"
prefix, no short forms, no leading zeros. Helm's semver accepts all of those,
so only versions this accepts are passed to it.
*/}}
{{- define "openeverest-crds.validVersion" -}}
{{- if and (kindIs "string" .) (regexMatch "^(0|[1-9][0-9]*)[.](0|[1-9][0-9]*)[.](0|[1-9][0-9]*)(-(0|[1-9][0-9]*|[0-9]*[a-zA-Z-][0-9a-zA-Z-]*)([.](0|[1-9][0-9]*|[0-9]*[a-zA-Z-][0-9a-zA-Z-]*))*)?([+][0-9a-zA-Z-]+([.][0-9a-zA-Z-]+)*)?$" .) -}}
true
{{- end -}}
{{- end -}}

{{/*
Whether the target cluster is OpenShift: forced by compatibility.openshift,
otherwise detected from the SecurityContextConstraints API. A copy of the
openeverest chart's everest.isOpenShift.
*/}}
{{- define "openeverest-crds.isOpenShift" -}}
{{- if or (dig "compatibility" "openshift" false .Values.AsMap) (.Capabilities.APIVersions.Has "security.openshift.io/v1/SecurityContextConstraints") -}}
true
{{- end -}}
{{- end -}}

{{/*
Pod runAsUser for the scratch-based OpenEverest image, which declares no USER.
Omitted on OpenShift: its restricted-v2 SCC assigns a UID from the namespace
range and rejects any other. A copy of the openeverest chart's
everest.podRunAsUser.
*/}}
{{- define "openeverest-crds.podRunAsUser" -}}
{{- if not (include "openeverest-crds.isOpenShift" .) -}}
runAsUser: 65532
{{- end -}}
{{- end -}}
