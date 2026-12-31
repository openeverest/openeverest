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

package instance

import (
	"fmt"
	"math"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// object returns the map at path, nil when it is unset or not a map.
func object(m map[string]any, path ...string) map[string]any {
	v, _, _ := unstructured.NestedMap(m, path...)
	return v
}

// str returns the string at path, "" when it is unset or not a string.
func str(m map[string]any, path ...string) string {
	v, _, _ := unstructured.NestedString(m, path...)
	return v
}

// boolean returns the bool at path, false when it is unset or not a bool.
func boolean(m map[string]any, path ...string) bool {
	v, _, _ := unstructured.NestedBool(m, path...)
	return v
}

// list returns the list at path, nil when it is unset or not a list.
func list(m map[string]any, path ...string) []any {
	v, _, _ := unstructured.NestedSlice(m, path...)
	return v
}

// firstString returns the first of keys of m set to a string.
func firstString(m map[string]any, keys ...string) string {
	for _, key := range keys {
		if s := str(m, key); s != "" {
			return s
		}
	}
	return ""
}

// int32At returns the integer at key. The API decodes integers as int64 and
// a YAML or JSON file as float64.
func int32At(m map[string]any, key string) (int32, bool, error) {
	v, ok := m[key]
	if !ok || v == nil {
		return 0, false, nil
	}
	var n int64
	switch x := v.(type) {
	case int64:
		n = x
	case int32:
		n = int64(x)
	case int:
		n = int64(x)
	case float64:
		if x != math.Trunc(x) {
			return 0, false, fmt.Errorf("%v is not an integer", x)
		}
		n = int64(x)
	default:
		return 0, false, fmt.Errorf("%v is not an integer", v)
	}
	if n < math.MinInt32 || n > math.MaxInt32 {
		return 0, false, fmt.Errorf("%d is out of range", n)
	}
	return int32(n), true, nil
}

// stringMap returns the map of strings at key, nil when it is unset.
func stringMap(m map[string]any, key string) (map[string]string, error) {
	v, _, err := unstructured.NestedStringMap(m, key)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", key, err)
	}
	return v, nil
}

// stringSlice returns the list of strings at key, nil when it is unset.
func stringSlice(m map[string]any, key string) ([]string, error) {
	v, _, err := unstructured.NestedStringSlice(m, key)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", key, err)
	}
	return v, nil
}
