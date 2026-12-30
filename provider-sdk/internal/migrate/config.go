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

package migrate

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"

	"golang.org/x/mod/semver"
	"sigs.k8s.io/yaml"
)

// ConfigFile is the file at the module root where provider-sdk records the
// OpenEverest version the project was migrated to and the migrations
// applied to it.
const ConfigFile = ".provider-sdk.yaml"

const configHeader = `# provider-sdk records here the OpenEverest version this project was last
# migrated to and the migrations applied to it. provider-sdk migrate reads it.
`

// Config is the content of ConfigFile.
type Config struct {
	// Version is the version of the OpenEverest modules the project was last
	// migrated to.
	Version string `json:"version"`
	// Migrations are the migrations applied, by name.
	Migrations []string `json:"migrations"`

	// data is the file as read, and missing is true when there was none.
	data    []byte
	missing bool
}

// readConfig reads the ConfigFile of the module in dir.
func readConfig(dir string) (*Config, error) {
	data, err := os.ReadFile(filepath.Join(dir, ConfigFile))
	if errors.Is(err, fs.ErrNotExist) {
		return &Config{missing: true}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("reading %s: %w", ConfigFile, err)
	}
	cfg := &Config{}
	if err := yaml.UnmarshalStrict(data, cfg); err != nil {
		return nil, fmt.Errorf("parsing %s: %w", ConfigFile, err)
	}
	cfg.data = data
	return cfg, nil
}

// record records the migrations to version, and returns the file to write
// and whether it changed. It never lowers the version recorded.
func (c *Config) record(version string, migrations ...string) ([]byte, bool) {
	if c.Version == "" || semver.Compare(c.Version, version) < 0 {
		c.Version = version
	}
	for _, m := range migrations {
		if !slices.Contains(c.Migrations, m) {
			c.Migrations = append(c.Migrations, m)
		}
	}
	var b bytes.Buffer
	b.WriteString(configHeader)
	fmt.Fprintf(&b, "version: %s\nmigrations:\n", c.Version)
	for _, m := range c.Migrations {
		fmt.Fprintf(&b, "  - %s\n", m)
	}
	return b.Bytes(), !bytes.Equal(b.Bytes(), c.data)
}
