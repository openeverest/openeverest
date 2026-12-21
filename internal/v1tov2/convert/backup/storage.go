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

package backup

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/util/validation/field"

	backupv1alpha1 "github.com/openeverest/openeverest/v2/api/backup/v1alpha1"
	common "github.com/openeverest/openeverest/v2/api/common/v1alpha1"
	s3class "github.com/openeverest/openeverest/v2/backupstorageclasses/s3"
	backupcontroller "github.com/openeverest/openeverest/v2/internal/controller/backup"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/inventory"
	pkgcommon "github.com/openeverest/openeverest/v2/pkg/common"
)

const (
	// v1StorageTypeS3 and v1StorageTypeAzure are the spec.type of a v1
	// BackupStorage.
	v1StorageTypeS3    = "s3"
	v1StorageTypeAzure = "azure"
	// defaultRegion is the region of a v1 storage that names none, as the
	// AWS SDKs and MinIO assume.
	defaultRegion = "us-east-1"

	// The metadata that shows what applies an object from manifests.
	lastAppliedAnnotation = "kubectl.kubernetes.io/last-applied-configuration"
	argoCDPrefix          = "argocd.argoproj.io/"
	helmReleaseAnnotation = "meta.helm.sh/release-name"
	managedByLabel        = "app.kubernetes.io/managed-by"
	instanceLabel         = "app.kubernetes.io/instance"
)

// fluxPrefixes are the prefixes of the labels Flux's controllers set on
// what they apply.
//
//nolint:gochecknoglobals // immutable lookup table
var fluxPrefixes = []string{"kustomize.toolkit.fluxcd.io/", "helm.toolkit.fluxcd.io/"}

// V1BackupStorageGVK returns the kind of v1's BackupStorage.
func V1BackupStorageGVK() schema.GroupVersionKind {
	return schema.GroupVersionKind{Group: "everest.percona.com", Version: "v1alpha1", Kind: "BackupStorage"}
}

// StoragesResult is what ConvertStorages makes of v1's BackupStorages.
type StoragesResult struct {
	// Storages are the v2 BackupStorages, sorted by namespace and name. Each
	// has the namespace and name of the v1 BackupStorage it comes from.
	Storages []backupv1alpha1.BackupStorage `json:"storages"`
	// Secrets are the changes the credentials Secrets of the storages need,
	// sorted by namespace and name.
	Secrets []SecretChange `json:"secrets"`
	// Dropped are the v1 settings v2 won't keep.
	Dropped []Note `json:"dropped,omitempty"`
	// Changed are the values the conversion changed.
	Changed []Note `json:"changed,omitempty"`
}

// SecretChange is what a credentials Secret of v1 needs before v2 can use
// it. It describes the change: the Secret's data stays as it is, and is
// neither read nor copied.
//
// The Secret is the one copy of the storage's keys, and the user may no
// longer have them, so the changes must be made in this order:
//
//  1. Scale v1's operator to 0 replicas. It makes a BackupStorage the
//     controller of any credentials Secret nothing controls, so while it
//     runs it puts back the owner reference step 2 removes.
//  2. Remove the owner references in RemoveOwnerReferences, and only
//     those: the controller reference whose UID matches.
//  3. Set Labels.
//  4. Create the v2 BackupStorage that references the Secret.
//  5. Later, once nothing of v1 needs them, remove v1's
//     everest.percona.com/in-use-protection finalizer from v1's
//     BackupStorages and delete them.
//
// The garbage collector deletes a Secret as soon as the v1 BackupStorage
// that controls it is deleted, which deleting v1's BackupStorage CRD does
// too, and the secret-in-use admission policy, which exempts the garbage
// collector, doesn't stop it: the v2 BackupStorage would lose its
// credentials, and every backup with them. While the reference is there,
// v2's API also refuses to rotate the Secret.
type SecretChange struct {
	Namespace string `json:"namespace"`
	Name      string `json:"name"`
	// Labels are the labels to set: those spec 020 gives a credentials
	// Secret of the s3 class's AccessKey mode, and openeverest.io/managed
	// when v1's API created the Secret, so v2's API may rotate it.
	Labels map[string]string `json:"labels"`
	// RemoveOwnerReferences are owner references to remove from the Secret,
	// matched by UID, if it has them: v1's operator makes a BackupStorage
	// the controller of its credentials Secret when nothing else controls
	// it. Remove them before v1's BackupStorages are deleted, or the garbage
	// collector deletes the Secret with them, and only after v1's operator
	// is stopped, or it adds them back. v2 puts no owner reference on a
	// credentials Secret.
	RemoveOwnerReferences []metav1.OwnerReference `json:"removeOwnerReferences,omitempty"`
	// Storages are the names of the v2 BackupStorages that reference the
	// Secret, sorted.
	Storages []string `json:"storages"`
}

