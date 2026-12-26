package main

import (
	"context"
	"flag"
	"os"
	"runtime"
	"strconv"
	"strings"
	"time"

	"go.uber.org/zap/zapcore"
	corev1 "k8s.io/api/core/v1"
	k8sruntime "k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	utilruntime "k8s.io/apimachinery/pkg/util/runtime"
	"k8s.io/client-go/discovery"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/healthz"
	"sigs.k8s.io/controller-runtime/pkg/log/zap"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"
	"sigs.k8s.io/controller-runtime/pkg/webhook"
	"sigs.k8s.io/controller-runtime/pkg/webhook/admission"

	o2operator "github.com/openobserve/o2-k8s-operator/v2/api/v1"
	o2controller "github.com/openobserve/o2-k8s-operator/v2/internal/controller"
	o2webhook "github.com/openobserve/o2-k8s-operator/v2/internal/webhook"
)

var (
	scheme   = k8sruntime.NewScheme()
	setupLog = ctrl.Log.WithName("setup")

	// Version information - set via ldflags during build
	version    = "dev"
	gitCommit  = "unknown"
	buildDate  = "unknown"
	goVersion  = runtime.Version()
	binaryName = "o2-operator"
)

func init() {
	utilruntime.Must(clientgoscheme.AddToScheme(scheme))
	utilruntime.Must(o2operator.AddToScheme(scheme))
}

// Helper functions for environment variable configuration
func getEnvAsInt(name string, defaultVal int) int {
	if value, exists := os.LookupEnv(name); exists {
		if intVal, err := strconv.Atoi(value); err == nil && intVal > 0 {
			return intVal
		}
	}
	return defaultVal
}

// getEnvAsNonNegativeInt is getEnvAsInt that also accepts 0, for settings where 0 means off.
func getEnvAsNonNegativeInt(name string, defaultVal int) int {
	if value, exists := os.LookupEnv(name); exists {
		if intVal, err := strconv.Atoi(value); err == nil && intVal >= 0 {
			return intVal
		}
	}
	return defaultVal
}

// getEnvAsBool reads a true/false setting; anything else, or unset, is defaultVal.
func getEnvAsBool(name string, defaultVal bool) bool {
	if value, exists := os.LookupEnv(name); exists {
		if b, err := strconv.ParseBool(strings.TrimSpace(value)); err == nil {
			return b
		}
	}
	return defaultVal
}

