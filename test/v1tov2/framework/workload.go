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

package framework

import (
	"context"
	"fmt"
	"strings"

	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// Workload writes and reads rows of a database through its client
// endpoint, the Service of its proxy, with the credentials of its users
// Secret: what an application of the v1 user does. The engine's client runs
// in the database's own pod, so the suite needs no client image.
type Workload struct {
	Cluster *Cluster
}

// Write stores value under id, creating the table if needed.
func (w *Workload) Write(ctx context.Context, d *Database, id int, value string) error {
	var stmt string
	switch d.Engine {
	case PXC:
		stmt = fmt.Sprintf("CREATE DATABASE IF NOT EXISTS e2e; "+
			"CREATE TABLE IF NOT EXISTS e2e.t (id INT PRIMARY KEY, v VARCHAR(64)); "+
			"REPLACE INTO e2e.t VALUES (%d, '%s');", id, value,
		)
	case PSMDB:
		stmt = fmt.Sprintf(`db.getSiblingDB("e2e").t.updateOne({_id: %d}, {$set: {v: %q}}, {upsert: true})`, id, value)
	case PostgreSQL:
		stmt = fmt.Sprintf("CREATE TABLE IF NOT EXISTS e2e_t (id int PRIMARY KEY, v text); "+
			"INSERT INTO e2e_t VALUES (%d, '%s') ON CONFLICT (id) DO UPDATE SET v = EXCLUDED.v;", id, value,
		)
	}
	_, err := w.query(ctx, d, stmt)
	return err
}

// Read returns the value stored under id.
func (w *Workload) Read(ctx context.Context, d *Database, id int) (string, error) {
	var stmt string
	switch d.Engine {
	case PXC:
		stmt = fmt.Sprintf("SELECT v FROM e2e.t WHERE id = %d", id)
	case PSMDB:
		stmt = fmt.Sprintf(`print(db.getSiblingDB("e2e").t.findOne({_id: %d}).v)`, id)
	case PostgreSQL:
		stmt = fmt.Sprintf("SELECT v FROM e2e_t WHERE id = %d", id)
	}
	out, err := w.query(ctx, d, stmt)
	return strings.TrimSpace(out), err
}

// Endpoint returns the host of the database's client endpoint.
func Endpoint(d *Database) string {
	var svc string
	switch {
	case d.Engine == PXC:
		svc = d.Name + "-" + d.Proxy
	case d.Engine == PSMDB && d.Sharded:
		svc = d.Name + "-mongos"
	case d.Engine == PSMDB:
		svc = d.Name + "-rs0"
	default:
		svc = d.Name + "-pgbouncer"
	}
	return svc + "." + d.Namespace + ".svc.cluster.local"
}

// Credentials returns the database's users Secret.
func (w *Workload) Credentials(ctx context.Context, d *Database) (map[string][]byte, error) {
	s := &corev1.Secret{}
	if err := w.Cluster.Client.Get(ctx, client.ObjectKey{Namespace: d.Namespace, Name: d.UsersSecret()}, s); err != nil {
		return nil, fmt.Errorf("get the users Secret of %s: %w", d.Key(), err)
	}
	return s.Data, nil
}

// query runs stmt with the engine's client, in a pod of the database,
// connected to its client endpoint with the credentials of its users
// Secret.
func (w *Workload) query(ctx context.Context, d *Database, stmt string) (string, error) {
	creds, err := w.Credentials(ctx, d)
	if err != nil {
		return "", err
	}
	host := Endpoint(d)
	switch d.Engine {
	case PXC:
		return w.Cluster.Exec(ctx, d.Namespace, d.Name+"-pxc-0", "pxc",
			"env", "MYSQL_PWD="+string(creds["root"]),
			"mysql", "-h", host, "-P", "3306", "-uroot", "-N", "-e", stmt,
		)
	case PSMDB:
		pod, uri := d.Name+"-rs0-0", "mongodb://"+host+"/?replicaSet=rs0"
		if d.Sharded {
			uri = "mongodb://" + host + "/"
		}
		return w.Cluster.Exec(ctx, d.Namespace, pod, "mongod",
			"mongosh", "--quiet", uri,
			"-u", string(creds["MONGODB_DATABASE_ADMIN_USER"]),
			"-p", string(creds["MONGODB_DATABASE_ADMIN_PASSWORD"]),
			"--authenticationDatabase", "admin", "--eval", stmt,
		)
	case PostgreSQL:
		pod, err := w.Cluster.Kubectl(ctx, "-n", d.Namespace, "get", "pod",
			"-l", "postgres-operator.crunchydata.com/cluster="+d.Name+",postgres-operator.crunchydata.com/data=postgres",
			"-o", "jsonpath={.items[0].metadata.name}",
		)
		if err != nil {
			return "", err
		}
		return w.Cluster.Exec(ctx, d.Namespace, strings.TrimSpace(pod), "database",
			"env", "PGPASSWORD="+string(creds["password"]), "PGCONNECT_TIMEOUT=10",
			"psql", "-h", host, "-U", string(creds["user"]), "-d", "postgres", "-tAc", stmt,
		)
	}
	return "", fmt.Errorf("unknown engine %s", d.Engine)
}