// v1BackupStorage is the part of v1's BackupStorage the conversion reads.
type v1BackupStorage struct {
	Spec struct {
		Type                  string   `json:"type"`
		Bucket                string   `json:"bucket"`
		Region                string   `json:"region"`
		EndpointURL           string   `json:"endpointURL"` //nolint:tagliatelle // v1's field name
		VerifyTLS             *bool    `json:"verifyTLS"`   //nolint:tagliatelle // v1's field name
		ForcePathStyle        *bool    `json:"forcePathStyle"`
		Description           string   `json:"description"`
		CredentialsSecretName string   `json:"credentialsSecretName"`
		AllowedNamespaces     []string `json:"allowedNamespaces"`
	} `json:"spec"`
}

// ConvertStorages converts v1's BackupStorages, of any namespace, to v2
// BackupStorages of the s3 class core ships, in the same namespace and with
// the same name, and describes the changes their credentials Secrets need.
// secrets are the metadata of those Secrets, as read from the cluster, if
// the caller has them: a Secret named after its storage gets the
// openeverest.io/managed label unless its metadata shows that kubectl
// apply, a GitOps tool or Helm manages it.
//
// An Azure storage is an error: v2 has no Azure class. Callers leave out the
// Azure storages no database writes to, which aren't carried over. A
// storage v2 would not accept is an error too. The errors of every storage
// are returned together.
func ConvertStorages(objs []*unstructured.Unstructured, secrets []metav1.Object) (*StoragesResult, error) {
	sorted := slices.Clone(objs)
	slices.SortFunc(sorted, func(a, b *unstructured.Unstructured) int {
		return cmp.Or(cmp.Compare(a.GetNamespace(), b.GetNamespace()), cmp.Compare(a.GetName(), b.GetName()))
	})

	out := &StoragesResult{Storages: []backupv1alpha1.BackupStorage{}, Secrets: []SecretChange{}}
	n := &notes{}
	metas := make(map[string]metav1.Object, len(secrets))
	for _, m := range secrets {
		metas[m.GetNamespace()+"/"+m.GetName()] = m
	}
	changes := make(map[string]*SecretChange)
	var errs []error
	for _, obj := range sorted {
		bs, err := convertStorage(obj, n)
		if err != nil {
			errs = append(errs, fmt.Errorf("BackupStorage %s/%s: %w", obj.GetNamespace(), obj.GetName(), err))
			continue
		}
		out.Storages = append(out.Storages, *bs)
		addSecretChange(changes, metas, obj, bs, n)
	}
	for key, c := range changes {
		addV1Owners(c, metas[key])
	}
	if err := errors.Join(errs...); err != nil {
		return nil, err
	}

	for _, key := range slices.Sorted(maps.Keys(changes)) {
		out.Secrets = append(out.Secrets, *changes[key])
	}
	out.Dropped, out.Changed = n.dropped, n.changed
	return out, nil
}

