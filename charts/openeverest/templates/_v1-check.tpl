{{/*
openeverest.v1Check fails the render when the cluster runs OpenEverest v1,
whatever the release: an install next to v1, and a helm upgrade of a v1
release to this chart (v1 and v2 share the chart name openeverest). It takes
the root context.

The signal is v1's operator Deployment, openeverest.v1.operatorDeployment, in
openeverest.v1.systemNamespace, where v1's chart always installs it. The
migration tool, openeverest-v1-to-v2, deletes it before it installs v2, and
annotates that Namespace with openeverest.v1.switchedAnnotation first, which
lets the render through whatever v1 objects are left; its rollback removes
the annotation.

It fails before anything is applied. helm template and Argo CD render
without a cluster, so lookup finds nothing and the check passes there; the
hook Job's upgrade-check and the controller and server at startup apply the
same rule with the same message (internal/upgrade.CheckV1 in this
repository). internal/upgrade's tests check that the names and the message
below equal the Go constants.
*/}}
{{- define "openeverest.v1Check" -}}
{{- $namespace := include "openeverest.v1.systemNamespace" . -}}
{{- $deployment := include "openeverest.v1.operatorDeployment" . -}}
{{- if lookup "apps/v1" "Deployment" $namespace $deployment -}}
  {{- $ns := lookup "v1" "Namespace" "" $namespace -}}
  {{- $annotations := dig "metadata" "annotations" dict ($ns | default dict) -}}
  {{- if not (hasKey $annotations (include "openeverest.v1.switchedAnnotation" .)) -}}
    {{- fail (printf (include "openeverest.v1.message" .) $deployment $namespace (include "openeverest.v1.migrationDocs" .)) -}}
  {{- end -}}
{{- end -}}
{{- end -}}

{{- define "openeverest.v1.operatorDeployment" -}}everest-operator{{- end -}}
{{- define "openeverest.v1.systemNamespace" -}}everest-system{{- end -}}
{{- define "openeverest.v1.switchedAnnotation" -}}migration.openeverest.io/switched{{- end -}}
{{- define "openeverest.v1.migrationDocs" -}}https://openeverest.io/docs/current/upgrade/from_v1/upgrade_from_v1/{{- end -}}
{{- define "openeverest.v1.message" -}}OpenEverest v1 runs in this cluster: the Deployment %s is in the Namespace %s. OpenEverest 2 can't be installed next to it, nor over it with helm upgrade: only openeverest-v1-to-v2 moves an installation from v1 to v2. See %s{{- end -}}
