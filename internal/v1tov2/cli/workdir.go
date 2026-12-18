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

package cli

import (
	"strings"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/kube"
)

// inClusterContext stands for the kubeconfig context in the default work
// directory when there is no kubeconfig, and the tool runs in a Pod.
const inClusterContext = "in-cluster"

// defaultWorkdir returns the work directory used when --workdir is unset:
// ./everest-v1-to-v2-<context>, after the kubeconfig context o selects, so
// that upgrading several clusters from one directory keeps their files
// apart.
func defaultWorkdir(o kube.Options) (string, error) {
	kubeContext, err := kube.CurrentContext(o)
	if err != nil {
		return "", err
	}
	if kubeContext == "" {
		kubeContext = inClusterContext
	}
	return workdirFor(kubeContext), nil
}

// workdirFor returns the default work directory of kubeContext. Characters
// that aren't safe in a file name, such as the / and : of an EKS context's
// ARN, become _.
func workdirFor(kubeContext string) string {
	return Name + "-" + strings.Map(fileNameRune, kubeContext)
}

func fileNameRune(r rune) rune {
	switch {
	case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '.', r == '-', r == '_':
		return r
	default:
		return '_'
	}
}
