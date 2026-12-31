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

package inventory

import (
	"context"
	"errors"
	"fmt"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/names"
)

// InsecurePasswordAnnotationPrefix marks, on v1's accounts Secret, the
// users whose password is still the generated one, stored in plain text:
// insecure-password/<user>.
const InsecurePasswordAnnotationPrefix = "insecure-password/"

// adminUser is the user v1 generates a password for.
const adminUser = "admin"

// Platform is what v1's server keeps in the system namespace that the
// migration keeps or gives a v2 name: its Service, its TLS Secret, and
// the platform Secrets and ConfigMaps of names.Platform.
type Platform struct {
	// ServerService is the name of the server's Service, the release's
	// server.service.name.
	ServerService string `json:"serverService"`
	// ServerTLSSecret is the name of the Secret the server serves HTTPS
	// with, the release's server.tls.secret.name; "" when it serves plain
	// HTTP.
	ServerTLSSecret string `json:"serverTlsSecret,omitempty"`
	// Secrets and ConfigMaps are the names of the platform Secrets and
	// ConfigMaps that exist, in the order of names.Platform.
	Secrets    []string `json:"secrets"`
	ConfigMaps []string `json:"configMaps"`
	// InitialAdminPassword reports whether admin's password is still the
	// generated one.
	InitialAdminPassword bool `json:"initialAdminPassword,omitempty"`
}

// discoverPlatform reads the Platform of v1 in namespace, whose main
// release rel is, nil when none was found: then the server's Service has
// its default name, and the server serves plain HTTP.
func discoverPlatform(ctx context.Context, c client.Reader, namespace string, rel *Release) (*Platform, error) {
	p := &Platform{ServerService: names.DefaultServerService, Secrets: []string{}, ConfigMaps: []string{}}
	if rel != nil {
		values, err := releaseValues(ctx, c, rel)
		if err != nil {
			return nil, err
		}
		p.ServerService, p.ServerTLSSecret = values.server()
	}
	for _, kind := range []string{"Secret", "ConfigMap"} {
		for _, name := range names.V1Platform(kind) {
			m := &metav1.PartialObjectMetadata{}
			m.SetGroupVersionKind(corev1.SchemeGroupVersion.WithKind(kind))
			err := c.Get(ctx, client.ObjectKey{Namespace: namespace, Name: name}, m)
			if apierrors.IsNotFound(err) {
				continue
			}
			if err != nil {
				return nil, fmt.Errorf("read the %s %s/%s: %w", kind, namespace, name, err)
			}
			if kind == "ConfigMap" {
				p.ConfigMaps = append(p.ConfigMaps, name)
				continue
			}
			p.Secrets = append(p.Secrets, name)
			if name == names.V1(names.Accounts) {
				_, p.InitialAdminPassword = m.Annotations[InsecurePasswordAnnotationPrefix+adminUser]
			}
		}
	}
	return p, nil
}

// values are the values of a release: those it was installed with, over
// its chart's.
type values struct {
	config, defaults map[string]any
}

// server returns the name of the server's Service, and of the Secret it
// serves HTTPS with, "" when it serves plain HTTP.
func (v values) server() (string, string) {
	service := names.DefaultServerService
	if s, ok := v.lookup("server", "service", "name").(string); ok && s != "" {
		service = s
	}
	if on, _ := v.lookup("server", "tls", "enabled").(bool); !on {
		return service, ""
	}
	tls := names.DefaultServerTLSSecret
	if s, ok := v.lookup("server", "tls", "secret", "name").(string); ok && s != "" {
		tls = s
	}
	return service, tls
}

// lookup returns the value at path, nil when neither has it.
func (v values) lookup(path ...string) any {
	if x, ok := lookupValue(v.config, path); ok {
		return x
	}
	x, _ := lookupValue(v.defaults, path)
	return x
}

func lookupValue(m map[string]any, path []string) (any, bool) {
	var cur any = m
	for _, k := range path {
		obj, ok := cur.(map[string]any)
		if !ok {
			return nil, false
		}
		if cur, ok = obj[k]; !ok {
			return nil, false
		}
	}
	return cur, cur != nil
}

// releaseValues returns the values of the latest revision of rel.
func releaseValues(ctx context.Context, c client.Reader, rel *Release) (values, error) {
	s, err := latestRecord(ctx, c, rel.Namespace, rel.Name)
	if errors.Is(err, errNoRelease) {
		return values{}, nil
	}
	if err != nil {
		return values{}, err
	}
	r, err := decodeRelease(s.Data[helmReleaseKey])
	if err != nil {
		return values{}, fmt.Errorf("decode Helm release Secret %s: %w", s.Name, err)
	}
	return values{config: r.Config, defaults: r.Chart.Values}, nil
}
