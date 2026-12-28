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

package generate

import (
	"bytes"
	"errors"
	"fmt"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"golang.org/x/image/webp"

	common "github.com/openeverest/openeverest/api/v2/common/v1alpha1"
)

// Identity is the provider's human-readable identity from
// definition/provider.yaml, published as Provider.spec.displayName,
// description, vendor and iconData. Every field is optional.
type Identity struct {
	DisplayName string
	Description string
	Vendor      string
	IconData    common.IconData
}

// The identity keys of provider.yaml, which are also the Provider spec's.
const (
	keyDisplayName = "displayName"
	keyDescription = "description"
	keyVendor      = "vendor"
)

// The maxLength of the Provider CRD's identity fields, checked here so a
// chart that the API server would refuse is never generated.
const (
	maxDisplayNameLength = 63
	maxDescriptionLength = 1024
	maxVendorLength      = 63
)

// assembleIdentity reads displayName, description, vendor and icon from
// provider.yaml. icon is a path to a PNG or WebP file, relative to the
// definition directory, which is inlined as iconData.
func assembleIdentity(defDir string, provider map[string]any) (Identity, error) {
	var id Identity
	for _, f := range []struct {
		key    string
		maxLen int
		dst    *string
	}{
		{keyDisplayName, maxDisplayNameLength, &id.DisplayName},
		{keyDescription, maxDescriptionLength, &id.Description},
		{keyVendor, maxVendorLength, &id.Vendor},
	} {
		v, err := optionalString(provider, f.key)
		if err != nil {
			return Identity{}, err
		}
		if n := utf8.RuneCountInString(v); n > f.maxLen {
			return Identity{}, fmt.Errorf("%s is %d characters long; the Provider accepts at most %d", f.key, n, f.maxLen)
		}
		*f.dst = v
	}

	icon, err := optionalString(provider, "icon")
	if err != nil {
		return Identity{}, err
	}
	if icon != "" {
		id.IconData, err = readIcon(defDir, icon)
		if err != nil {
			return Identity{}, err
		}
	}
	return id, nil
}

// optionalString returns provider[key], "" when it is absent, or an error
// when it is not a string.
func optionalString(provider map[string]any, key string) (string, error) {
	raw, ok := provider[key]
	if !ok || raw == nil {
		return "", nil
	}
	s, ok := raw.(string)
	if !ok {
		return "", fmt.Errorf("%s must be a string, got %T", key, raw)
	}
	return strings.TrimSpace(s), nil
}

// readIcon reads the icon at path, relative to defDir, and returns it as
// IconData. The icon must be a square PNG or WebP of at most
// common.IconDataMaxBytes; it is never resized or converted.
func readIcon(defDir, path string) (common.IconData, error) {
	if filepath.IsAbs(path) {
		return "", fmt.Errorf("icon %s: must be a path relative to the definition directory", path)
	}
	file := filepath.Join(defDir, path)
	data, err := os.ReadFile(file) //nolint:gosec // the icon the provider's own definition names
	if err != nil {
		return "", fmt.Errorf("icon %s: %w", file, err)
	}

	icon, err := common.IconDataFromImage(data)
	switch {
	case errors.Is(err, common.ErrIconFormat):
		return "", fmt.Errorf("icon %s: %w; convert it to PNG or WebP (SVG is not accepted)", file, err)
	case errors.Is(err, common.ErrIconTooLarge):
		return "", fmt.Errorf("icon %s: %w (it is %d bytes); shrink it, as generate does not resize icons", file, err, len(data))
	case err != nil:
		return "", fmt.Errorf("icon %s: %w", file, err)
	}

	decodeConfig := png.DecodeConfig
	if strings.HasPrefix(string(icon), common.IconDataWebPPrefix) {
		decodeConfig = webp.DecodeConfig
	}
	cfg, err := decodeConfig(bytes.NewReader(data))
	if err != nil {
		return "", fmt.Errorf("icon %s: reading its dimensions: %w", file, err)
	}
	if cfg.Width != cfg.Height {
		return "", fmt.Errorf("icon %s: it is %dx%d pixels, but must be square", file, cfg.Width, cfg.Height)
	}
	return icon, nil
}

// buildIdentitySpec adds the set identity fields to spec.
func buildIdentitySpec(spec map[string]any, id Identity) {
	for key, v := range map[string]string{
		keyDisplayName: id.DisplayName,
		keyDescription: id.Description,
		keyVendor:      id.Vendor,
		"iconData":     string(id.IconData),
	} {
		if v != "" {
			spec[key] = v
		}
	}
}
