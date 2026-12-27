// Copyright (C) 2026 The OpenEverest Contributors
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
// http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package verify

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/openeverest/openeverest/provider-sdk/v2/internal/generate"
)

const shippedFile = "definition/" + generate.ShippedBackupClassesFile

// releasedChart is stampedChart released as appVersion, with the Provider
// reporting providerRelease and its BackupClass stamped classRelease, as
// generate writes them. An empty release leaves the field out.
func releasedChart(appVersion, providerRelease, classRelease string) map[string]string {
	chart := strings.Replace(stampedChart()["Chart.yaml"], "version: 0.1.0\n", "version: 0.1.0\nappVersion: \""+appVersion+"\"\n", 1)
	if appVersion == "" {
		chart = stampedChart()["Chart.yaml"]
	}
	spec := "spec: {}\n"
	if providerRelease != "" {
		spec = "spec:\n  release:\n    version: \"" + providerRelease + "\"\n"
	}
	return with(stampedChart(), map[string]string{
		"Chart.yaml":                       chart,
		"templates/provider.yaml":          strings.Replace(stampedChart()["templates/provider.yaml"], "spec: {}\n", spec, 1),
		"generated/backupclasses/pbm.yaml": backupClass("pbm", classRelease),
	})
}

// backupClass is a generated BackupClass stamped with release.
func backupClass(name, release string) string {
	stamp := ""
	if release != "" {
		stamp = "    openeverest.io/provider-version: \"" + release + "\"\n"
	}
	return "apiVersion: backup.openeverest.io/v1alpha1\nkind: BackupClass\nmetadata:\n  name: " + name +
		"\n  annotations:\n    openeverest.io/contract-version: " + released + "\n" + stamp + "spec: {}\n"
}