func main() {
	var enableLeaderElection bool
	var metricsAddr string
	var probeAddr string
	var webhookPort int
	var enableWebhooks bool

	flag.BoolVar(&enableLeaderElection, "leader-elect", false, "Enable leader election for controller manager.")
	flag.StringVar(&metricsAddr, "metrics-bind-address", ":8080", "The address the metric endpoint binds to.")
	flag.StringVar(&probeAddr, "health-probe-bind-address", ":8081", "The address the probe endpoint binds to.")
	flag.IntVar(&webhookPort, "webhook-port", 9443, "The port the webhook server binds to.")
	flag.BoolVar(&enableWebhooks, "enable-webhooks", true, "Enable admission webhooks.")

	// Custom logging configuration
	opts := zap.Options{
		Development: true, // Can be changed based on environment
	}
	opts.BindFlags(flag.CommandLine)
	flag.Parse()

	// Override with our custom environment variable if set
	logLevel := os.Getenv("O2OPERATOR_LOG_LEVEL")
	if logLevel != "" {
		var level zapcore.Level
		switch logLevel {
		case "debug", "DEBUG":
			level = zapcore.Level(-1) // Debug level (V(1) enabled)
		case "debug2", "DEBUG2":
			level = zapcore.Level(-2) // More verbose debug (V(2) enabled)
		case "info", "INFO":
			level = zapcore.Level(0) // Default info level
		case "error", "ERROR":
			level = zapcore.Level(1) // Only errors
		default:
			// Try to parse as integer for verbosity level
			if v, err := strconv.Atoi(logLevel); err == nil {
				level = zapcore.Level(-min(max(v, 0), 10)) // Negate because zap uses negative for verbosity; clamped so it cannot wrap
			} else {
				level = zapcore.Level(0) // Default to info
			}
		}
		ctrl.SetLogger(zap.New(zap.UseDevMode(opts.Development), zap.Level(level)))
		setupLog.Info("Using O2OPERATOR_LOG_LEVEL", "level", logLevel)
	} else {
		ctrl.SetLogger(zap.New(zap.UseFlagOptions(&opts)))
	}

	// Print version information at startup
	setupLog.Info("Starting OpenObserve Operator",
		"binary", binaryName,
		"version", version,
		"git-commit", gitCommit,
		"build-date", buildDate,
		"go-version", goVersion,
	)

	mgr, err := ctrl.NewManager(ctrl.GetConfigOrDie(), ctrl.Options{
		Scheme:                 scheme,
		LeaderElection:         enableLeaderElection,
		LeaderElectionID:       "openobserve-operator.example.com",
		HealthProbeBindAddress: probeAddr,
		Metrics: metricsserver.Options{
			BindAddress: metricsAddr,
		},
		WebhookServer: webhook.NewServer(webhook.Options{
			Port: webhookPort,
		}),
		// Secrets are read directly by name so the operator needs only "get"; namespaces are listed by name, never watched.
		Client: client.Options{Cache: &client.CacheOptions{DisableFor: []client.Object{&corev1.Secret{}, &corev1.Namespace{}}}},
	})
	if err != nil {
		setupLog.Error(err, "unable to start manager")
		os.Exit(1)
	}
	o2controller.SetFinalizerEvents(mgr.GetEventRecorderFor("o2-operator-finalizer")) //nolint:staticcheck // controllers use the record.EventRecorder interface

	// Get concurrency settings from environment
	alertConcurrency := getEnvAsInt("ALERT_CONTROLLER_CONCURRENCY", 1)
	templateConcurrency := getEnvAsInt("TEMPLATE_CONTROLLER_CONCURRENCY", 1)
	destinationConcurrency := getEnvAsInt("DESTINATION_CONTROLLER_CONCURRENCY", 1)
	pipelineConcurrency := getEnvAsInt("PIPELINE_CONTROLLER_CONCURRENCY", 1)
	functionConcurrency := getEnvAsInt("FUNCTION_CONTROLLER_CONCURRENCY", 1)
	configConcurrency := getEnvAsInt("CONFIG_CONTROLLER_CONCURRENCY", 1)
	dashboardConcurrency := getEnvAsInt("DASHBOARD_CONTROLLER_CONCURRENCY", 1)
	promRuleConcurrency := getEnvAsInt("PROMRULE_CONTROLLER_CONCURRENCY", 1)
	promRuleInterval := time.Duration(getEnvAsInt("PROMRULE_RECONCILE_INTERVAL_SECONDS", 60)) * time.Second

	// Get reconciliation interval (in seconds, default 60 seconds = 1 minute)
	reconcileIntervalSeconds := getEnvAsInt("RECONCILE_INTERVAL_SECONDS", 60)
	reconcileInterval := time.Duration(reconcileIntervalSeconds) * time.Second
	// Drift correction: synced objects are written again this often; 0 turns it off.
	resyncInterval := time.Duration(getEnvAsNonNegativeInt("RESYNC_INTERVAL_SECONDS", 600)) * time.Second
	// One read-back shared by the Alert, SLO and Stream controllers, so their list calls are cached per organization.
	readback := o2controller.NewReadback(getEnvAsBool("STATUS_READBACK_ENABLED", true),
		time.Duration(getEnvAsNonNegativeInt("STATUS_READBACK_INTERVAL_SECONDS", 300))*time.Second)
	readback.Reader = mgr.GetAPIReader()
	folderConcurrency := getEnvAsInt("FOLDER_CONTROLLER_CONCURRENCY", 1)
	streamConcurrency := getEnvAsInt("STREAM_CONTROLLER_CONCURRENCY", 1)
	savedViewConcurrency := getEnvAsInt("SAVEDVIEW_CONTROLLER_CONCURRENCY", 1)
	compositeAlertConcurrency := getEnvAsInt("COMPOSITEALERT_CONTROLLER_CONCURRENCY", 1)
	sloConcurrency := getEnvAsInt("SLO_CONTROLLER_CONCURRENCY", 1)
	syntheticConcurrency := getEnvAsInt("SYNTHETIC_CONTROLLER_CONCURRENCY", 1)
	anomalyAlertConcurrency := getEnvAsInt("ANOMALYALERT_CONTROLLER_CONCURRENCY", 1)
	downtimeConcurrency := getEnvAsInt("DOWNTIME_CONTROLLER_CONCURRENCY", 1)
	regexPatternConcurrency := getEnvAsInt("REGEXPATTERN_CONTROLLER_CONCURRENCY", 1)
	streamPatternAssociationConcurrency := getEnvAsInt("STREAMPATTERNASSOCIATION_CONTROLLER_CONCURRENCY", 1)
	oncallTeamConcurrency := getEnvAsInt("ONCALLTEAM_CONTROLLER_CONCURRENCY", 1)
	oncallOwnershipRuleConcurrency := getEnvAsInt("ONCALLOWNERSHIPRULE_CONTROLLER_CONCURRENCY", 1)
	incidentIntegrationConcurrency := getEnvAsInt("INCIDENTINTEGRATION_CONTROLLER_CONCURRENCY", 1)
	statusPageConcurrency := getEnvAsInt("STATUSPAGE_CONTROLLER_CONCURRENCY", 1)
	statusPageDomainConcurrency := getEnvAsInt("STATUSPAGEDOMAIN_CONTROLLER_CONCURRENCY", 1)

	// Log concurrency settings
	setupLog.Info("Controller concurrency settings",
		"alert", alertConcurrency,
		"template", templateConcurrency,
		"destination", destinationConcurrency,
		"pipeline", pipelineConcurrency,
		"function", functionConcurrency,
		"config", configConcurrency,
		"dashboard", dashboardConcurrency,
		"folder", folderConcurrency,
		"stream", streamConcurrency,
		"savedView", savedViewConcurrency,
		"compositeAlert", compositeAlertConcurrency,
		"slo", sloConcurrency,
		"synthetic", syntheticConcurrency,
		"anomalyAlert", anomalyAlertConcurrency,
		"downtime", downtimeConcurrency,
		"regexPattern", regexPatternConcurrency,
		"streamPatternAssociation", streamPatternAssociationConcurrency,
		"oncallTeam", oncallTeamConcurrency,
		"oncallOwnershipRule", oncallOwnershipRuleConcurrency,
		"incidentIntegration", incidentIntegrationConcurrency,
		"statusPage", statusPageConcurrency,
		"statusPageDomain", statusPageDomainConcurrency,
		"reconcileInterval", reconcileInterval.String(),
		"resyncInterval", resyncInterval.String(),
		"statusReadback", readback.Enabled,
		"statusReadbackInterval", readback.Interval.String(),
	)

	// Register OpenObserveConfig controller
	if err = (&o2controller.OpenObserveConfigReconciler{
		Client:      mgr.GetClient(),
		Scheme:      mgr.GetScheme(),
		Concurrency: configConcurrency,
	}).SetupWithManager(mgr); err != nil {
		setupLog.Error(err, "unable to create controller", "controller", "OpenObserveConfig")
		os.Exit(1)
	}

	// Register Alert controller
	if err = (&o2controller.AlertReconciler{
		Client:            mgr.GetClient(),
		Scheme:            mgr.GetScheme(),
		Concurrency:       alertConcurrency,
		ReconcileInterval: reconcileInterval,
		ResyncInterval:    resyncInterval,
		Recorder:          mgr.GetEventRecorderFor("openobservealert-controller"), //nolint:staticcheck // controllers use the record.EventRecorder interface
		Readback:          readback,
	}).SetupWithManager(mgr); err != nil {
		setupLog.Error(err, "unable to create controller", "controller", "Alert")
		os.Exit(1)
	}

	// Register Pipeline controller
	if err = (&o2controller.PipelineReconciler{
		Client:         mgr.GetClient(),
		Scheme:         mgr.GetScheme(),
		Recorder:       mgr.GetEventRecorderFor("openobservepipeline-controller"), //nolint:staticcheck // controllers use the record.EventRecorder interface
		Concurrency:    pipelineConcurrency,
		ResyncInterval: resyncInterval,
	}).SetupWithManager(mgr); err != nil {
		setupLog.Error(err, "unable to create controller", "controller", "Pipeline")
		os.Exit(1)
	}

	// Register Function controller
	if err = (&o2controller.FunctionReconciler{
		Client:         mgr.GetClient(),
		Scheme:         mgr.GetScheme(),
		Concurrency:    functionConcurrency,
		ResyncInterval: resyncInterval,
	}).SetupWithManager(mgr); err != nil {
		setupLog.Error(err, "unable to create controller", "controller", "Function")
		os.Exit(1)
	}

	// Register AlertTemplate controller
	if err = (&o2controller.AlertTemplateReconciler{
		Client:         mgr.GetClient(),
		Scheme:         mgr.GetScheme(),
		Concurrency:    templateConcurrency,
		ResyncInterval: resyncInterval,
	}).SetupWithManager(mgr); err != nil {
		setupLog.Error(err, "unable to create controller", "controller", "AlertTemplate")
		os.Exit(1)
	}

	// Register Destination controller
	if err = (&o2controller.DestinationReconciler{
		Client:         mgr.GetClient(),
		Scheme:         mgr.GetScheme(),
		Concurrency:    destinationConcurrency,
		ResyncInterval: resyncInterval,
	}).SetupWithManager(mgr); err != nil {
		setupLog.Error(err, "unable to create controller", "controller", "Destination")
		os.Exit(1)
	}

	// Register Dashboard controller
	if err = (&o2controller.DashboardReconciler{
		Client:         mgr.GetClient(),
		Scheme:         mgr.GetScheme(),
		Concurrency:    dashboardConcurrency,
		ResyncInterval: resyncInterval,
	}).SetupWithManager(mgr); err != nil {
		setupLog.Error(err, "unable to create controller", "controller", "Dashboard")
		os.Exit(1)
	}

	if err = (&o2controller.FolderReconciler{
		Client:         mgr.GetClient(),
		Scheme:         mgr.GetScheme(),
		Concurrency:    folderConcurrency,
		ResyncInterval: resyncInterval,
	}).SetupWithManager(mgr); err != nil {
		setupLog.Error(err, "unable to create controller", "controller", "Folder")
		os.Exit(1)
	}

	if err = (&o2controller.StreamReconciler{
		Client:         mgr.GetClient(),
		Scheme:         mgr.GetScheme(),
		Concurrency:    streamConcurrency,
		ResyncInterval: resyncInterval,
		Readback:       readback,
	}).SetupWithManager(mgr); err != nil {
		setupLog.Error(err, "unable to create controller", "controller", "Stream")
		os.Exit(1)
	}

	if err = (&o2controller.SavedViewReconciler{
		Client:         mgr.GetClient(),
		Scheme:         mgr.GetScheme(),
		Concurrency:    savedViewConcurrency,
		ResyncInterval: resyncInterval,
	}).SetupWithManager(mgr); err != nil {
		setupLog.Error(err, "unable to create controller", "controller", "SavedView")
		os.Exit(1)
	}

	if err = (&o2controller.CompositeAlertReconciler{
		Client:         mgr.GetClient(),
		Scheme:         mgr.GetScheme(),
		Concurrency:    compositeAlertConcurrency,
		ResyncInterval: resyncInterval,
	}).SetupWithManager(mgr); err != nil {
		setupLog.Error(err, "unable to create controller", "controller", "CompositeAlert")
		os.Exit(1)
	}

	if err = (&o2controller.SLOReconciler{
		Client:         mgr.GetClient(),
		Scheme:         mgr.GetScheme(),
		Concurrency:    sloConcurrency,
		ResyncInterval: resyncInterval,
		Readback:       readback,
	}).SetupWithManager(mgr); err != nil {
		setupLog.Error(err, "unable to create controller", "controller", "SLO")
		os.Exit(1)
	}

	if err = (&o2controller.SyntheticReconciler{
		Client:         mgr.GetClient(),
		Scheme:         mgr.GetScheme(),
		Concurrency:    syntheticConcurrency,
		ResyncInterval: resyncInterval,
	}).SetupWithManager(mgr); err != nil {
		setupLog.Error(err, "unable to create controller", "controller", "Synthetic")
		os.Exit(1)
	}

	if err = (&o2controller.StatusPageReconciler{
		Client:         mgr.GetClient(),
		APIReader:      mgr.GetAPIReader(),
		Scheme:         mgr.GetScheme(),
		Recorder:       mgr.GetEventRecorderFor("statuspage-controller"), //nolint:staticcheck // controllers use the record.EventRecorder interface
		Concurrency:    statusPageConcurrency,
		ResyncInterval: resyncInterval,
	}).SetupWithManager(mgr); err != nil {
		setupLog.Error(err, "unable to create controller", "controller", "StatusPage")
		os.Exit(1)
	}

	if err = (&o2controller.StatusPageDomainReconciler{
		Client:         mgr.GetClient(),
		Scheme:         mgr.GetScheme(),
		Recorder:       mgr.GetEventRecorderFor("statuspagedomain-controller"), //nolint:staticcheck // controllers use the record.EventRecorder interface
		Concurrency:    statusPageDomainConcurrency,
		ResyncInterval: resyncInterval,
	}).SetupWithManager(mgr); err != nil {
		setupLog.Error(err, "unable to create controller", "controller", "StatusPageDomain")
		os.Exit(1)
	}

	if err = (&o2controller.AnomalyAlertReconciler{
		Client:         mgr.GetClient(),
		Scheme:         mgr.GetScheme(),
		Concurrency:    anomalyAlertConcurrency,
		ResyncInterval: resyncInterval,
	}).SetupWithManager(mgr); err != nil {
		setupLog.Error(err, "unable to create controller", "controller", "AnomalyAlert")
		os.Exit(1)
	}

	if err = (&o2controller.DowntimeReconciler{
		Client:         mgr.GetClient(),
		Scheme:         mgr.GetScheme(),
		Recorder:       mgr.GetEventRecorderFor("openobservedowntime-controller"), //nolint:staticcheck // controllers use the record.EventRecorder interface
		Concurrency:    downtimeConcurrency,
		ResyncInterval: resyncInterval,
	}).SetupWithManager(mgr); err != nil {
		setupLog.Error(err, "unable to create controller", "controller", "Downtime")
		os.Exit(1)
	}

	if err = (&o2controller.RegexPatternReconciler{
		Client:         mgr.GetClient(),
		Scheme:         mgr.GetScheme(),
		Concurrency:    regexPatternConcurrency,
		ResyncInterval: resyncInterval,
	}).SetupWithManager(mgr); err != nil {
		setupLog.Error(err, "unable to create controller", "controller", "RegexPattern")
		os.Exit(1)
	}

	if err = (&o2controller.StreamPatternAssociationReconciler{
		Client:         mgr.GetClient(),
		Scheme:         mgr.GetScheme(),
		Concurrency:    streamPatternAssociationConcurrency,
		ResyncInterval: resyncInterval,
	}).SetupWithManager(mgr); err != nil {
		setupLog.Error(err, "unable to create controller", "controller", "StreamPatternAssociation")
		os.Exit(1)
	}

	if err = (&o2controller.OncallTeamReconciler{
		Client:         mgr.GetClient(),
		Scheme:         mgr.GetScheme(),
		Concurrency:    oncallTeamConcurrency,
		ResyncInterval: resyncInterval,
	}).SetupWithManager(mgr); err != nil {
		setupLog.Error(err, "unable to create controller", "controller", "OncallTeam")
		os.Exit(1)
	}

	if err = (&o2controller.OncallOwnershipRuleReconciler{
		Client:         mgr.GetClient(),
		Scheme:         mgr.GetScheme(),
		Concurrency:    oncallOwnershipRuleConcurrency,
		ResyncInterval: resyncInterval,
	}).SetupWithManager(mgr); err != nil {
		setupLog.Error(err, "unable to create controller", "controller", "OncallOwnershipRule")
		os.Exit(1)
	}

	if err = (&o2controller.IncidentIntegrationReconciler{
		Client:         mgr.GetClient(),
		Scheme:         mgr.GetScheme(),
		Recorder:       mgr.GetEventRecorderFor("incidentintegration-controller"), //nolint:staticcheck // controllers use the record.EventRecorder interface
		Concurrency:    incidentIntegrationConcurrency,
		ResyncInterval: resyncInterval,
	}).SetupWithManager(mgr); err != nil {
		setupLog.Error(err, "unable to create controller", "controller", "IncidentIntegration")
		os.Exit(1)
	}

	if err = setupIdentityKinds(mgr, enableWebhooks, resyncInterval); err != nil {
		setupLog.Error(err, "unable to set up the identity kinds; fix O2_ENABLE_IDENTITY_KINDS (Helm: config.identityKinds)")
		os.Exit(1)
	}

	if err = setupPrometheusRuleBinding(mgr, promRuleConcurrency, promRuleInterval); err != nil {
		setupLog.Error(err, "unable to create controller", "controller", "PrometheusRuleBinding")
		os.Exit(1)
	}

	if err = setupOrgKinds(mgr, enableWebhooks, resyncInterval); err != nil {
		setupLog.Error(err, "unable to set up the org-wide kinds")
		os.Exit(1)
	}

	// Register webhooks if enabled
	if enableWebhooks {
		setupLog.Info("setting up webhooks")

		// Create decoder for all webhooks
		decoder := admission.NewDecoder(mgr.GetScheme())

		// Setup Alert webhook
		alertValidator := &o2webhook.AlertValidator{
			Client: mgr.GetClient(),
		}
		if err := alertValidator.InjectDecoder(decoder); err != nil {
			setupLog.Error(err, "unable to inject decoder into alert validator")
			os.Exit(1)
		}
		mgr.GetWebhookServer().Register("/validate-openobserve-ai-v1alpha1-openobservealert",
			&webhook.Admission{
				Handler: alertValidator,
			})
		setupLog.Info("webhook registered", "path", "/validate-openobserve-ai-v1alpha1-openobservealert")

		// Setup Config webhook
		configValidator := &o2webhook.ConfigValidator{
			Client: mgr.GetClient(),
		}
		if err := configValidator.SetupWebhookWithManager(mgr); err != nil {
			setupLog.Error(err, "unable to setup config webhook")
			os.Exit(1)
		}
		setupLog.Info("webhook registered", "path", "/validate-openobserve-ai-v1alpha1-config")

		// Setup Pipeline webhook
		pipelineValidator := &o2webhook.PipelineValidator{
			Client: mgr.GetClient(),
		}
		if err := pipelineValidator.InjectDecoder(decoder); err != nil {
			setupLog.Error(err, "unable to inject decoder into pipeline validator")
			os.Exit(1)
		}
		mgr.GetWebhookServer().Register("/validate-openobserve-ai-v1alpha1-openobservepipeline",
			&webhook.Admission{
				Handler: pipelineValidator,
			})
		setupLog.Info("webhook registered", "path", "/validate-openobserve-ai-v1alpha1-openobservepipeline")

		// Setup Function webhook
		functionValidator := &o2webhook.FunctionValidator{
			Client: mgr.GetClient(),
		}
		if err := functionValidator.InjectDecoder(decoder); err != nil {
			setupLog.Error(err, "unable to inject decoder into function validator")
			os.Exit(1)
		}
		mgr.GetWebhookServer().Register("/validate-openobserve-ai-v1alpha1-openobservefunction",
			&webhook.Admission{
				Handler: functionValidator,
			})
		setupLog.Info("webhook registered", "path", "/validate-openobserve-ai-v1alpha1-openobservefunction")

		// Setup AlertTemplate webhook
		alertTemplateValidator := &o2webhook.AlertTemplateValidator{
			Client: mgr.GetClient(),
		}
		if err := alertTemplateValidator.InjectDecoder(decoder); err != nil {
			setupLog.Error(err, "unable to inject decoder into alert template validator")
			os.Exit(1)
		}
		mgr.GetWebhookServer().Register("/validate-openobserve-ai-v1alpha1-openobservealerttemplate",
			&webhook.Admission{
				Handler: alertTemplateValidator,
			})
		setupLog.Info("webhook registered", "path", "/validate-openobserve-ai-v1alpha1-openobservealerttemplate")

		// Setup Destination webhook
		destinationValidator := &o2webhook.DestinationValidator{
			Client: mgr.GetClient(),
		}
		if err := destinationValidator.InjectDecoder(decoder); err != nil {
			setupLog.Error(err, "unable to inject decoder into destination validator")
			os.Exit(1)
		}
		mgr.GetWebhookServer().Register("/validate-openobserve-ai-v1alpha1-openobservedestination",
			&webhook.Admission{
				Handler: destinationValidator,
			})
		setupLog.Info("webhook registered", "path", "/validate-openobserve-ai-v1alpha1-openobservedestination")

		folderValidator := &o2webhook.FolderValidator{Client: mgr.GetClient()}
		if err := folderValidator.InjectDecoder(decoder); err != nil {
			setupLog.Error(err, "unable to inject decoder into folder validator")
			os.Exit(1)
		}
		mgr.GetWebhookServer().Register("/validate-openobserve-ai-v1alpha1-openobservefolder", &webhook.Admission{Handler: folderValidator})
		setupLog.Info("webhook registered", "path", "/validate-openobserve-ai-v1alpha1-openobservefolder")

		streamValidator := &o2webhook.StreamValidator{Client: mgr.GetClient()}
		if err := streamValidator.InjectDecoder(decoder); err != nil {
			setupLog.Error(err, "unable to inject decoder into stream validator")
			os.Exit(1)
		}
		mgr.GetWebhookServer().Register("/validate-openobserve-ai-v1alpha1-openobservestream", &webhook.Admission{Handler: streamValidator})
		setupLog.Info("webhook registered", "path", "/validate-openobserve-ai-v1alpha1-openobservestream")

		savedViewValidator := &o2webhook.SavedViewValidator{Client: mgr.GetClient()}
		if err := savedViewValidator.InjectDecoder(decoder); err != nil {
			setupLog.Error(err, "unable to inject decoder into saved view validator")
			os.Exit(1)
		}
		mgr.GetWebhookServer().Register("/validate-openobserve-ai-v1alpha1-openobservesavedview", &webhook.Admission{Handler: savedViewValidator})
		setupLog.Info("webhook registered", "path", "/validate-openobserve-ai-v1alpha1-openobservesavedview")

		compositeAlertValidator := &o2webhook.CompositeAlertValidator{Client: mgr.GetClient()}
		if err := compositeAlertValidator.InjectDecoder(decoder); err != nil {
			setupLog.Error(err, "unable to inject decoder into composite alert validator")
			os.Exit(1)
		}
		mgr.GetWebhookServer().Register("/validate-openobserve-ai-v1alpha1-openobservecompositealert", &webhook.Admission{Handler: compositeAlertValidator})
		setupLog.Info("webhook registered", "path", "/validate-openobserve-ai-v1alpha1-openobservecompositealert")

		sloValidator := &o2webhook.SLOValidator{Client: mgr.GetClient()}
		if err := sloValidator.InjectDecoder(decoder); err != nil {
			setupLog.Error(err, "unable to inject decoder into SLO validator")
			os.Exit(1)
		}
		mgr.GetWebhookServer().Register("/validate-openobserve-ai-v1alpha1-openobserveslo", &webhook.Admission{Handler: sloValidator})
		setupLog.Info("webhook registered", "path", "/validate-openobserve-ai-v1alpha1-openobserveslo")

		syntheticValidator := &o2webhook.SyntheticValidator{Client: mgr.GetClient()}
		if err := syntheticValidator.InjectDecoder(decoder); err != nil {
			setupLog.Error(err, "unable to inject decoder into synthetic validator")
			os.Exit(1)
		}
		mgr.GetWebhookServer().Register("/validate-openobserve-ai-v1alpha1-openobservesynthetic", &webhook.Admission{Handler: syntheticValidator})
		setupLog.Info("webhook registered", "path", "/validate-openobserve-ai-v1alpha1-openobservesynthetic")

		for _, wh := range []struct {
			path      string
			validator *o2webhook.SpecValidator
		}{
			{"/validate-openobserve-ai-v1alpha1-openobserveanomalyalert", o2webhook.NewAnomalyAlertValidator(mgr.GetClient())},
			{"/validate-openobserve-ai-v1alpha1-openobservedowntime", o2webhook.NewDowntimeValidator(mgr.GetClient())},
			{"/validate-openobserve-ai-v1alpha1-openobserveregexpattern", o2webhook.NewRegexPatternValidator(mgr.GetClient())},
			{"/validate-openobserve-ai-v1alpha1-openobservestreampatternassociation", o2webhook.NewStreamPatternAssociationValidator(mgr.GetClient())},
			{"/validate-openobserve-ai-v1alpha1-openobserveoncallteam", o2webhook.NewOncallTeamValidator(mgr.GetClient())},
			{"/validate-openobserve-ai-v1alpha1-openobserveoncallownershiprule", o2webhook.NewOncallOwnershipRuleValidator(mgr.GetClient())},
			{"/validate-openobserve-ai-v1alpha1-openobserveincidentintegration", o2webhook.NewIncidentIntegrationValidator(mgr.GetClient())},
			{"/validate-openobserve-ai-v1alpha1-openobservestatuspage", o2webhook.NewStatusPageValidator(mgr.GetClient())},
			{"/validate-openobserve-ai-v1alpha1-openobservestatuspagedomain", o2webhook.NewStatusPageDomainValidator(mgr.GetClient())},
		} {
			if err := wh.validator.InjectDecoder(decoder); err != nil {
				setupLog.Error(err, "unable to inject decoder", "path", wh.path)
				os.Exit(1)
			}
			mgr.GetWebhookServer().Register(wh.path, &webhook.Admission{Handler: wh.validator})
			setupLog.Info("webhook registered", "path", wh.path)
		}

		// Setup Dashboard webhook
		dashboardValidator := &o2webhook.DashboardValidator{
			Client: mgr.GetClient(),
		}
		if err := dashboardValidator.InjectDecoder(decoder); err != nil {
			setupLog.Error(err, "unable to inject decoder into dashboard validator")
			os.Exit(1)
		}
		mgr.GetWebhookServer().Register("/validate-openobserve-ai-v1alpha1-openobservedashboard",
			&webhook.Admission{
				Handler: dashboardValidator,
			})
		setupLog.Info("webhook registered", "path", "/validate-openobserve-ai-v1alpha1-openobservedashboard")
	}

	// Add health checks
	if err := mgr.AddHealthzCheck("healthz", healthz.Ping); err != nil {
		setupLog.Error(err, "unable to set up health check")
		os.Exit(1)
	}
	readyCheck := healthz.Ping
	if enableWebhooks {
		// Not Ready until the webhook server serves, so a rollout or `helm install --wait` never routes admission to a pod that refuses it.
		readyCheck = mgr.GetWebhookServer().StartedChecker()
	}
	if err := mgr.AddReadyzCheck("readyz", readyCheck); err != nil {
		setupLog.Error(err, "unable to set up ready check")
		os.Exit(1)
	}

	setupLog.Info("starting manager", "webhooks", enableWebhooks)
	if err := mgr.Start(ctrl.SetupSignalHandler()); err != nil {
		setupLog.Error(err, "problem running manager")
		os.Exit(1)
	}
}

