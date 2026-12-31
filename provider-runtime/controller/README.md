# Controller Package

This package contains the core controller abstractions for building Everest providers.

## Key Files

| File | Purpose |
|------|---------|
| `common.go` | The `Context` handle and resource operations |
| `interface.go` | Provider interface types (`ProviderInterface`, `BaseProvider`) |
| `metadata.go` | Provider spec helper functions and YAML generation |
| `generate.go` | CLI manifest generation utilities |

## Main Concepts

### The Context Handle (`common.go`)

The `Context` struct is the main interface for provider code:

```go
type Context struct {
    ctx          context.Context
    client       client.Client
    in           *oecorev1.Instance
    providerName string
}

// Key methods:
c.Name()             // Instance name
c.Namespace()        // Instance namespace
c.Spec()             // Instance spec
c.Apply(obj)         // Create/update an object the Instance controls
c.Apply(obj, controller.WithoutOwner()) // ... one it manages but must not own
c.ApplyShared(obj)   // Write fields into an object someone else created
c.Get(obj, name)     // Read resource
c.Delete(obj)        // Delete resource
c.ProviderSpec()     // Fetch Provider spec from cache (always up-to-date)
c.BackupClassConfigurationUsable() // Runtime's generic class limits and schemas passed
```

`BackupClassConfigurationUsable` is true by default, including for directly
constructed Contexts. During Instance reconciliation the runtime sets it to
the result of its generic BackupClass limits and schema checks before calling
`ValidateReferences`, and carries the same value into `Sync` and `Status`.
Providers may use false to hold Instance-owned backup settings while still
applying the database resource. It does not validate provider-specific backup
settings, storage, credentials, secrets, or backup operations. Do not use it
to skip unrelated reference checks, and do not return success from `Sync`
unless the provider has successfully reconciled its core resources.

Storage schedule parameters are validated by the runtime against
`BackupClass.spec.parametersSchema`, as the API contract requires. Engine-only
constraints and backup resources managed separately from the database
resource remain the provider's responsibility.

### Applying objects

`c.Apply(obj)` server-side applies `obj` and makes the Instance its controller
owner, so the object is deleted with the Instance. Build the whole object every
time: fields you stop setting are removed, and fields the engine operator sets
are left alone.

`Apply` never takes over an object the Instance does not control. If `obj`
exists already and its controller owner is not the Instance, for example a
cluster of the same name created by OpenEverest v1, by hand or by GitOps, and
it is not an object `WithoutOwner` manages for the Instance (see below),
`Apply` changes nothing and returns a `*controller.ResourceNotControlledError`
naming the object and its current controller, if any. Return it from `Sync`,
wrapped with `%w` if you like: the Instance then reports `Synced=False` at once
with reason `ResourceNotControlled` and a message naming the object, the check
runs again every minute, and like any problem it is reported as `Stalled` after
10 minutes.

To hand such an object over to an Instance, make the Instance its controller
owner, and the next `Apply` applies over it. The object must not have another
controller, and from then on it is deleted with the Instance:

```yaml
metadata:
  ownerReferences:
  - apiVersion: core.openeverest.io/v1
    kind: Instance
    name: orders
    uid: <the Instance's metadata.uid>
    controller: true
    blockOwnerDeletion: true
```

Use exactly that `apiVersion` and `kind`. When the provider watches the
object's kind with `WatchOwned`, adding the reference enqueues the Instance and
the handover takes effect at once; otherwise the next one-minute check picks it
up.

To manage an object that must not be deleted with the Instance, apply it with
`c.Apply(obj, controller.WithoutOwner())`. A foreground deletion of the
Instance deletes everything it owns before `Cleanup` runs, so an object whose
deletion would take data with it, such as an engine cluster whose volumes are
to be kept, must not be owned. `WithoutOwner` adds no owner reference, and marks
the object with the Instance's UID in the `core.openeverest.io/instance-uid`
annotation (`controller.InstanceUIDAnnotation`) instead. It writes an existing
object only if the Instance controls it, or if it has no controller and carries
that annotation with this Instance's UID, so like `Apply` it never takes over an
object created outside the Instance, nor one left behind by an earlier Instance
of the same name. Delete the object, or keep it, in `Cleanup` yourself:

```go
if retainVolumes {
    err = c.Apply(cluster, controller.WithoutOwner())
} else {
    err = c.Apply(cluster)
}
```

The two write the same object in turn, so the choice can change with the spec:
`WithoutOwner` removes every owner reference to the Instance the object has, the
one an earlier `Apply` added included, and a later `Apply` without it makes the
Instance the controller owner again and removes the annotation. Don't remove the
owner reference yourself before the first `WithoutOwner` apply: an object with
neither the reference nor the annotation is refused like any object created
elsewhere. To hand an object created elsewhere over to `WithoutOwner`, set its
`core.openeverest.io/instance-uid` annotation to the Instance's `metadata.uid`.
`WatchOwned` does not see an object without an owner reference: map events of
its kind to the Instance with `WatchExternal`, by `controller.InstanceLabel` or
by name.

