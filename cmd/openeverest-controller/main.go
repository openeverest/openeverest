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

// Package main is the entry point for the Everest controller manager, and
// for its uninstall-check and upgrade-check subcommands.
package main

import (
	"context"
	"crypto/tls"
	"flag"
	"os"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/runtime"
	utilruntime "k8s.io/apimachinery/pkg/util/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	// Import all Kubernetes client auth plugins (e.g. Azure, GCP, OIDC, etc.)
	// to ensure that exec-entrypoint and run can make use of them.
	_ "k8s.io/client-go/plugin/pkg/client/auth"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/cache"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/healthz"
	"sigs.k8s.io/controller-runtime/pkg/log/zap"
	ctrlmetrics "sigs.k8s.io/controller-runtime/pkg/metrics"
	"sigs.k8s.io/controller-runtime/pkg/metrics/filters"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"
	"sigs.k8s.io/controller-runtime/pkg/webhook"

	// +kubebuilder:scaffold:imports
	backupv1 "github.com/openeverest/openeverest/api/v2/backup/v1"
	oecorev1 "github.com/openeverest/openeverest/api/v2/core/v1"
	extensionsv1 "github.com/openeverest/openeverest/api/v2/extensions/v1"
	monitoringv1 "github.com/openeverest/openeverest/api/v2/monitoring/v1"
	"github.com/openeverest/openeverest/v2/internal/common"
	backupcontroller "github.com/openeverest/openeverest/v2/internal/controller/backup"
	plugincontroller "github.com/openeverest/openeverest/v2/internal/controller/extension"
	instancecontroller "github.com/openeverest/openeverest/v2/internal/controller/instance"
	"github.com/openeverest/openeverest/v2/internal/controller/lifecycleevents"
	monitoringcontroller "github.com/openeverest/openeverest/v2/internal/controller/monitoring"
	"github.com/openeverest/openeverest/v2/internal/controller/secretcache"
	"github.com/openeverest/openeverest/v2/internal/controller/secretusage"
	"github.com/openeverest/openeverest/v2/internal/controller/serverservice"
	"github.com/openeverest/openeverest/v2/internal/events"
	inventorymetrics "github.com/openeverest/openeverest/v2/internal/inventory/metrics"
	webhookbackupv1 "github.com/openeverest/openeverest/v2/internal/webhook/backup/v1"
)

var (
	scheme   = runtime.NewScheme()
	setupLog = ctrl.Log.WithName("setup")
)

func init() {
	utilruntime.Must(clientgoscheme.AddToScheme(scheme))

	utilruntime.Must(oecorev1.AddToScheme(scheme))
	utilruntime.Must(extensionsv1.AddToScheme(scheme))
	utilruntime.Must(backupv1.AddToScheme(scheme))
	utilruntime.Must(monitoringv1.AddToScheme(scheme))
	// +kubebuilder:scaffold:scheme
}