// convertStorage converts one v1 BackupStorage and checks the result.
func convertStorage(obj *unstructured.Unstructured, n *notes) (*backupv1alpha1.BackupStorage, error) {
	if gvk := obj.GroupVersionKind(); gvk != V1BackupStorageGVK() {
		return nil, fmt.Errorf("not a v1 BackupStorage but %s", gvk)
	}
	var v1 v1BackupStorage
	if err := runtime.DefaultUnstructuredConverter.FromUnstructured(obj.UnstructuredContent(), &v1); err != nil {
		return nil, fmt.Errorf("decode: %w", err)
	}
	spec := v1.Spec
	switch spec.Type {
	case v1StorageTypeS3:
	case v1StorageTypeAzure:
		return nil, errors.New("v2 has no BackupStorageClass for Azure Blob Storage")
	default:
		return nil, fmt.Errorf("unknown storage type %q", spec.Type)
	}
	if spec.CredentialsSecretName == "" {
		return nil, errors.New("no spec.credentialsSecretName")
	}

	object := "BackupStorage " + obj.GetNamespace() + "/" + obj.GetName()
	location := storageLocation(spec.Bucket, object, n)
	params := storageParameters(spec.Region, spec.EndpointURL, pointerTrue(spec.ForcePathStyle), object, n)
	raw, err := json.Marshal(params)
	if err != nil {
		return nil, err
	}
	bs := &backupv1alpha1.BackupStorage{
		TypeMeta: metav1.TypeMeta{APIVersion: backupv1alpha1.GroupVersion.String(), Kind: "BackupStorage"},
		ObjectMeta: metav1.ObjectMeta{
			Namespace: obj.GetNamespace(),
			Name:      obj.GetName(),
		},
		Spec: backupv1alpha1.BackupStorageSpec{
			BackupStorageClassRef: common.ObjectRef{Name: s3class.ClassName},
			Location:              location,
			Parameters:            &runtime.RawExtension{Raw: raw},
			Authentication: common.Authentication{
				Mode:                 s3class.AuthModeAccessKey,
				CredentialsSecretRef: &common.SecretRef{Name: spec.CredentialsSecretName},
			},
			TLS: storageTLS(spec.VerifyTLS, params.EndpointURL, object, n),
		},
	}

	if spec.Description != "" {
		n.dropf(object, "spec.description", "v2 BackupStorages have no description: %q is not carried over", spec.Description)
	}
	if len(spec.AllowedNamespaces) > 0 {
		n.dropf(object, "spec.allowedNamespaces", "deprecated in v1 and ignored since; a v2 BackupStorage serves its own namespace only")
	}
	n.changef(object, "spec.credentialsSecretName",
		"the credentials Secret %s gets the labels of a v2 credentials Secret and loses its owner reference to the v1 BackupStorage, if it has one, so that removing v1 doesn't delete it",
		spec.CredentialsSecretName,
	)

	if err := checkStorage(bs); err != nil {
		return nil, err
	}
	return bs, nil
}

// storageLocation returns the location of a v1 bucket. A path after the
// bucket name, which only a BackupStorage applied without v1's API can
// have, becomes the prefix.
func storageLocation(bucket, object string, n *notes) backupv1alpha1.BackupStorageLocation {
	name, prefix, _ := strings.Cut(strings.Trim(bucket, "/"), "/")
	if prefix != "" {
		n.changef(object, "spec.bucket", "the bucket %q is the bucket %q with the prefix %q in v2", bucket, name, prefix)
	}
	return backupv1alpha1.BackupStorageLocation{
		ObjectStore: &backupv1alpha1.ObjectStoreLocation{Bucket: name, Prefix: prefix},
	}
}