func TestRunReleaseVersion(t *testing.T) {
	t.Parallel()

	tests := map[string]struct {
		chart map[string]string
		// definition is the definition directory; nil skips the embedded
		// BackupClasses.
		definition     map[string]string
		releaseVersion string
		wantProblems   []string
	}{
		"consistent": {
			chart:      releasedChart("0.4.6", "0.4.6", "0.4.6"),
			definition: map[string]string{generate.ShippedBackupClassesFile: backupClass("pbm", "0.4.6")},
		},
		"consistent, released as the tag": {
			chart:          releasedChart("0.4.6", "0.4.6", "0.4.6"),
			definition:     map[string]string{generate.ShippedBackupClassesFile: backupClass("pbm", "0.4.6")},
			releaseVersion: "0.4.6",
		},
		"tagged without a bump commit": {
			chart:          releasedChart("0.4.6", "0.4.6", "0.4.6"),
			definition:     map[string]string{generate.ShippedBackupClassesFile: backupClass("pbm", "0.4.6")},
			releaseVersion: "0.4.7",
			wantProblems: []string{
				"Chart.yaml has appVersion \"0.4.6\", but the release is 0.4.7; run `make bump VERSION=0.4.7` and commit the result before tagging",
			},
		},
		// provider-cloudnative-pg 0.4.6: the chart job regenerated, the
		// image was built from the commit.
		"image embeds an older release than the chart": {
			chart:      releasedChart("0.4.6", "0.4.6", "0.4.6"),
			definition: map[string]string{generate.ShippedBackupClassesFile: backupClass("pbm", "0.4.4")},
			wantProblems: []string{
				"BackupClass pbm (" + shippedFile + ") has openeverest.io/provider-version 0.4.4, but Chart.yaml has appVersion 0.4.6; " + releaseHint,
			},
		},
		// provider-sdk#57: prepare-chart stamped appVersion only.
		"appVersion stamped without generate": {
			chart:          releasedChart("0.6.1", "0.6.0", "0.6.0"),
			definition:     map[string]string{generate.ShippedBackupClassesFile: backupClass("pbm", "0.6.0")},
			releaseVersion: "0.6.1",
			wantProblems: []string{
				"BackupClass pbm (templates/backupclasses.yaml) has openeverest.io/provider-version 0.6.0, but Chart.yaml has appVersion 0.6.1; " + releaseHint,
				"Provider x (templates/provider.yaml) has spec.release.version 0.6.0, but Chart.yaml has appVersion 0.6.1; " + releaseHint,
				"BackupClass pbm (" + shippedFile + ") has openeverest.io/provider-version 0.6.0, but Chart.yaml has appVersion 0.6.1; " + releaseHint,
			},
		},
		"nothing stamped": {
			chart:      releasedChart("0.4.6", "", ""),
			definition: map[string]string{generate.ShippedBackupClassesFile: backupClass("pbm", "")},
			wantProblems: []string{
				"BackupClass pbm (templates/backupclasses.yaml) has no openeverest.io/provider-version, but Chart.yaml has appVersion 0.4.6; " + releaseHint,
				"Provider x (templates/provider.yaml) has no spec.release.version, but Chart.yaml has appVersion 0.4.6; " + releaseHint,
				"BackupClass pbm (" + shippedFile + ") has no openeverest.io/provider-version, but Chart.yaml has appVersion 0.4.6; " + releaseHint,
			},
		},
		"chart class the binary does not embed": {
			chart:      releasedChart("0.4.6", "0.4.6", "0.4.6"),
			definition: map[string]string{generate.ShippedBackupClassesFile: backupClass("other", "0.4.6")},
			wantProblems: []string{
				"the chart renders BackupClass pbm, but " + shippedFile + ", which the provider binary embeds, does not hold it; run `make generate`",
			},
		},
		"embedded classes missing": {
			chart:      releasedChart("0.4.6", "0.4.6", "0.4.6"),
			definition: map[string]string{"provider.yaml": "name: x\n"},
			wantProblems: []string{
				"the chart renders BackupClasses, but " + shippedFile + ", which the provider binary embeds, is missing; run `make generate`",
			},
		},
		"no BackupClasses": {
			chart: with(releasedChart("0.4.6", "0.4.6", "0.4.6"), map[string]string{
				"generated/backupclasses/pbm.yaml":      "",
				"templates/" + generate.CompatCheckFile: generate.CompatCheck([]string{providersCRD}),
			}),
			definition: map[string]string{"provider.yaml": "name: x\n"},
		},
		"embedded classes not checked": {
			chart: releasedChart("0.4.6", "0.4.6", "0.4.6"),
		},
		"no appVersion": {
			chart:      releasedChart("", "", ""),
			definition: map[string]string{generate.ShippedBackupClassesFile: backupClass("pbm", "")},
		},
		"no appVersion, released as the tag": {
			chart:          releasedChart("", "", ""),
			definition:     map[string]string{generate.ShippedBackupClassesFile: backupClass("pbm", "")},
			releaseVersion: "0.1.0",
			wantProblems: []string{
				"Chart.yaml has appVersion \"\", but the release is 0.1.0; run `make bump VERSION=0.1.0` and commit the result before tagging",
			},
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			definitionDir := ""
			if tt.definition != nil {
				definitionDir = writeChart(t, tt.definition)
			}

			res, err := Run(Options{
				ChartDir:        writeChart(t, tt.chart),
				ContractVersion: released,
				ReleaseVersion:  tt.releaseVersion,
				DefinitionDir:   definitionDir,
			})

			require.NoError(t, err)
			var want []string
			for _, p := range tt.wantProblems {
				want = append(want, strings.ReplaceAll(p, shippedFile, filepath.Join(definitionDir, generate.ShippedBackupClassesFile)))
			}
			assert.Equal(t, want, res.Problems)
		})
	}
}

func TestRunReleaseVersionUnreadableEmbeddedClasses(t *testing.T) {
	t.Parallel()

	_, err := Run(Options{
		ChartDir:        writeChart(t, releasedChart("0.4.6", "0.4.6", "0.4.6")),
		ContractVersion: released,
		DefinitionDir:   writeChart(t, map[string]string{generate.ShippedBackupClassesFile: "metadata: [\n"}),
	})

	require.Error(t, err)
	assert.Contains(t, err.Error(), "decoding")
}