// nolint:gocyclo
func main() {
	if len(os.Args) > 1 && os.Args[1] == uninstallCheckCommand {
		os.Exit(runUninstallCheck(os.Args[2:], os.Stdout, os.Stderr))
	}
	if len(os.Args) > 1 && os.Args[1] == upgradeCheckCommand {
		os.Exit(runUpgradeCheck(os.Args[2:], os.Stdout, os.Stderr))
	}

	var metricsAddr string
	var metricsCertPath, metricsCertName, metricsCertKey string
	var webhookCertPath, webhookCertName, webhookCertKey string
	var enableLeaderElection bool
	var probeAddr string
	var secureMetrics bool
	var enableHTTP2 bool
	var secretProtection bool
	var applyBuiltinManifests bool
	var apiServerServiceAccount string
	var acknowledgeUnsupportedFrom string
	var helmRelease string
	var tlsOpts []func(*tls.Config)
	flag.StringVar(&metricsAddr, "metrics-bind-address", "0", "The address the metrics endpoint binds to. "+
		"Use :8443 for HTTPS or :8080 for HTTP, or leave as 0 to disable the metrics service.")
	flag.StringVar(&probeAddr, "health-probe-bind-address", ":8081", "The address the probe endpoint binds to.")
	flag.BoolVar(&enableLeaderElection, "leader-elect", false,
		"Enable leader election for controller manager. "+
			"Enabling this will ensure there is only one active controller manager.")
	flag.BoolVar(&secureMetrics, "metrics-secure", true,
		"If set, the metrics endpoint is served securely via HTTPS. Use --metrics-secure=false to use HTTP instead.")
	flag.StringVar(&webhookCertPath, "webhook-cert-path", "", "The directory that contains the webhook certificate.")
	flag.StringVar(&webhookCertName, "webhook-cert-name", "tls.crt", "The name of the webhook certificate file.")
	flag.StringVar(&webhookCertKey, "webhook-cert-key", "tls.key", "The name of the webhook key file.")
	flag.StringVar(&metricsCertPath, "metrics-cert-path", "",
		"The directory that contains the metrics server certificate.")
	flag.StringVar(&metricsCertName, "metrics-cert-name", "tls.crt", "The name of the metrics server certificate file.")
	flag.StringVar(&metricsCertKey, "metrics-cert-key", "tls.key", "The name of the metrics server key file.")
	flag.BoolVar(&enableHTTP2, "enable-http2", false,
		"If set, HTTP/2 will be enabled for the metrics and webhook servers")
	flag.String("monitoring-namespace", "", "Deprecated and ignored; still accepted because the Helm chart passes it.")
	flag.BoolVar(&secretProtection, secretProtectionFlag, true,
		"Hold the openeverest.io/in-use-protection finalizer and usage counts on the Secrets objects use, so the "+
			"secret-in-use admission policy refuses deleting them. With --secret-protection=false the controller removes "+
			"them from every Secret at start instead.")
	flag.BoolVar(&applyBuiltinManifests, "apply-builtin-manifests", true,
		"At start and periodically, apply the admission policies and built-in BackupStorageClasses. "+
			"Turn this off when the installer owns these objects.")
	flag.StringVar(&apiServerServiceAccount, "api-server-service-account", "openeverest-server",
		"The name of the ServiceAccount running the OpenEverest API server.",
	)
	flag.StringVar(&acknowledgeUnsupportedFrom, "acknowledge-unsupported-from", "",
		"Start anyway over this OpenEverest release, which the release record names, although this release can't "+
			"upgrade it in place, or roll back or downgrade from it when it's newer. The chart sets it from "+
			"upgrade.acknowledgeUnsupportedFrom.")
	flag.StringVar(&helmRelease, "helm-release", "",
		"The Helm release that installs OpenEverest: the defaults the controller creates when they are missing "+
			"(openeverest-rbac, openeverest-settings) get its ownership metadata, so that the release adopts them "+
			"once its values set them. The chart sets it.")
	opts := zap.Options{
		Development: true,
	}
	opts.BindFlags(flag.CommandLine)
	flag.Parse()

	ctrl.SetLogger(zap.New(zap.UseFlagOptions(&opts)))

	restConfig := ctrl.GetConfigOrDie()
	// Without a namespace, as out of a cluster without POD_NAMESPACE, the
	// checks leave it out of their messages and skip the release record.
	namespace, _ := controllerNamespace(serviceAccountNamespaceFile)
	if err := runStartupCheck(restConfig, newStartupConfig(namespace, acknowledgeUnsupportedFrom)); err != nil {
		setupLog.Error(err, "Refusing to start")
		os.Exit(1)
	}

	// if the enable-http2 flag is false (the default), http/2 should be disabled
	// due to its vulnerabilities. More specifically, disabling http/2 will
	// prevent from being vulnerable to the HTTP/2 Stream Cancellation and
	// Rapid Reset CVEs. For more information see:
	// - https://github.com/advisories/GHSA-qppj-fm5r-hxr3
	// - https://github.com/advisories/GHSA-4374-p667-p6c8
	disableHTTP2 := func(c *tls.Config) {
		setupLog.Info("Disabling HTTP/2")
		c.NextProtos = []string{"http/1.1"}
	}

	if !enableHTTP2 {
		tlsOpts = append(tlsOpts, disableHTTP2)
	}

	// Initial webhook TLS options
	webhookTLSOpts := tlsOpts
	webhookServerOptions := webhook.Options{
		TLSOpts: webhookTLSOpts,
	}

	if len(webhookCertPath) > 0 {
		setupLog.Info("Initializing webhook certificate watcher using provided certificates",
			"webhook-cert-path", webhookCertPath, "webhook-cert-name", webhookCertName, "webhook-cert-key", webhookCertKey)

		webhookServerOptions.CertDir = webhookCertPath
		webhookServerOptions.CertName = webhookCertName
		webhookServerOptions.KeyName = webhookCertKey
	}

	webhookServer := webhook.NewServer(webhookServerOptions)

	// Metrics endpoint is enabled in 'config/default/kustomization.yaml'. The Metrics options configure the server.
	// More info:
	// - https://pkg.go.dev/sigs.k8s.io/controller-runtime@v0.23.1/pkg/metrics/server
	// - https://book.kubebuilder.io/reference/metrics.html
	metricsServerOptions := metricsserver.Options{
		BindAddress:   metricsAddr,
		SecureServing: secureMetrics,
		TLSOpts:       tlsOpts,
	}

	if secureMetrics {
		// FilterProvider is used to protect the metrics endpoint with authn/authz.
		// These configurations ensure that only authorized users and service accounts
		// can access the metrics endpoint. The RBAC are configured in 'config/rbac/kustomization.yaml'. More info:
		// https://pkg.go.dev/sigs.k8s.io/controller-runtime@v0.23.1/pkg/metrics/filters#WithAuthenticationAndAuthorization
		metricsServerOptions.FilterProvider = filters.WithAuthenticationAndAuthorization
	}

	// If the certificate is not specified, controller-runtime will automatically
	// generate self-signed certificates for the metrics server. While convenient for development and testing,
	// this setup is not recommended for production.
	//
	// TODO(user): If you enable certManager, uncomment the following lines:
	// - [METRICS-WITH-CERTS] at config/default/kustomization.yaml to generate and use certificates
	// managed by cert-manager for the metrics server.
	// - [PROMETHEUS-WITH-CERTS] at config/prometheus/kustomization.yaml for TLS certification.
	if len(metricsCertPath) > 0 {
		setupLog.Info("Initializing metrics certificate watcher using provided certificates",
			"metrics-cert-path", metricsCertPath, "metrics-cert-name", metricsCertName, "metrics-cert-key", metricsCertKey)

		metricsServerOptions.CertDir = metricsCertPath
		metricsServerOptions.CertName = metricsCertName
		metricsServerOptions.KeyName = metricsCertKey
	}

	mgr, err := ctrl.NewManager(restConfig, ctrl.Options{
		Scheme:                 scheme,
		Metrics:                metricsServerOptions,
		WebhookServer:          webhookServer,
		HealthProbeBindAddress: probeAddr,
		LeaderElection:         enableLeaderElection,
		LeaderElectionID:       "d5bfff76.openeverest.io",
		// The leader steps down when the Manager ends, so a rolling update of
		// several replicas hands the controllers over at once instead of after
		// LeaseDuration. This is safe because the program ends as soon as the
		// Manager stops: nothing runs after mgr.Start returns.
		LeaderElectionReleaseOnCancel: true,
		Cache:                         cacheOptions(namespace),
	})
	if err != nil {
		setupLog.Error(err, "Failed to start manager")
		os.Exit(1)
	}

	if err := (&backupcontroller.BackupReconciler{
		Client: mgr.GetClient(),
		Scheme: mgr.GetScheme(),
	}).SetupWithManager(mgr); err != nil {
		setupLog.Error(err, "Failed to create controller", "controller", "Backup")
		os.Exit(1)
	}

	if err := (&backupcontroller.RestoreReconciler{
		Client: mgr.GetClient(),
		Scheme: mgr.GetScheme(),
	}).SetupWithManager(mgr); err != nil {
		setupLog.Error(err, "Failed to create controller", "controller", "Restore")
		os.Exit(1)
	}

	if err := (&backupcontroller.BackupStorageReconciler{
		Client:    mgr.GetClient(),
		APIReader: mgr.GetAPIReader(),
		Scheme:    mgr.GetScheme(),
	}).SetupWithManager(mgr); err != nil {
		setupLog.Error(err, "Failed to create controller", "controller", "BackupStorage")
		os.Exit(1)
	}

	if err := (&backupcontroller.BackupClassReconciler{
		Client: mgr.GetClient(),
		Scheme: mgr.GetScheme(),
	}).SetupWithManager(mgr); err != nil {
		setupLog.Error(err, "Failed to create controller", "controller", "BackupClass")
		os.Exit(1)
	}

	if err := (&backupcontroller.BackupImportReconciler{
		Client: mgr.GetClient(),
		Scheme: mgr.GetScheme(),
	}).SetupWithManager(mgr); err != nil {
		setupLog.Error(err, "Failed to create controller", "controller", "BackupImport")
		os.Exit(1)
	}

	if err := monitoringcontroller.SetupIndexes(context.Background(), mgr); err != nil {
		setupLog.Error(err, "Failed to register monitoring indexes")
		os.Exit(1)
	}

	if err := (&monitoringcontroller.DestinationReconciler{
		Client:    mgr.GetClient(),
		APIReader: mgr.GetAPIReader(),
		Recorder:  mgr.GetEventRecorder("openeverest-monitoringdestination"),
	}).SetupWithManager(mgr); err != nil {
		setupLog.Error(err, "Failed to create controller", "controller", "MonitoringDestination")
		os.Exit(1)
	}

	// One registry entry per kind that references Secrets; BackupStorage
	// joins with its own.
	if err := setupSecretProtection(mgr, secretProtection, []secretusage.Referrer{
		monitoringcontroller.SecretReferrer(),
	}); err != nil {
		setupLog.Error(err, "Failed to set up Secret protection", "enabled", secretProtection)
		os.Exit(1)
	}

	if err := (&monitoringcontroller.BindingReconciler{
		Client: mgr.GetClient(),
		Scheme: mgr.GetScheme(),
	}).SetupWithManager(mgr); err != nil {
		setupLog.Error(err, "Failed to create controller", "controller", "MonitoringBinding")
		os.Exit(1)
	}

	if err := (&monitoringcontroller.ClassCompatibilityReconciler{
		Client: mgr.GetClient(),
	}).SetupWithManager(mgr); err != nil {
		setupLog.Error(err, "Failed to create controller", "controller", "MonitoringClassCompatibility")
		os.Exit(1)
	}

	if err := (&plugincontroller.PluginReconciler{
		Client: mgr.GetClient(),
		Scheme: mgr.GetScheme(),
	}).SetupWithManager(mgr); err != nil {
		setupLog.Error(err, "Failed to create controller", "controller", "Plugin")
		os.Exit(1)
	}

	if err := (&instancecontroller.UnattendedReconciler{
		Client: mgr.GetClient(),
	}).SetupWithManager(mgr); err != nil {
		setupLog.Error(err, "Failed to create controller", "controller", "InstanceUnattended")
		os.Exit(1)
	}

	if namespace != "" {
		if err := (&serverservice.Reconciler{
			Client: mgr.GetClient(), Namespace: namespace,
		}).SetupWithManager(mgr); err != nil {
			setupLog.Error(err, "Failed to create controller", "controller", "ServerService")
			os.Exit(1)
		}
	}

	if err := setupLifecycleEvents(mgr); err != nil {
		setupLog.Error(err, "Failed to set up lifecycle events")
		os.Exit(1)
	}

	if err := ctrlmetrics.Registry.Register(newInventoryCollector(mgr)); err != nil {
		setupLog.Error(err, "Failed to register the inventory metrics")
		os.Exit(1)
	}

	if err := setupBootstrap(mgr, applyBuiltinManifests, secretProtection, apiServerServiceAccount, helmRelease); err != nil {
		setupLog.Error(err, "Failed to set up bootstrap")
		os.Exit(1)
	}

	enableWebhooks := os.Getenv("ENABLE_WEBHOOKS") != "false"
	if enableWebhooks {
		if err := webhookbackupv1.SetupBackupWebhookWithManager(mgr); err != nil {
			setupLog.Error(err, "Failed to create webhook", "webhook", "Backup")
			os.Exit(1)
		}
		if err := webhookbackupv1.SetupRestoreWebhookWithManager(mgr); err != nil {
			setupLog.Error(err, "Failed to create webhook", "webhook", "Restore")
			os.Exit(1)
		}
		if err := webhookbackupv1.SetupBackupImportWebhookWithManager(mgr); err != nil {
			setupLog.Error(err, "Failed to create webhook", "webhook", "BackupImport")
			os.Exit(1)
		}
	}
	// +kubebuilder:scaffold:builder

	if err := mgr.AddHealthzCheck("healthz", healthz.Ping); err != nil {
		setupLog.Error(err, "Failed to set up health check")
		os.Exit(1)
	}
	if err := mgr.AddReadyzCheck("readyz", healthz.Ping); err != nil {
		setupLog.Error(err, "Failed to set up ready check")
		os.Exit(1)
	}
	// The webhook server runs on every replica, leader or not, so a replica is
	// ready to receive admission requests once it serves them.
	if enableWebhooks {
		if err := mgr.AddReadyzCheck("webhook", mgr.GetWebhookServer().StartedChecker()); err != nil {
			setupLog.Error(err, "Failed to set up webhook ready check")
			os.Exit(1)
		}
	}

	setupLog.Info("Starting manager")
	if err := mgr.Start(ctrl.SetupSignalHandler()); err != nil {
		setupLog.Error(err, "Failed to run manager")
		os.Exit(1)
	}
}

