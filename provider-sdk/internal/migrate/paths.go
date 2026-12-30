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

import "strings"

// The modules a provider required before OpenEverest split its repository
// into modules, which the migration removes.
const (
	// OldCoreModule is OpenEverest core, which carried the API types, the
	// contract, provider-runtime and the storage classes up to
	// v2.0.0-alpha.2.
	OldCoreModule = "github.com/openeverest/openeverest/v2"
	// OldSDKModule is provider-sdk before it moved into the OpenEverest
	// repository, whose root package was the command.
	OldSDKModule = "github.com/openeverest/provider-sdk"
)

// The modules a provider requires instead.
const (
	repo = "github.com/openeverest/openeverest"

	// APIModule holds the CRD Go types, the contract and the CRDs.
	APIModule = repo + "/api/v2"
	// RuntimeModule is provider-runtime.
	RuntimeModule = repo + "/provider-runtime/v2"
	// StorageClassesModule holds the BackupStorageClass decoders.
	StorageClassesModule = repo + "/backupstorageclasses/v2"
	// ClientModule is the generated Go client of the HTTP API.
	ClientModule = repo + "/client/v2"
	// SDKModule is provider-sdk.
	SDKModule = repo + "/provider-sdk/v2"
)

// newModules are the modules a provider may require after the migration,
// with the directory of each in the OpenEverest repository.
var newModules = []struct{ path, dir string }{
	{APIModule, "api"},
	{RuntimeModule, "provider-runtime"},
	{StorageClassesModule, "backupstorageclasses"},
	{ClientModule, "client"},
	{SDKModule, "provider-sdk"},
}

// move is a tree of packages that moved: oldPrefix and every package
// below it are now below newPrefix, in module.
type move struct {
	oldPrefix, newPrefix, module string
}

var moves = []move{
	{OldCoreModule + "/api", APIModule, APIModule},
	{OldCoreModule + "/contract", APIModule + "/contract", APIModule},
	{OldCoreModule + "/client", ClientModule, ClientModule},
	{OldCoreModule + "/provider-runtime", RuntimeModule, RuntimeModule},
	{OldCoreModule + "/backupstorageclasses", StorageClassesModule, StorageClassesModule},
}

// The API groups, whose packages went from v1alpha1 to v1 in place before
// 2.0.0, and changed name with their path.
var apiGroups = []string{"backup", "common", "core", "extensions", "monitoring"}

const (
	oldAPIVersion = "v1alpha1"
	newAPIVersion = "v1"
)

// The package of the generated CRDs, which changed name as well as path.
const (
	oldCRDsPackage = OldCoreModule + "/config/crd/bases"
	oldCRDsName    = "bases"
	newCRDsPackage = APIModule + "/crds"
)

// The core package of shared constants, of which two labels moved to the
// contract and the rest is internal to core now.
const (
	oldCommonPackage = OldCoreModule + "/pkg/common"
	oldCommonName    = "common"
	contractPackage  = APIModule + "/contract"
	contractName     = "contract"
)

// movedLabels maps the constants of oldCommonPackage that moved to the
// contract package to their new names.
var movedLabels = map[string]string{
	"OpenEverestDefinitionLabel": "DefinitionLabel",
	"BackupImportNameLabel":      "BackupImportNameLabel",
}

// The provider-runtime package whose removed helpers the migration replaces.
const controllerPackage = RuntimeModule + "/controller"

// tools maps the commands a go.mod could run as a tool to where they are now.
var tools = map[string]string{
	OldSDKModule: SDKModule + "/cmd/provider-sdk",
	OldCoreModule + "/pkg/classgen/cmd/classgen": SDKModule + "/cmd/classgen",
	// The command of classgen before it moved to cmd/classgen, which an
	// integration ran with go run.
	OldCoreModule + "/pkg/classgen/cmd": SDKModule + "/cmd/classgen",
}

// within reports whether pkg is prefix or a package below it.
func within(pkg, prefix string) bool {
	return pkg == prefix || strings.HasPrefix(pkg, prefix+"/")
}

// isOld reports whether pkg is in one of the modules the migration removes.
// provider-sdk-foo is not provider-sdk.
func isOld(pkg string) bool {
	return within(pkg, OldCoreModule) || within(pkg, OldSDKModule)
}

// newPath returns the import path of the package that was pkg, the module
// that holds it and the name of the package before it moved, when that name
// changed. ok is false when pkg did not move to a module a provider can
// import.
func newPath(pkg string) (path, module, oldName string, ok bool) {
	if pkg == oldCRDsPackage {
		return newCRDsPackage, APIModule, oldCRDsName, true
	}
	for _, m := range moves {
		if !within(pkg, m.oldPrefix) {
			continue
		}
		path := m.newPrefix + strings.TrimPrefix(pkg, m.oldPrefix)
		for _, g := range apiGroups {
			if path == APIModule+"/"+g+"/"+oldAPIVersion {
				return APIModule + "/" + g + "/" + newAPIVersion, m.module, oldAPIVersion, true
			}
		}
		return path, m.module, "", true
	}
	return "", "", "", false
}

// moduleOf returns the new module that holds the package pkg, if any.
func moduleOf(pkg string) (string, bool) {
	for _, m := range newModules {
		if within(pkg, m.path) {
			return m.path, true
		}
	}
	return "", false
}

// defaultName returns the name a package with the import path pkg
// usually has: its last element, or the one before a major version suffix.
func defaultName(pkg string) string {
	elems := strings.Split(pkg, "/")
	name := elems[len(elems)-1]
	if len(elems) > 1 && len(name) > 1 && name[0] == 'v' && strings.Trim(name[1:], "0123456789") == "" {
		name = elems[len(elems)-2]
	}
	return name
}

// isNewModule reports whether path is one of the new modules.
func isNewModule(path string) bool {
	for _, m := range newModules {
		if m.path == path {
			return true
		}
	}
	return false
}
