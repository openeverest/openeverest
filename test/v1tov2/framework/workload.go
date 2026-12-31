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
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// Workload writes and reads rows of a database through its client
// endpoint, the Service of its proxy, with the credentials of its users
// Secret: what an application of the v1 user does.
//
// The engine's client runs in a client pod of the suite in the database's
// namespace (EnsureClients), with the image of the database's engine
// container, so the suite needs no client image, and a phase that rolls
// the database's pods doesn't take the client down with them.
type Workload struct {
	Cluster *Cluster
}

// queryTimeout bounds a statement, so that a hung client shows as an error
// rather than as a writer that stopped writing.
const queryTimeout = 20 * time.Second

// ErrTransport marks a failure to reach the client pod, through the
// Kubernetes API, as opposed to a failure of the database.
var ErrTransport = errors.New("could not run the client")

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

// Append records sequence number seq of a writer's token. It is
// idempotent, so that a write retried after a transport error that did
// reach the database doesn't fail.
func (w *Workload) Append(ctx context.Context, d *Database, token string, seq int) error {
	var stmt string
	switch d.Engine {
	case PXC:
		stmt = fmt.Sprintf("CREATE DATABASE IF NOT EXISTS e2e; "+
			"CREATE TABLE IF NOT EXISTS e2e.w (tok VARCHAR(64), seq INT, PRIMARY KEY (tok, seq)); "+
			"INSERT IGNORE INTO e2e.w VALUES ('%s', %d);", token, seq,
		)
	case PSMDB:
		stmt = fmt.Sprintf(`db.getSiblingDB("e2e").w.updateOne({_id: "%s:%d"}, {$set: {tok: %q, seq: %d}}, {upsert: true})`,
			token, seq, token, seq,
		)
	case PostgreSQL:
		stmt = fmt.Sprintf("CREATE TABLE IF NOT EXISTS e2e_w (tok text, seq int, PRIMARY KEY (tok, seq)); "+
			"INSERT INTO e2e_w VALUES ('%s', %d) ON CONFLICT DO NOTHING;", token, seq,
		)
	}
	_, err := w.query(ctx, d, stmt)
	return err
}

// Sequence returns every sequence number of token the database holds, in
// one query.
func (w *Workload) Sequence(ctx context.Context, d *Database, token string) (map[int]bool, error) {
	var stmt string
	switch d.Engine {
	case PXC:
		stmt = fmt.Sprintf("SELECT seq FROM e2e.w WHERE tok = '%s'", token)
	case PSMDB:
		stmt = fmt.Sprintf(`db.getSiblingDB("e2e").w.find({tok: %q}, {seq: 1, _id: 0}).toArray().forEach(d => print(d.seq))`, token)
	case PostgreSQL:
		stmt = fmt.Sprintf("SELECT seq FROM e2e_w WHERE tok = '%s'", token)
	}
	out, err := w.query(ctx, d, stmt)
	if err != nil {
		return nil, err
	}
	seqs := make(map[int]bool)
	for line := range strings.FieldsSeq(out) {
		n, err := strconv.Atoi(line)
		if err != nil {
			return nil, fmt.Errorf("read the writes of %s: unexpected %q", d.Key(), line)
		}
		seqs[n] = true
	}
	return seqs, nil
}

// WriteMarker records marker seq, which tells where a restore stopped. Its
// PostgreSQL table names its schema, so that the markers don't depend on
// which schema the user writes to by default.
func (w *Workload) WriteMarker(ctx context.Context, d *Database, seq int) error {
	var stmt string
	switch d.Engine {
	case PXC:
		stmt = fmt.Sprintf("CREATE DATABASE IF NOT EXISTS e2e; "+
			"CREATE TABLE IF NOT EXISTS e2e.markers (seq INT PRIMARY KEY); INSERT IGNORE INTO e2e.markers VALUES (%d);", seq,
		)
	case PSMDB:
		stmt = fmt.Sprintf(`db.getSiblingDB("e2e").markers.updateOne({_id: %d}, {$set: {seq: %d}}, {upsert: true})`, seq, seq)
	case PostgreSQL:
		stmt = fmt.Sprintf("CREATE TABLE IF NOT EXISTS public.e2e_markers (seq int PRIMARY KEY); "+
			"INSERT INTO public.e2e_markers VALUES (%d) ON CONFLICT DO NOTHING;", seq,
		)
	}
	_, err := w.query(ctx, d, stmt)
	return err
}

