// everest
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

package tokenregistry

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/BurntSushi/toml"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"sigs.k8s.io/yaml"
)

// scannerRulesDir holds the published secret scanner rules for OpenEverest tokens.
const scannerRulesDir = "../../docs/security/secret-scanning"

// scannerRule is a compiled rule of a secret scanner, with the capture group
// that holds the secret.
type scannerRule struct {
	name        string
	keywords    []string
	re          *regexp.Regexp
	secretGroup int
}

func loadGitleaksRules(t *testing.T) map[Type]scannerRule {
	t.Helper()
	var cfg struct {
		Rules []struct {
			ID          string   `toml:"id"`
			Regex       string   `toml:"regex"`
			SecretGroup int      `toml:"secretGroup"`
			Keywords    []string `toml:"keywords"`
		} `toml:"rules"`
	}
	_, err := toml.DecodeFile(filepath.Join(scannerRulesDir, "gitleaks.toml"), &cfg)
	require.NoError(t, err)

	byID := map[string]Type{
		"openeverest-personal-access-token": TypePAT,
		"openeverest-refresh-token":         TypeRefresh,
	}
	rules := make(map[Type]scannerRule, len(cfg.Rules))
	for _, r := range cfg.Rules {
		typ, ok := byID[r.ID]
		require.True(t, ok, "unexpected gitleaks rule %q", r.ID)
		rules[typ] = scannerRule{name: r.ID, keywords: r.Keywords, re: regexp.MustCompile(r.Regex), secretGroup: r.SecretGroup}
	}
	require.Len(t, rules, len(byID))
	return rules
}

func loadTrufflehogDetectors(t *testing.T) map[Type]scannerRule {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(scannerRulesDir, "trufflehog.yaml"))
	require.NoError(t, err)
	var cfg struct {
		Detectors []struct {
			Name     string            `json:"name"`
			Keywords []string          `json:"keywords"`
			Regex    map[string]string `json:"regex"`
		} `json:"detectors"`
	}
	require.NoError(t, yaml.UnmarshalStrict(raw, &cfg))

	byName := map[string]Type{
		"OpenEverestPersonalAccessToken": TypePAT,
		"OpenEverestRefreshToken":        TypeRefresh,
	}
	rules := make(map[Type]scannerRule, len(cfg.Detectors))
	for _, d := range cfg.Detectors {
		typ, ok := byName[d.Name]
		require.True(t, ok, "unexpected TruffleHog detector %q", d.Name)
		require.Len(t, d.Regex, 1, "detector %q", d.Name)
		// TruffleHog reports the first capture group of a custom detector's regex.
		rules[typ] = scannerRule{name: d.Name, keywords: d.Keywords, re: regexp.MustCompile(d.Regex["token"]), secretGroup: 1}
	}
	require.Len(t, rules, len(byName))
	return rules
}

// findSecrets returns the secrets a rule reports in text, as a scanner does:
// only when one of the rule's keywords occurs in it.
func (r scannerRule) findSecrets(text string) []string {
	hasKeyword := false
	for _, k := range r.keywords {
		if strings.Contains(strings.ToLower(text), strings.ToLower(k)) {
			hasKeyword = true
		}
	}
	if !hasKeyword {
		return nil
	}
	var secrets []string
	for _, m := range r.re.FindAllStringSubmatch(text, -1) {
		secrets = append(secrets, m[r.secretGroup])
	}
	return secrets
}

func TestScannerRules(t *testing.T) {
	t.Parallel()

	scanners := map[string]map[Type]scannerRule{
		"gitleaks":   loadGitleaksRules(t),
		"trufflehog": loadTrufflehogDetectors(t),
	}
	types := []Type{TypePAT, TypeRefresh}

	// The contexts a token is found in, around the token (%s).
	contexts := []string{
		"%s",
		"token: %s\n",
		`OPENEVEREST_TOKEN="%s"`,
		"Authorization: Bearer %s\r\n",
		`{"refreshToken":"%s","user":"admin"}`,
		"curl -H 'Authorization: Bearer %s' https://openeverest.example.com/v1/namespaces",
	}

	for scanner, rules := range scanners {
		t.Run(scanner, func(t *testing.T) {
			t.Parallel()

			t.Run("matches generated tokens", func(t *testing.T) {
				t.Parallel()
				for _, typ := range types {
					for range 50 {
						token, _, _, err := newPlaintext(typ)
						require.NoError(t, err)
						for _, c := range contexts {
							text := strings.ReplaceAll(c, "%s", token)
							for _, other := range types {
								got := rules[other].findSecrets(text)
								if other == typ {
									assert.Equal(t, []string{token}, got, "rule %s, text %q", rules[other].name, text)
								} else {
									assert.Empty(t, got, "rule %s, text %q", rules[other].name, text)
								}
							}
						}
					}
				}
			})

			t.Run("rejects near misses", func(t *testing.T) {
				t.Parallel()
				for _, typ := range types {
					token, _, body, err := newPlaintext(typ)
					require.NoError(t, err)
					prefix, err := typ.prefix()
					require.NoError(t, err)
					tail := token[len(prefix):]

					nearMisses := map[string]string{
						"old everest_ prefix":     strings.TrimPrefix(token, "open"),
						"uppercase prefix":        strings.ToUpper(prefix) + tail,
						"other prefix":            "openeverest_xyz_" + tail,
						"no separator after id":   prefix + strings.Replace(tail, "_", "", 1),
						"uppercase id":            prefix + strings.ToUpper(body[:idLength]) + tail[idLength:],
						"short id":                prefix + tail[1:],
						"one character short":     token[:len(token)-1],
						"one character too long":  token + "a",
						"no checksum":             prefix + body,
						"non-base62 secret":       prefix + tail[:idLength+1] + "-" + tail[idLength+2:],
						"glued to a word":         "x" + token,
						"inside a longer word":    "x" + token + "x",
						"prefix without the rest": prefix,
					}
					for name, text := range nearMisses {
						for _, rule := range rules {
							assert.Empty(t, rule.findSecrets(text), "%s: rule %s, text %q", name, rule.name, text)
						}
					}
				}
			})
		})
	}
}

// TestReadmeChecksumExample checks the token built by the README's Python
// snippet (zlib.crc32), so the documented algorithm and the server agree.
func TestReadmeChecksumExample(t *testing.T) {
	t.Parallel()

	const token = "openeverest_pat_0123456789abcdef0123456789abcdef_aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa1SLwbI"
	typ, id, body, err := parsePlaintext(token)
	require.NoError(t, err)
	assert.Equal(t, TypePAT, typ)
	assert.Equal(t, "0123456789abcdef0123456789abcdef", id)
	assert.Equal(t, id+"_"+strings.Repeat("a", secretLength), body)
}
