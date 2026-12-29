{{- /*
Runs the upgrade check of check-upgrade.tpl again in a hook Job, against the
cluster, for what never renders against it: Argo CD syncs and helm rollback
(see openeverest-crds.upgradeCheckHook in _helpers.tpl). The hooks of this chart
run before its CRDs are replaced, whether it's installed on its own, as the
openeverest chart's subchart, or as its own Argo CD Application, so the Job
reads the CRDs of the release being replaced.

The file name doesn't end in .yaml because the CRD sync and the release
scripts treat every templates/*.yaml as a CRD.
*/ -}}
{{- include "openeverest-crds.upgradeCheckHook" (dict "root" . "release" .Chart.AppVersion "annotations" .Chart.Annotations) -}}
