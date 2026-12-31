{{- /*
Refuses an in-place upgrade from an OpenEverest release that this one can't
upgrade (see openeverest-crds.upgradeCheck in _helpers.tpl). Users upgrade this
chart first, and the openeverest chart's check-crd.yaml refuses to upgrade
until the CRDs match it, so this guards both charts, also when the
openeverest chart installs this one as its subchart.

The file name doesn't end in .yaml because the CRD sync and the release
scripts treat every templates/*.yaml as a CRD.
*/ -}}
{{- include "openeverest-crds.upgradeCheck" (dict "root" . "release" .Chart.AppVersion "annotations" .Chart.Annotations) -}}