// Markers returns the markers the database holds.
func (w *Workload) Markers(ctx context.Context, d *Database) (map[int]bool, error) {
	var stmt string
	switch d.Engine {
	case PXC:
		stmt = "SELECT seq FROM e2e.markers"
	case PSMDB:
		stmt = `db.getSiblingDB("e2e").markers.find().toArray().forEach(d => print(d.seq))`
	case PostgreSQL:
		stmt = "SELECT seq FROM public.e2e_markers"
	}
	out, err := w.query(ctx, d, stmt)
	if err != nil {
		return nil, err
	}
	seqs := make(map[int]bool)
	for line := range strings.FieldsSeq(out) {
		n, err := strconv.Atoi(line)
		if err != nil {
			return nil, fmt.Errorf("read the markers of %s: unexpected %q", d.Key(), line)
		}
		seqs[n] = true
	}
	return seqs, nil
}

// DeleteWrites deletes rows of token, as a phase that lost acknowledged
// writes would: the suite's own tests use it to check that VerifyWrites
// catches such a loss.
func (w *Workload) DeleteWrites(ctx context.Context, d *Database, token string, seqs ...int) error {
	list := make([]string, 0, len(seqs))
	ids := make([]string, 0, len(seqs))
	for _, n := range seqs {
		list = append(list, strconv.Itoa(n))
		ids = append(ids, strconv.Quote(fmt.Sprintf("%s:%d", token, n)))
	}
	var stmt string
	switch d.Engine {
	case PXC:
		stmt = fmt.Sprintf("DELETE FROM e2e.w WHERE tok = '%s' AND seq IN (%s)", token, strings.Join(list, ","))
	case PSMDB:
		stmt = fmt.Sprintf(`db.getSiblingDB("e2e").w.deleteMany({_id: {$in: [%s]}})`, strings.Join(ids, ","))
	case PostgreSQL:
		stmt = fmt.Sprintf("DELETE FROM e2e_w WHERE tok = '%s' AND seq IN (%s)", token, strings.Join(list, ","))
	}
	_, err := w.query(ctx, d, stmt)
	return err
}