// setupPrometheusRuleBinding registers the PrometheusRuleBinding controller, watching
// PrometheusRules only when the cluster serves them at startup.
func setupPrometheusRuleBinding(mgr ctrl.Manager, concurrency int, interval time.Duration) error {
	dc, err := discovery.NewDiscoveryClientForConfig(mgr.GetConfig())
	if err != nil {
		return err
	}
	r := &o2controller.PrometheusRuleBindingReconciler{
		Client:            mgr.GetClient(),
		APIReader:         mgr.GetAPIReader(),
		Scheme:            mgr.GetScheme(),
		Recorder:          mgr.GetEventRecorderFor("prometheusrulebinding-controller"), //nolint:staticcheck // controllers use the record.EventRecorder interface
		Discovery:         dc,
		Concurrency:       concurrency,
		ReconcileInterval: interval,
		ClusterID:         clusterID(mgr),
	}
	served, err := o2controller.PrometheusRulesServed(dc)
	if err != nil {
		setupLog.Info("PrometheusRule discovery failed; relying on periodic sync", "error", err.Error())
	}
	r.WatchPrometheusRules = served
	setupLog.Info("PrometheusRuleBinding controller", "watchPrometheusRules", served, "clusterID", r.ClusterID, "interval", interval.String())
	return r.SetupWithManager(mgr)
}

// clusterID names this cluster in ownership tags: CLUSTER_NAME, else the kube-system namespace UID.
func clusterID(mgr ctrl.Manager) string {
	if name := strings.TrimSpace(os.Getenv("CLUSTER_NAME")); name != "" {
		return strings.ToLower(name)
	}
	ns := &corev1.Namespace{}
	if err := mgr.GetAPIReader().Get(context.Background(), types.NamespacedName{Name: "kube-system"}, ns); err != nil {
		setupLog.Error(err, "cannot read the kube-system namespace; set CLUSTER_NAME to scope PrometheusRuleBinding ownership")
		os.Exit(1)
	}
	return string(ns.UID)
}