// storageParameters returns the s3 class parameters of a v1 storage. v2
// needs a region and an endpoint, which v1 can leave out for Amazon S3, and
// knows which software serves the endpoint, which v1 doesn't ask.
func storageParameters(region, endpoint string, forcePathStyle bool, object string, n *notes) s3class.Parameters {
	params := s3class.Parameters{Region: region, EndpointURL: endpoint, ForcePathStyle: forcePathStyle}
	if params.Region == "" {
		params.Region = defaultRegion
		n.changef(object, "spec.region", "v1 sets no region; v2 needs one, and uses %s", defaultRegion)
	}
	if params.EndpointURL == "" {
		params.EndpointURL = awsEndpoint(params.Region)
		n.changef(object, "spec.endpointURL", "v1 sets no endpoint, which is Amazon S3; v2 needs one, and uses %s", params.EndpointURL)
		return params
	}

	host := inventory.EndpointHost(endpoint)
	switch {
	case strings.HasSuffix(host, ".amazonaws.com"), strings.HasSuffix(host, ".amazonaws.com.cn"):
	case host == inventory.GCSHost:
		params.Implementation = s3class.ImplementationGCS
		n.changef(object, "spec.endpointURL",
			"the endpoint is Google Cloud Storage, which v2 records as the implementation %s: some database engines can't write to it in v2",
			params.Implementation,
		)
	default:
		params.Implementation = s3class.ImplementationOther
		n.changef(object, "spec.endpointURL",
			"the endpoint isn't Amazon S3, so v2 records the implementation %s, an S3-compatible store; change it to minio or ceph if that is what serves %s",
			params.Implementation, endpoint,
		)
	}
	return params
}

// awsEndpoint returns the regional endpoint of Amazon S3 in region.
func awsEndpoint(region string) string {
	if strings.HasPrefix(region, "cn-") {
		return "https://s3." + region + ".amazonaws.com.cn"
	}
	return "https://s3." + region + ".amazonaws.com"
}

// storageTLS returns the spec.tls of a v1 storage: v1 verifies the server
// certificate unless verifyTLS is false. An http:// endpoint has no
// certificate, and v2 refuses tls on one.
func storageTLS(verifyTLS *bool, endpoint, object string, n *notes) *common.TLSConfig {
	if verifyTLS == nil || *verifyTLS {
		return nil
	}
	if strings.HasPrefix(strings.ToLower(endpoint), "http://") {
		n.dropf(object, "spec.verifyTLS", "the endpoint %s is plain HTTP, so there is no certificate to verify or skip", endpoint)
		return nil
	}
	return &common.TLSConfig{InsecureSkipVerify: true}
}

func pointerTrue(b *bool) bool {
	return b != nil && *b
}

// checkStorage checks bs the way v2 does: the BackupStorage CRD's schema
// and rules at admission, then the s3 class's parameters schema,
// validations and authentication modes, which make the storage Accepted.
// The credentials Secret isn't read: whether it has the keys the
// AccessKey mode needs is checked when the upgrade runs.
func checkStorage(bs *backupv1alpha1.BackupStorage) error {
	v, err := backupStorageSpecSchema()
	if err != nil {
		return err
	}
	errs, err := v.validate(field.NewPath("spec"), bs.Spec)
	if err != nil {
		return err
	}
	if len(errs) > 0 {
		return fmt.Errorf("v2 would refuse the converted BackupStorage: %w", errs.ToAggregate())
	}

	class, err := s3StorageClass()
	if err != nil {
		return err
	}
	verdict := backupcontroller.Accept(class, backupcontroller.AcceptInput{
		Location:       bs.Spec.Location,
		Parameters:     bs.Spec.Parameters,
		Authentication: bs.Spec.Authentication,
		TLS:            bs.Spec.TLS,
		Credentials:    assumedCredentials(class, bs.Spec.Authentication.Mode),
	})
	if !verdict.Accepted() {
		return fmt.Errorf("v2 would not accept the converted BackupStorage: %s: %s", verdict.Reason, verdict.Message)
	}
	return nil
}

// assumedCredentials is a Secret with every key mode requires, standing in
// for the credentials Secret, which the conversion doesn't read.
func assumedCredentials(class *backupv1alpha1.BackupStorageClass, mode string) backupcontroller.SecretContent {
	data := make(map[string][]byte)
	if m := class.Spec.FindAuthMode(mode); m != nil && m.Credentials != nil {
		for _, key := range m.Credentials.Required {
			data[key] = []byte("-")
		}
	}
	return backupcontroller.SecretContent{Found: true, Data: data}
}