// Endpoint returns the host of the database's client endpoint: its proxy,
// unless setup found the proxy turning the client away.
func Endpoint(d *Database) string {
	var svc string
	switch {
	case d.bypass != "":
		svc = d.bypass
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

// Credentials returns the database's users Secret: the one its cluster
// reads.
func (w *Workload) Credentials(ctx context.Context, d *Database) (map[string][]byte, error) {
	name, err := d.ReadUsersSecret(ctx, w.Cluster.Client)
	if err != nil {
		return nil, err
	}
	s := &corev1.Secret{}
	if err := w.Cluster.Client.Get(ctx, client.ObjectKey{Namespace: d.Namespace, Name: name}, s); err != nil {
		return nil, fmt.Errorf("get the users Secret %s of %s: %w", name, d.Key(), err)
	}
	return s.Data, nil
}

// clientPod names the suite's client pod of an engine in a namespace.
func clientPod(e Engine) string {
	return "e2e-client-" + string(e)
}

// clientContainer is the container of the client pod.
const clientContainer = "client"

// EnsureClients creates, for each database's engine and namespace, the
// suite's client pod, and waits until it runs. It runs the image of the
// database's engine container, on the same node, so that it pulls nothing.
func (w *Workload) EnsureClients(ctx context.Context, dbs []*Database) error {
	done := make(map[string]bool)
	for _, d := range dbs {
		key := d.Namespace + "/" + clientPod(d.Engine)
		if done[key] {
			continue
		}
		done[key] = true
		if err := w.ensureClient(ctx, d); err != nil {
			return err
		}
	}
	for _, d := range dbs {
		if err := w.checkProxy(ctx, d); err != nil {
			return err
		}
	}
	return nil
}

// proxyDenial is how ProxySQL turns away a user it doesn't know, or knows
// with another password.
const proxyDenial = "ProxySQL Error: Access denied"

// proxyGrace is how long checkProxy waits for ProxySQL to let root in.
const proxyGrace = 3 * time.Minute

// checkProxy checks that a PXC database's ProxySQL lets root in. v1's
// ProxySQL sometimes doesn't once its container restarted during setup
// (the operator syncs users into it, but root stays denied): a v1 fault,
// which users would hit too, but not the tool's. The workload then goes
// to the PXC Service for the run, and says so, rather than fail every
// lane that runs into it. A proxy that lets root in at setup and denies
// it later still fails the test.
func (w *Workload) checkProxy(ctx context.Context, d *Database) error {
	if d.Engine != PXC || d.Proxy != "proxysql" || d.bypass != "" {
		return nil
	}
	err := Eventually(ctx, proxyGrace, 5*time.Second, "ProxySQL of "+d.Key()+" to let root in", func() error {
		_, err := w.query(ctx, d, "SELECT 1")
		return err
	})
	switch {
	case err == nil:
		return nil
	case strings.Contains(err.Error(), proxyDenial):
		d.bypass = d.Name + "-pxc"
		Warnf("ProxySQL of %s denies root after %s, a v1 fault: the workload goes to the %s Service instead, "+
			"and no phase of this run tests the ProxySQL path", d.Key(), proxyGrace, d.bypass,
		)
		return nil
	default:
		return fmt.Errorf("check the ProxySQL of %s: %w", d.Key(), err)
	}
}

// ProxyDenied reports whether err is ProxySQL turning root away.
func ProxyDenied(err error) bool {
	return err != nil && strings.Contains(err.Error(), proxyDenial)
}

// BypassProxy makes the workload reach the PXC database d through its
// PXC Service rather than its ProxySQL, and returns what ProxySQL and PXC
// know of root, for the report of a ProxySQL that denies it: ProxySQL's
// configured and runtime root users, with the first characters of their
// password hashes, which name the hash's kind, and PXC's root accounts and
// their authentication plugins.
func (w *Workload) BypassProxy(ctx context.Context, d *Database) string {
	d.bypass = d.Name + "-pxc"
	var b strings.Builder
	proxy, err := w.Cluster.Exec(ctx, d.Namespace, d.Name+"-proxysql-0", "proxysql", "bash", "-c",
		`mysql -h127.0.0.1 -P6032 -u"$PROXY_ADMIN_USER" -p"$PROXY_ADMIN_PASSWORD" -N -e "`+
			`SELECT 'config', username, substr(password, 1, 7), active, frontend, default_hostgroup FROM mysql_users WHERE username = 'root'; `+
			`SELECT 'runtime', username, substr(password, 1, 7), active, frontend, default_hostgroup FROM runtime_mysql_users WHERE username = 'root'; `+
			`SELECT 'servers', hostgroup_id, hostname, status FROM runtime_mysql_servers" 2>&1`,
	)
	fmt.Fprintf(&b, "ProxySQL (err %v):\n%s\n", err, proxy)
	pxc, err := w.query(ctx, d, "SELECT user, host, plugin, password_last_changed FROM mysql.user WHERE user = 'root'")
	fmt.Fprintf(&b, "PXC (err %v):\n%s", err, pxc)
	return b.String()
}

func (w *Workload) ensureClient(ctx context.Context, d *Database) error {
	c := w.Cluster.Client
	pod := &corev1.Pod{}
	err := c.Get(ctx, client.ObjectKey{Namespace: d.Namespace, Name: clientPod(d.Engine)}, pod)
	if apierrors.IsNotFound(err) {
		image, node, err := w.engineImage(ctx, d)
		if err != nil {
			return err
		}
		pod = &corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{
				Namespace: d.Namespace,
				Name:      clientPod(d.Engine),
				Labels:    map[string]string{"app.kubernetes.io/name": "v1tov2-e2e-client"},
			},
			Spec: corev1.PodSpec{
				NodeName:                      node,
				TerminationGracePeriodSeconds: new(int64),
				Containers: []corev1.Container{{
					Name:    clientContainer,
					Image:   image,
					Command: []string{"sleep", "infinity"},
				}},
			},
		}
		Logf("creating the %s client pod in %s", d.Engine, d.Namespace)
		if err := c.Create(ctx, pod); err != nil {
			return fmt.Errorf("create the %s client pod in %s: %w", d.Engine, d.Namespace, err)
		}
	} else if err != nil {
		return fmt.Errorf("get the %s client pod in %s: %w", d.Engine, d.Namespace, err)
	}
	return Eventually(ctx, 5*time.Minute, 2*time.Second, "the "+string(d.Engine)+" client pod in "+d.Namespace, func() error {
		if err := c.Get(ctx, client.ObjectKeyFromObject(pod), pod); err != nil {
			return err
		}
		if pod.Status.Phase != corev1.PodRunning {
			return fmt.Errorf("it is %s", pod.Status.Phase)
		}
		return nil
	})
}

// engineImage returns the image of the database's engine container, and
// the node of the pod that runs it.
func (w *Workload) engineImage(ctx context.Context, d *Database) (string, string, error) {
	var pods corev1.PodList
	sel, container := client.MatchingLabels{"app.kubernetes.io/instance": d.Name}, ""
	switch d.Engine {
	case PXC:
		sel["app.kubernetes.io/component"], container = "pxc", "pxc"
	case PSMDB:
		container = "mongod"
	case PostgreSQL:
		sel = client.MatchingLabels{
			"postgres-operator.crunchydata.com/cluster": d.Name,
			"postgres-operator.crunchydata.com/data":    "postgres",
		}
		container = "database"
	}
	if err := w.Cluster.Client.List(ctx, &pods, client.InNamespace(d.Namespace), sel); err != nil {
		return "", "", fmt.Errorf("list the pods of %s: %w", d.Key(), err)
	}
	for _, p := range pods.Items {
		for _, ct := range p.Spec.Containers {
			if ct.Name == container {
				return ct.Image, p.Spec.NodeName, nil
			}
		}
	}
	return "", "", fmt.Errorf("%s has no pod with a %s container", d.Key(), container)
}

// query runs stmt with the engine's client, in the suite's client pod,
// connected to the database's client endpoint with the credentials of its
// users Secret. A failure to run the client at all wraps ErrTransport.
func (w *Workload) query(ctx context.Context, d *Database, stmt string) (string, error) {
	creds, err := w.Credentials(ctx, d)
	if err != nil {
		return "", fmt.Errorf("%w: %w", ErrTransport, err)
	}
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	host := Endpoint(d)
	var cmd []string
	switch d.Engine {
	case PXC:
		cmd = []string{
			"env", "MYSQL_PWD=" + string(creds["root"]),
			"mysql", "-h", host, "-P", "3306", "-uroot", "--connect-timeout=5", "-N", "-e", stmt,
		}
	case PSMDB:
		uri := "mongodb://" + host + "/?replicaSet=rs0&serverSelectionTimeoutMS=5000"
		if d.Sharded {
			uri = "mongodb://" + host + "/?serverSelectionTimeoutMS=5000"
		}
		cmd = []string{
			"mongosh", "--quiet", uri,
			"-u", string(creds["MONGODB_DATABASE_ADMIN_USER"]),
			"-p", string(creds["MONGODB_DATABASE_ADMIN_PASSWORD"]),
			"--authenticationDatabase", "admin", "--eval", stmt,
		}
	case PostgreSQL:
		cmd = []string{
			"env", "PGPASSWORD=" + string(creds["password"]), "PGCONNECT_TIMEOUT=5",
			"psql", "-h", host, "-U", string(creds["user"]), "-d", "postgres", "-v", "ON_ERROR_STOP=1", "-tAc", stmt,
		}
	default:
		return "", fmt.Errorf("unknown engine %s", d.Engine)
	}
	out, err := w.Cluster.Exec(ctx, d.Namespace, clientPod(d.Engine), clientContainer, cmd...)
	if err != nil && isTransport(err) {
		return out, fmt.Errorf("%w: %w", ErrTransport, err)
	}
	return out, err
}

// isTransport reports whether kubectl exec failed to reach the client pod,
// through the API server and the kubelet, rather than the client failing.
// A client that hangs until the query timeout counts against the database.
func isTransport(err error) bool {
	msg := err.Error()
	for _, s := range []string{
		"error dialing backend", "unable to upgrade connection", "container not found",
		"Error from server", "error sending request", "TLS handshake timeout",
	} {
		if strings.Contains(msg, s) {
			return true
		}
	}
	return false
}