To write fields into an object that someone else creates and keeps, such as a
key in a Secret the engine operator generates, use `c.ApplyShared(obj)`. It
applies only the fields `obj` sets, with the same field manager as `Apply`, and
neither requires nor adds an owner reference, so an object the Instance does not
own is not deleted with it: remove what you wrote in `Cleanup` if it must not
outlive the Instance. An owner reference to the Instance that the object already
has is kept, and so is the `WithoutOwner` annotation for the Instance.
`ApplyShared` never creates the object. When it does not exist yet, it returns
an error for which `apierrors.IsNotFound` is true, so wait for it, after you
have applied whatever makes the operator create it:

```go
err := c.ApplyShared(&corev1.Secret{
    ObjectMeta: c.ObjectMeta(usersSecretName),
    Data:       map[string][]byte{"PMM_SERVER_TOKEN": token},
})
if apierrors.IsNotFound(err) {
    return controller.WaitFor("waiting for the operator to create the users Secret")
}
```

Both read the object's metadata from the API server, not the cache, before they
write, so the provider needs `get` permission on every kind it applies.

## Provider Interface

Implement the `ProviderInterface` to create a provider:

```go
type ProviderInterface interface {
    Name() string
	Types() func(*runtime.Scheme) error
	Validate(in ValidationInput) ValidationResult
	Sync(c *Context) error
	Status(c *Context) (Status, error)
	Cleanup(c *Context) error
}
```

`Validate` is pure: it gets the Instance and its Provider, no client, and
returns every error with its field path. The runtime calls it before every
`Sync`, after checking the Instance against the topologies, components,
versions, parameter schemas and `supportedFields` the Provider declares. Rules
about another object's contents, such as the keys of the user Secret, go in the
optional `ReferenceValidator.ValidateReferences(c *Context) (field.ErrorList, error)`:
its errors name the Instance field that refers to the object and report the
Instance with reason `InvalidReference`, and the check runs again every minute,
since the object can change without an event on the Instance.

With `reconciler.WithAdmission()`, the same checks and `Validate` also run in
an admission webhook, so a write is rejected before it is persisted. The
webhook also rejects a backup class that exists but doesn't fit the Instance:
one that runs backups as Jobs, doesn't list the provider, or whose limits or
PITR schema the backup configuration breaks. On an update, `Validate` gets the
previous Instance as `Old`, and errors the stored Instance already had do not
block the write. Objects the Instance names that are missing, or whose
contents `ValidateReferences` rejects, come back as warnings and never block a
write: they may be created after the Instance.

If a later `BackupClass` change makes a stored Instance's backup configuration
violate its limits or PITR schema, the runtime reports `BackupConfigured=False`
without rejecting the otherwise-valid Instance spec. The provider's `Sync`
still runs, and `Status` runs when `Sync` completes, so engine changes continue
to converge while the backup violation is surfaced.

A component's `storage.type` is `Persistent` unless the Instance says
otherwise, and the runtime refuses a Persistent storage whose size is not
greater than 0. `Ephemeral` is refused unless the component's
`supportedFields` in the topology list it, as an `enum` value of
`storage.properties.type`; declaring `storage` as a whole does not accept it.
A change of `storage.type` is refused: no provider can move a component's
data between a volume and the pod yet. Before your provider is first handed a
component's storage, the runtime records its type in
`status.components[].storage.type`, and it rejects a generation that changes
it without calling the provider, since the webhook fails open. A write that
changes the component's `type` may change the storage type, which the runtime
then records again. The record is the runtime's own: what `Status` reports
never changes it.

Test `Validate` with `controller/validationtest`, which runs the same checks
against the `provider-spec.yaml` your chart publishes, with Instance fixtures
and no cluster.

### Reporting status

`Status` reports what the provider observes. The runtime turns it into the
Instance's phase, conditions and status word, the same way for every provider,
so a provider chooses no words and no severities:

```go
func (p *MyProvider) Status(c *controller.Context) (controller.Status, error) {
    db := &mydbv1.MyDatabase{}
    if err := c.Get(db, c.Name()); err != nil {
        return controller.Status{}, err
    }
    switch {
    case db.Status.Ready:
        return controller.ReadyWithConnectionDetails(connectionDetails(db)), nil
    case db.Status.Upgrading:
        return controller.Progressing("Rolling out the new version").
            WithAvailable(controller.Available).
            WithOperation(oecorev1.ConditionUpgrading, "RollingUpdate", db.Status.Message), nil
    case db.Status.Error != "":
        return controller.Progressing("Waiting for the cluster").
            WithProblem("ReplicationBroken", db.Status.Error), nil
    }
    return controller.Progressing("Waiting for the cluster"), nil
}
```

