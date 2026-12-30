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

package assess

import (
	"fmt"
	"io"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/inventory"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/names"
)

// namesOf returns what of the table of names the installation inv has.
func namesOf(inv *inventory.Inventory) names.Installation {
	in := names.Installation{Namespace: inv.Namespace, DBNamespaces: inv.DBNamespaces}
	if inv.Release != nil {
		in.Release = inv.Release.Name
	}
	if p := inv.Platform; p != nil {
		in.ServerService, in.ServerTLSSecret = p.ServerService, p.ServerTLSSecret
		in.Secrets, in.ConfigMaps = p.Secrets, p.ConfigMaps
		in.InitialAdminPassword = p.InitialAdminPassword
	}
	for _, e := range inv.EnginesInUse() {
		in.Engines = append(in.Engines, string(e))
	}
	splitHorizon := false
	for _, d := range inv.Databases {
		in.Databases = append(in.Databases, names.Database{Namespace: d.Namespace, Name: d.Name, Engine: string(d.Engine)})
		splitHorizon = splitHorizon || d.SplitHorizonDNSConfigName != ""
	}
	for id, has := range map[names.ID]bool{
		names.DatabaseCluster:  len(inv.Databases) > 0,
		names.Backup:           len(inv.Backups) > 0,
		names.Restore:          len(inv.Restores) > 0,
		names.BackupStorage:    len(inv.BackupStorages) > 0,
		names.MonitoringConfig: len(inv.MonitoringConfigs) > 0,
		names.DataImportJob:    len(inv.DataImports) > 0,
		names.SplitHorizonDNS:  splitHorizon,
	} {
		if has {
			in.Kinds = append(in.Kinds, id)
		}
	}
	return in
}

// writeNames writes the names that change, and those that stay.
func (a *Assessment) writeNames(w io.Writer) error {
	if len(a.Names) == 0 {
		return nil
	}
	fmt.Fprintln(w, "\nNames that change, and those a migrated install keeps:")
	return names.WriteText(w, a.Names)
}
