package provider

// Run `make manifests` to regenerate config/rbac/role.yaml from these markers.
// This file contains kubebuilder RBAC markers for controller-gen.
// See: https://book.kubebuilder.io/reference/markers/rbac

// Base RBAC (required by all providers):
// +kubebuilder:rbac:groups=core.openeverest.io,resources=instances,verbs=get;list;watch;update;patch
// +kubebuilder:rbac:groups=core.openeverest.io,resources=instances/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=core.openeverest.io,resources=instances/finalizers,verbs=update
// +kubebuilder:rbac:groups=core.openeverest.io,resources=providers,verbs=get;list;watch
// +kubebuilder:rbac:groups=coordination.k8s.io,resources=leases,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups="",resources=events,verbs=create;patch
// The runtime records validation warnings as events.k8s.io Events.
// +kubebuilder:rbac:groups=events.k8s.io,resources=events,verbs=create;patch
// The runtime writes the connection details returned by Status() into a Secret.
// +kubebuilder:rbac:groups="",resources=secrets,verbs=get;list;watch;create;update;patch;delete
// A new build stays unready until the installed OpenEverest supports it: the
// runtime reads the versions OpenEverest supports on the Provider CRD, then
// records the version it was built for on its Provider's status. Keep
// resourceNames in sync with common.ProviderName.
// +kubebuilder:rbac:groups=apiextensions.k8s.io,resources=customresourcedefinitions,resourceNames=providers.core.openeverest.io,verbs=get
// +kubebuilder:rbac:groups=core.openeverest.io,resources=providers/status,resourceNames=[[ .ProviderName ]],verbs=patch

// =============================================================================
// PROVIDER-SPECIFIC RBAC — Add markers for your operator's resources.
// =============================================================================
// Examples:
//
//   - Watch/manage operator CRs:
//   // +kubebuilder:rbac:groups=[[ .OperatorAPIGroup ]],resources=[[ .OperatorResource ]],verbs=get;list;watch;create;update;patch;delete
//   // +kubebuilder:rbac:groups=[[ .OperatorAPIGroup ]],resources=[[ .OperatorResource ]]/status,verbs=get
//   // +kubebuilder:rbac:groups=[[ .OperatorAPIGroup ]],resources=[[ .OperatorResource ]]/finalizers,verbs=update
//
//   - Access Kubernetes core resources:
//   // +kubebuilder:rbac:groups="",resources=secrets;configmaps,verbs=get;list;watch
//
//   - Let the runtime count the pods labelled with c.PodLabels and report
//     their crash loops and scheduling failures on the Instance:
//   // +kubebuilder:rbac:groups="",resources=pods,verbs=get;list;watch
//
//   - Access PVCs (if managing storage):
//   // +kubebuilder:rbac:groups="",resources=persistentvolumeclaims,verbs=get;list;watch;create;update;patch;delete