| The provider reports | The Instance shows |
|---|---|
| `Ready()`, `ReadyWithConnectionDetails(...)` | `Ready=True` once every check passes. The engine runs what the Instance asks for and the provider has nothing left to do. |
| `Progressing(message)` | `Ready=False`, `Reconciling=True`, with the message. The status word is `Creating` until the database has first been available and `ApplyingChanges` afterwards. A wait with no named operation is reported as `Stalled` after 30 minutes. |
| `Stopping(message)`, `Starting(message)` | `Ready=False`, `Reconciling=True`, with `Stopping` or `Starting` as the status word. |
| `Stopped()` | `Ready=True` with `Stopped` as the status word once `spec.lifecycle.runPolicy: Stopped` is fulfilled. `Available=False` because compute is stopped. The runtime reports an engine stopped without that request as a problem. |
| `WithOperation(type, reason, message)` | The operation's condition (`Restoring`, `Upgrading`, `StorageResizing`) is True while reported, and its type is the status word. A named operation has no deadline, so name everything that can take long. |
| `WithAvailable(...)`, `WithUnavailable(reason, message)` | The `Available` condition. A provider that does not say is assumed available once converged, not available until the database has first been available, and unknown otherwise. |
| `WithProblem(reason, message)` | `EngineHealthy=False` and `NeedsAttention=True` at once, with the reason as the status word, and `Stalled=True` if the problem is still there after 10 minutes. |
| `WithTerminalProblem(reason, message)` | `Stalled=True` at once. Use it only when nothing but a person can resolve the problem, typically because the engine cannot do what the spec asks. |

What is merely in progress, such as pods that are starting, keeps the Instance
from being Ready and does not change the status word. A problem does: a pod
in a back-off, a missing referent, or one the provider reports.

`Sync` and `Cleanup` return `controller.WaitFor(reason)` to be called again
later; the Instance reads as in progress with the reason as its message. A
`ResourceNotControlledError` from `Apply` is a problem at once (see [Applying
objects](#applying-objects)). Any other error from `Sync` or `Status` is
retried with backoff. At first it does
not change the status word, and on an Instance that had converged it changes
nothing at all. Once the calls have failed for a minute without a success, it
is reported as a problem with reason `ReconcileError`.

The two deadlines can be changed with `reconciler.WithProblemDeadline` and
`reconciler.WithProgressDeadline`. Their clocks are kept in memory and start
again when the provider restarts, and they assume that one replica of the
provider is running.

Use `BaseProvider` to inherit default implementations:

```go
type MyProvider struct {
    controller.BaseProvider
}

func NewMyProvider() *MyProvider {
    return &MyProvider{
        BaseProvider: controller.BaseProvider{
            ProviderName: "mydb",
            SchemeFuncs:  []func(*runtime.Scheme) error{mydbv1.AddToScheme},
        },
    }
}

// Implement required methods
func (p *MyProvider) Validate(in controller.ValidationInput) controller.ValidationResult { ... }
func (p *MyProvider) Sync(c *controller.Context) error { ... }
func (p *MyProvider) Status(c *controller.Context) (controller.Status, error) { ... }
func (p *MyProvider) Cleanup(c *controller.Context) error { ... }
```

## Starting on a compatible OpenEverest

`reconciler.Start` holds a new build of the provider until the installed
OpenEverest supports the contract version it links, `contract.Version`, before
it starts the controllers and the admission webhook and metrics servers. The
checks at install time and at admission miss some apply paths, such as
manifests rendered ahead of time or an image overridden after install; a check
in the build itself covers them all. It compares that version with the window
core publishes on the `providers.core.openeverest.io` CRD, and honours an
acknowledgement on the Provider (`openeverest.io/compatibility-acknowledged`) or
in core's list on that CRD (`openeverest.io/acknowledged-extensions`). A core
that publishes no window supports no build.

- **Only a new rollout waits:** a build whose version differs from the
  Provider's `status.contractVersion`, or one whose Provider has none yet. A
  build with that version starts without the check, so a restart, a node drain
  or a core rolled back underneath the provider never stops it.
- **While it waits,** `/healthz` answers and `/readyz` does not, it logs why,
  records a Warning Event on its Provider naming the OpenEverest it waits for,
  and reads the CRD again every 15 seconds. It starts by itself once
  OpenEverest is upgraded. Under the chart's default `RollingUpdate` the pods of
  the previous build keep serving meanwhile; with `Recreate` the wait is
  downtime. The chart's readiness probe must use the `/readyz` of
  `reconciler.WithServer`: a pod with no readiness probe counts as ready while
  it waits, and the rollout removes the previous build.
- **Once it starts,** it writes its version to the Provider's
  `status.contractVersion` with server-side apply, retrying until the Provider
  exists.

The gate needs these rules. The last one is among the base rules providers
already declare; add the others to your `internal/provider/rbac.go`, with your
Provider's name in `resourceNames`, and run `make generate`:

```go
// +kubebuilder:rbac:groups=apiextensions.k8s.io,resources=customresourcedefinitions,resourceNames=providers.core.openeverest.io,verbs=get
// +kubebuilder:rbac:groups=core.openeverest.io,resources=providers/status,resourceNames=<provider>,verbs=patch
// +kubebuilder:rbac:groups=events.k8s.io,resources=events,verbs=create;patch
```