func newInventoryCollector(mgr ctrl.Manager) *inventorymetrics.Collector {
	elected := mgr.Elected()
	isLeader := func() bool {
		select {
		case <-elected:
			return true
		default:
			return false
		}
	}
	opts := inventorymetrics.Options{
		IsLeader: isLeader,
		Synced:   inventorymetrics.CacheSynced(mgr.GetCache()),
		ReuseFor: inventorymetrics.DefaultReuseFor,
	}
	return inventorymetrics.NewCollector(mgr.GetCache(), opts, ctrl.Log.WithName("inventory-metrics"))
}

func setupLifecycleEvents(mgr ctrl.Manager) error {
	reportingInstance, err := os.Hostname()
	if err != nil {
		return err
	}
	emitter := events.NewEmitter(mgr.GetClient(), reportingInstance)
	return mgr.Add(lifecycleevents.NewRecorder(
		mgr.GetCache(), mgr.GetScheme(), emitter, lifecycleevents.DefaultKinds(),
		ctrl.Log.WithName("lifecycle-events"),
	))
}

// cacheOptions returns the options of the manager's cache. Of the Secrets,
// it holds only those secretcache selects, the ones OpenEverest defines;
// the controllers read any other from the API server. Of the Services, it
// holds only those of namespace, core's, that the server-service controller
// keeps, and none without a namespace.
func cacheOptions(namespace string) cache.Options {
	byObject := map[client.Object]cache.ByObject{
		&corev1.Secret{}: {Label: secretcache.Selector()},
	}
	if namespace != "" {
		byObject[&corev1.Service{}] = cache.ByObject{
			Namespaces: map[string]cache.Config{namespace: {}},
			Label:      labels.SelectorFromSet(labels.Set{common.ServerServiceLabel: common.ServerServiceValue}),
		}
	}
	return cache.Options{ByObject: byObject}
}