// addSecretChange adds to changes what the credentials Secret of bs, the
// conversion of v1, needs. metas holds the metadata of the Secrets the
// caller read, by namespace/name.
func addSecretChange(changes map[string]*SecretChange, metas map[string]metav1.Object, v1 *unstructured.Unstructured, bs *backupv1alpha1.BackupStorage, n *notes) {
	name := bs.Spec.Authentication.CredentialsSecretRef.Name
	key := bs.Namespace + "/" + name
	change, ok := changes[key]
	if !ok {
		change = &SecretChange{
			Namespace: bs.Namespace,
			Name:      name,
			Labels: map[string]string{
				pkgcommon.OpenEverestBackupStorageClassLabel: bs.Spec.BackupStorageClassRef.Name,
				pkgcommon.OpenEverestDefinitionLabel:         bs.Spec.Authentication.Mode,
			},
		}
		changes[key] = change
	}
	// v1's API names the Secret it creates for a storage after the storage.
	if name == bs.Name {
		if manager := declarativeManager(metas[key]); manager != "" {
			n.changef("Secret "+key, "metadata.labels["+pkgcommon.OpenEverestManagedLabel+"]",
				"not set, though the Secret is named after its storage as v1's API names the Secrets it creates: %s manages it,"+
					" and would undo what v2's API changes in it",
				manager,
			)
		} else {
			change.Labels[pkgcommon.OpenEverestManagedLabel] = "true"
		}
	}
	change.RemoveOwnerReferences = append(change.RemoveOwnerReferences, metav1.OwnerReference{
		APIVersion: V1BackupStorageGVK().GroupVersion().String(),
		Kind:       V1BackupStorageGVK().Kind,
		Name:       v1.GetName(),
		UID:        v1.GetUID(),
		Controller: new(true),
	})
	change.Storages = append(change.Storages, bs.Name)
}

// addV1Owners adds to c's RemoveOwnerReferences the owner references of
// meta, the Secret's metadata if the caller has it, to other v1 objects:
// the garbage collector would delete the Secret with any of them when
// finalize deletes v1's objects.
func addV1Owners(c *SecretChange, meta metav1.Object) {
	if meta == nil {
		return
	}
	for _, o := range meta.GetOwnerReferences() {
		gv, err := schema.ParseGroupVersion(o.APIVersion)
		if err != nil || gv.Group != V1BackupStorageGVK().Group {
			continue
		}
		if !slices.ContainsFunc(c.RemoveOwnerReferences, func(r metav1.OwnerReference) bool { return r.UID == o.UID }) {
			c.RemoveOwnerReferences = append(c.RemoveOwnerReferences, o)
		}
	}
}

// declarativeManager returns what, by the metadata of a Secret, applies it
// from manifests: kubectl apply, Argo CD, Flux or Helm; "" if nothing
// does, or meta is nil. v1's API sets none of these.
func declarativeManager(meta metav1.Object) string {
	if meta == nil {
		return ""
	}
	annotations, labels := meta.GetAnnotations(), meta.GetLabels()
	hasPrefix := func(m map[string]string, prefixes ...string) bool {
		for k := range m {
			for _, p := range prefixes {
				if strings.HasPrefix(k, p) {
					return true
				}
			}
		}
		return false
	}
	switch {
	case annotations[lastAppliedAnnotation] != "":
		return "kubectl apply"
	case hasPrefix(annotations, argoCDPrefix) || hasPrefix(labels, argoCDPrefix):
		return "Argo CD"
	case hasPrefix(annotations, fluxPrefixes...) || hasPrefix(labels, fluxPrefixes...):
		return "Flux"
	case annotations[helmReleaseAnnotation] != "":
		return "Helm"
	case labels[managedByLabel] != "":
		return labels[managedByLabel]
	case labels[instanceLabel] != "":
		// Argo CD's default tracking label, and Helm charts' instance.
		return "Argo CD or Helm"
	}
	for _, f := range meta.GetManagedFields() {
		if f.Operation == metav1.ManagedFieldsOperationApply {
			return f.Manager + " (server-side apply)"
		}
	}
	return ""
}
