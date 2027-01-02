// Package main is the entry point for the Gameplane operator.
package main

import (
	"cmp"
	"errors"
	"flag"
	"fmt"
	"math"
	"net"
	"os"
	"strings"
	"time"

	snapshotv1 "github.com/kubernetes-csi/external-snapshotter/client/v8/apis/volumesnapshot/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/runtime"
	utilruntime "k8s.io/apimachinery/pkg/util/runtime"
	"k8s.io/apimachinery/pkg/util/validation"
	"k8s.io/client-go/kubernetes"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	_ "k8s.io/client-go/plugin/pkg/client/auth"

	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/config"
	"sigs.k8s.io/controller-runtime/pkg/healthz"
	"sigs.k8s.io/controller-runtime/pkg/log/zap"
	"sigs.k8s.io/controller-runtime/pkg/metrics"

	"github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
	gameplanev1alpha1 "github.com/GameplanePanel/gameplane/operator/api/v1alpha1"
	"github.com/GameplanePanel/gameplane/operator/internal/agent"
	"github.com/GameplanePanel/gameplane/operator/internal/controller"
	"github.com/GameplanePanel/gameplane/operator/internal/modsrc"
	"github.com/GameplanePanel/gameplane/operator/internal/secretscope"
	"github.com/GameplanePanel/gameplane/pki"
	"github.com/GameplanePanel/gameplane/pki/issuer"
	"github.com/GameplanePanel/gameplane/pki/kubestore"
)

var scheme = runtime.NewScheme()

// cidrListFlag implements flag.Value for a repeatable
// --game-ingress-from-cidr flag: each occurrence appends a CIDR to the
// list, rather than the stdlib flag package's default last-one-wins
// behavior for a flag registered more than once.
type cidrListFlag []string

func (f *cidrListFlag) String() string {
	return strings.Join(*f, ",")
}

func (f *cidrListFlag) Set(value string) error {
	*f = append(*f, value)
	return nil
}

// errUnknownAddressManager is returned for an --address-manager value outside
// the supported set. Startup fails on it rather than silently degrading to
// "none": a cluster admin who names a pool expects the request translated, and
// a typo'd flavor would otherwise leave every pool preference unapplied while
// the address manager quietly hands out default-pool addresses.
var errUnknownAddressManager = errors.New("unknown cluster address-manager flavor")

// validateAddressManager accepts only the flavors reconcileService knows how
// to translate a pool/address preference into.
func validateAddressManager(flavor string) error {
	switch flavor {
	case "metallb", "cilium", "none":
		return nil
	default:
		return fmt.Errorf("%w %q: want metallb, cilium or none", errUnknownAddressManager, flavor)
	}
}

// errInt32Range is returned by boundedInt32 when v falls outside int32's
// representable range.
var errInt32Range = errors.New("value out of int32 range")

// boundedInt32 narrows v (an int64, the type flag.Int64Var naturally
// produces) to int32, the type NetworkCaptureSpec.TTLSecondsAfterFinished
// and NetworkCaptureReconciler's retention fields use. This is the single
// int64→int32 conversion in the capture retention path — every caller of
// NetworkCaptureReconciler downstream is int32 end to end, and every other
// int64 capture flag (captureDefaultMaxDurationSeconds, captureDefaultMaxSizeBytes)
// stays int64 with no cast, passed straight to NetworkCaptureReconciler's own
// int64 fields.
//
// The literal `v > math.MaxInt32` comparison immediately guarding the
// `int32(v)` conversion below, in the same function body and straight-line
// control flow (an ordinary `return`, not a closure boundary or os.Exit),
// is the exact shape gosec's G115 SSA range analysis
// (github.com/securego/gosec/v2/analyzers/conversion_overflow.go,
// isSafeConversion → hasRangeCheck → validateRangeLimits) resolves as safe:
// it walks the dominating `if`'s branch structure and, for the
// out-of-range branch a plain `if v < 0 || v > math.MaxInt32 { return ... }`
// compiles to (two chained blocks from the `||`), confirms the narrowed
// value on the fallthrough edge satisfies dstInt.Min/dstInt.Max before
// accepting the conversion as guarded. A prior attempt guarded the same
// cast inside a closure over a captured variable; the closure's FreeVar
// indirection breaks the analyzer's SSA value identity tracking between the
// checked value and the converted one, which a real function parameter (as
// here) does not.
func boundedInt32(v int64) (int32, error) {
	if v < 0 || v > math.MaxInt32 {
		return 0, fmt.Errorf("%w: %d", errInt32Range, v)
	}
	return int32(v), nil
}

// Version is the operator build version, overridden at build time via
// -ldflags. Compared against a module bundle's gameplaneMinVersion to refuse
// modules that need a newer operator. Mirrors api/cmd and agent/cmd.
var Version = "dev"

func init() {
	utilruntime.Must(clientgoscheme.AddToScheme(scheme))
	utilruntime.Must(gameplanev1alpha1.AddToScheme(scheme))
	// CSI VolumeSnapshot types — backed by the volume-snapshot backup
	// strategy (BackupReconciler creates VolumeSnapshots; RestoreReconciler
	// reads them to seed a new server's data PVC).
	utilruntime.Must(snapshotv1.AddToScheme(scheme))
}

func main() {
	var (
		metricsAddr                      string
		probeAddr                        string
		enableLeaderElection             bool
		agentImage                       string
		agentImagePullPolicy             string
		configInitImage                  string
		resticImage                      string
		sentinelImage                    string
		tunnelFrpImage                   string
		tunnelTailscaleImage             string
		tunnelPlayitImage                string
		restrictTunnelEgress             bool
		tunnelEgressExceptCIDR           cidrListFlag
		tunnelEgressAllowCIDR            cidrListFlag
		allowedImageRegistries           cidrListFlag
		agentLogLevel                    string
		agentMaxUploadBytes              int64
		backupUploadStagingStorageClass  string
		backupExportTTL                  time.Duration
		preRestoreRecoveryPoint          bool
		preRestoreRecoveryPointKeepDays  int
		filesIdleTimeout                 time.Duration
		agentCABundle                    string
		agentClientCert                  string
		agentClientKey                   string
		agentCASecretName                string
		agentCASecretNamespace           string
		moduleNamespace                  string
		moduleConfigMapNamespace         string
		moduleLocalRoot                  string
		controlPlaneNamespace            string
		pkiNamespace                     string
		pkiCASecret                      string
		pkiCASecretNamespace             string
		pkiLifetime                      time.Duration
		pkiRenewBefore                   time.Duration
		wakeStartLimit                   int
		remoteClusters                   bool
		gameNamespaces                   string
		addressManager                   string
		metalLBNamespace                 string
		gameIngressPolicy                bool
		gameIngressFromCIDR              cidrListFlag
		gameIngressFromSelector          peerListFlag
		probeIngressPolicy               bool
		probeIngressFromCIDR             cidrListFlag
		portPoolFlags                    cidrListFlag
		portPoolTemplateFlags            cidrListFlag
		gameDataStorageClass             string
		captureEnabled                   bool
		allowImageDefaultUser            bool
		restrictedWorkloads              bool
		agentTokenExpirationSeconds      int64
		captureDefaultRetention          int64
		captureMaxRetention              int64
		captureSidecarImage              string
		captureDefaultMaxDurationSeconds int64
		captureDefaultMaxSizeBytes       int64
		backupJobBackoffLimit            int64
		backupJobActiveDeadlineSeconds   int64
		backupPreparationTimeout         time.Duration
		backupQuiesceTimeout             time.Duration
		backupCSICaptureTimeout          time.Duration
		backupHardSameNode               bool
		agentResourcesJSON               string
		gameWorkloadPolicyJSON           string
		auxiliaryWorkerPool              string
		sentinelResourcesJSON            string
		tunnelResourcesJSON              string
		tailscaleMaxSessions             int
		tailscaleUDPQueue                int
		backupResourcesJSON              string
	)
	flag.StringVar(&metricsAddr, "metrics-bind-address", ":8080", "Address the metrics endpoint binds to. It serves mTLS to the monitoring certificate, and nothing without --pki-namespace.")
	flag.StringVar(&probeAddr, "health-probe-bind-address", ":8081", "Address the probe endpoint binds to.")
	flag.BoolVar(&enableLeaderElection, "leader-elect", false, "Enable leader election.")
	flag.StringVar(&agentResourcesJSON, "agent-resources", "", "JSON ResourceRequirements for agents and config init containers; default requests 25m/64Mi, {} clears defaults.")
	flag.StringVar(&gameWorkloadPolicyJSON, "game-workload-policy", "", "JSON game worker pool and per-game resource bounds. Unset disables policy enforcement.")
	flag.StringVar(&auxiliaryWorkerPool, "auxiliary-worker-pool", "", "Exact key=value node label and matching NoSchedule taint for service wakers and relays. Defaults to the configured game worker pool.")
	flag.StringVar(&sentinelResourcesJSON, "sentinel-resources", "", "JSON ResourceRequirements for sentinels; default requests 25m/32Mi, {} clears defaults.")
	flag.IntVar(&tailscaleMaxSessions, "tailscale-max-sessions", 128, "Maximum concurrent TCP and UDP flows per Tailscale relay (1-256).")
	flag.IntVar(&tailscaleUDPQueue, "tailscale-udp-queue", 4, "Queued datagrams per UDP peer (1-16). Sessions times (queue + 1) must be at most 640.")
	flag.StringVar(&tunnelResourcesJSON, "tunnel-resources", "", "JSON ResourceRequirements for tunnel relays; default requests 25m/64Mi, {} clears defaults.")
	flag.StringVar(&backupResourcesJSON, "backup-resources", "", "JSON ResourceRequirements for restic backup/init, restore and cleanup workers; default backup/restore requests 100m/128Mi, {} clears defaults.")
	flag.StringVar(&agentImage, "agent-image", "ghcr.io/gameplanepanel/gameplane/agent:dev",
		"Image to use for the Gameplane agent sidecar injected into game pods.")
	componentImagePullPolicies := make(map[string]corev1.PullPolicy)
	flag.Func("always-pull-image", "Always pull this exact Gameplane component image reference. Repeatable.", func(image string) error {
		componentImagePullPolicies[image] = corev1.PullAlways
		return nil
	})
	flag.StringVar(&agentImagePullPolicy, "agent-image-pull-policy", "",
		"ImagePullPolicy for the agent sidecar container (Always, IfNotPresent, or Never). "+
			"Empty (default) leaves it unset so Kubernetes applies its usual default, preserving "+
			"today's behavior. Set explicitly when --agent-image tracks a floating tag (e.g. :edge): "+
			"Kubernetes defaults ImagePullPolicy to IfNotPresent for any non-\":latest\" tag, so without "+
			"this flag a node reuses whatever agent image it already cached and game pods run a stale "+
			"agent indefinitely.")
	flag.StringVar(&configInitImage, "config-init-image", controller.DefaultConfigInitImage,
		"Image for the init container that copies rendered config files onto the data volume. "+
			"Point at a private registry mirror for air-gapped installs.")
	flag.StringVar(&resticImage, "restic-image", controller.DefaultResticImage,
		"Image for the restic backup/restore Jobs. "+
			"Point at a private registry mirror for air-gapped installs.")
	flag.Int64Var(&backupJobBackoffLimit, "backup-job-backoff-limit", int64(controller.DefaultBackupJobBackoffLimit),
		"BackoffLimit for the restic backup and restore Jobs (retries before the Job is marked Failed). Must be >= 0. Defaults to 2.")
	flag.Int64Var(&backupJobActiveDeadlineSeconds, "backup-job-active-deadline-seconds", controller.DefaultBackupJobActiveDeadlineSeconds,
		"ActiveDeadlineSeconds for the restic backup and restore Jobs. Must be > 0. Defaults to 86400 (24 hours).")
	flag.DurationVar(&backupPreparationTimeout, "backup-preparation-timeout", controller.DefaultBackupPreparationTimeout, "Maximum worker preparation time before copy authorization; must be positive.")
	flag.DurationVar(&backupQuiesceTimeout, "backup-quiesce-timeout", controller.DefaultBackupQuiesceTimeout, "Maximum live quiesced Restic copy duration; expiry cancels and drains workers before save-on.")
	flag.DurationVar(&backupCSICaptureTimeout, "backup-csi-capture-timeout", controller.DefaultBackupCSICaptureTimeout, "Maximum CSI capture duration before invalidation and save-on; must be positive.")
	flag.BoolVar(&backupHardSameNode, "backup-hard-same-node", false, "Require Restic workers on the observed game node instead of the default preferred placement.")
	flag.StringVar(&sentinelImage, "sentinel-image", controller.DefaultSentinelImage,
		"Image for the wake sentinel pod that holds advertised ports while a server is asleep. "+
			"Point at a private registry mirror for air-gapped installs.")
	flag.StringVar(&tunnelFrpImage, "tunnel-frp-image", controller.DefaultTunnelFrpImage,
		"Image for the frp tunnel relay pod that routes players through an frp server. "+
			"Point at a private registry mirror for air-gapped installs.")
	flag.StringVar(&tunnelTailscaleImage, "tunnel-tailscale-image", controller.DefaultTunnelTailscaleImage,
		"Image for the Tailscale tunnel relay pod that routes players through a Tailscale tailnet. "+
			"Point at a private registry mirror for air-gapped installs.")
	flag.BoolVar(&restrictTunnelEgress, "restrict-tunnel-egress", false,
		"Only grant tunnel egress to this server's advertised backend ports; administrators supply provider egress policies.")
	flag.Var(&tunnelEgressExceptCIDR, "tunnel-egress-except-cidr",
		"Range a tunnel relay may not dial on its provider ports without --restrict-tunnel-egress. Repeatable. Defaults to "+
			"10.0.0.0/8, 172.16.0.0/12, 192.168.0.0/16, 169.254.0.0/16, fc00::/7 and fe80::/10 when not supplied.")
	flag.Var(&tunnelEgressAllowCIDR, "tunnel-egress-allow-cidr",
		"Private range a tunnel relay may dial on its provider ports anyway (a LAN frp server reached by hostname). Repeatable.")
	flag.Var(&allowedImageRegistries, "allowed-image-registry",
		"Registry host or host/path prefix the game and agent images of a GameServer may use (spec.image override, template and version images, template agent image). Repeatable. Unset leaves images unrestricted.")
	flag.StringVar(&tunnelPlayitImage, "tunnel-playit-image", controller.DefaultTunnelPlayitImage,
		"Image for the Playit tunnel relay pod that routes players through a Playit tunnel. "+
			"Point at a private registry mirror for air-gapped installs.")
	flag.BoolVar(&allowImageDefaultUser, "allow-image-default-user", false,
		"With --restricted-workloads, run a game whose template and server set no run-as user as its image's default user, which may be root, instead of refusing it")
	flag.BoolVar(&restrictedWorkloads, "restricted-workloads", false, "Require compatible nonroot templates and render Restricted game workloads")
	flag.Int64Var(&agentTokenExpirationSeconds, "agent-token-expiration-seconds", 3600, "Projected agent token lifetime (600-3600 seconds)")
	flag.BoolVar(&captureEnabled, "capture-enabled", false,
		"Enable the network capture feature cluster-wide. When false (the default), "+
			"the capture capability is disabled and cannot be enabled per-GameServer.")
	flag.Int64Var(&captureDefaultRetention, "capture-default-retention-seconds", 86400,
		"Default retention period for completed network captures, in seconds. "+
			"Defaults to 86400 (24 hours). Applies when a GameServer's spec.capture.retentionSeconds is not set.")
	flag.Int64Var(&captureMaxRetention, "capture-max-retention-seconds", 604800,
		"Maximum retention period for network captures, in seconds. "+
			"Defaults to 604800 (7 days). Clamps any higher retention request to this value.")
	flag.StringVar(&captureSidecarImage, "capture-sidecar-image", controller.DefaultCaptureSidecarImage,
		"Image for the network capture sidecar container injected when capture is enabled on a GameServer. "+
			"Point at a private registry mirror for air-gapped installs.")
	flag.Int64Var(&captureDefaultMaxDurationSeconds, "capture-default-max-duration-seconds", 300,
		"Default maximum duration for a single network capture, in seconds. "+
			"A capture requested without an explicit maxDuration uses this limit; the sidecar stops the capture "+
			"automatically when the duration is reached. Defaults to 300 (5 minutes).")
	flag.Int64Var(&captureDefaultMaxSizeBytes, "capture-default-max-size-bytes", 5368709120,
		"Default maximum size for a single network capture file, in bytes. "+
			"A capture requested without an explicit maxSize uses this limit; the sidecar stops the capture "+
			"automatically when the file reaches this size. Defaults to 5368709120 (5 GiB).")
	flag.StringVar(&agentLogLevel, "agent-log-level", "",
		"Log level (debug, info, warn, or error) injected into agent sidecars as GAMEPLANE_LOG_LEVEL. "+
			"Empty injects nothing (the agent defaults to info) and avoids rolling existing pods.")
	flag.DurationVar(&filesIdleTimeout, "files-idle-timeout", controller.DefaultFilesIdleTimeout,
		"Remove a stopped server's file-only pod after this long without a file operation; must be positive.")
	flag.Int64Var(&agentMaxUploadBytes, "agent-max-upload-bytes", 0,
		"Per-upload size limit passed to every agent as --max-upload-bytes; 0 keeps the agent default (20 GiB).")
	flag.StringVar(&backupUploadStagingStorageClass, "backup-upload-staging-storage-class", "",
		"StorageClass for the temporary volume a backup upload restore is unpacked on; empty uses the cluster default class.")
	flag.BoolVar(&preRestoreRecoveryPoint, "backup-pre-restore-recovery-point", true,
		"Take a restic snapshot of a server's current data before a restore overwrites it; upload restores take one only when the server's backup repository or the namespace's backup destination is usable.")
	flag.IntVar(&preRestoreRecoveryPointKeepDays, "backup-pre-restore-recovery-point-keep-days", controller.DefaultPreRestoreRecoveryPointKeepDays,
		"Days a pre-restore recovery point is kept before the operator forgets it from the repository; 0 keeps them.")
	flag.DurationVar(&backupExportTTL, "backup-export-ttl", time.Hour,
		"Lifetime of one backup download worker; must be between 1m and 24h.")
	flag.StringVar(&moduleNamespace, "module-namespace", "gameplane-system",
		"Namespace where ModuleSource credential Secrets live.")
	flag.StringVar(&moduleConfigMapNamespace, "module-configmap-namespace", "",
		"Namespace for uploaded module bundles and translations (defaults to --module-namespace).")
	flag.StringVar(&gameNamespaces, "game-namespaces", "gameplane-games",
		"Comma-separated managed game namespaces whose Secrets the operator may cache. Must be nonempty; changes require matching namespace RBAC and an operator restart.")
	flag.StringVar(&moduleLocalRoot, "module-local-root", "",
		"Base directory that local-type ModuleSources resolve their paths under. Empty disables local sources.")
	flag.StringVar(&agentCABundle, "agent-ca-bundle", "",
		"CA bundle that signs agent server certs (for operator → agent calls).")
	flag.StringVar(&agentClientCert, "agent-client-cert", "",
		"Client cert presented when calling the agent over mTLS.")
	flag.StringVar(&agentClientKey, "agent-client-key", "",
		"Client key for the agent client cert.")
	flag.StringVar(&agentCASecretName, "agent-ca-secret-name", "gameplane-agent-ca",
		"Name of the Secret holding the agent CA cert+key used to sign per-GameServer agent server certs.")
	flag.StringVar(&agentCASecretNamespace, "agent-ca-secret-namespace", "gameplane-system",
		"Namespace of the agent CA Secret.")
	controlPlaneNamespaceDefault := os.Getenv("POD_NAMESPACE")
	if controlPlaneNamespaceDefault == "" {
		controlPlaneNamespaceDefault = "gameplane-system"
	}
	flag.StringVar(&pkiNamespace, "pki-namespace", "",
		"Release namespace of the certificate issuer (gameplane-pki), whose CA signs the certificates of game servers. Empty uses the agent CA only.")
	flag.StringVar(&pkiCASecret, "pki-ca-secret-name", "",
		"Secret with your own CA (ca.crt, ca.key). Empty is the one the issuer creates.")
	flag.StringVar(&pkiCASecretNamespace, "pki-ca-secret-namespace", "",
		"Namespace of --pki-ca-secret-name. Empty is --pki-namespace.")
	flag.DurationVar(&pkiLifetime, "pki-certificate-lifetime", pki.DefaultLifetime, "How long an issued certificate is valid.")
	flag.DurationVar(&pkiRenewBefore, "pki-renew-before", pki.DefaultRenewBefore,
		"Time left at which a certificate is renewed. At most half the lifetime.")
	flag.StringVar(&controlPlaneNamespace, "control-plane-namespace", controlPlaneNamespaceDefault,
		"Namespace where registered cluster kubeconfig Secrets are stored.")
	flag.IntVar(&wakeStartLimit, "wake-start-limit", 0, "Maximum concurrent idle cold starts across the fleet; zero disables admission.")
	flag.BoolVar(&remoteClusters, "remote-clusters", true, "watch registered clusters and their kubeconfig credentials")
	addressManagerDefault := os.Getenv("GAMEPLANE_ADDRESS_MANAGER")
	if addressManagerDefault == "" {
		addressManagerDefault = "none"
	}
	flag.StringVar(&addressManager, "address-manager", addressManagerDefault,
		"Cluster load-balancer address manager (metallb, cilium, or none) the operator translates a "+
			"GameServer's spec.networking.addressPool/address preference for. metallb writes the "+
			"metallb.io annotations; cilium writes the gameplane.local/lb-pool label plus the "+
			"lbipam.cilium.io/ips annotation. none (the default) mutates no Service and instead reports "+
			"the unhonored request on the GameServer's AddressAssignment condition, so a pool preference "+
			"never silently falls back to the default pool. Also settable as GAMEPLANE_ADDRESS_MANAGER.")
	flag.StringVar(&metalLBNamespace, "metallb-namespace", "metallb-system",
		"Namespace MetalLB's IPAddressPool custom resources (metallb.io/v1beta1, namespaced) live in. "+
			"Only used when --address-manager=metallb: the operator GETs a requested pool directly there "+
			"to report PoolNotFound without waiting for a MetalLB event. \"metallb-system\" is MetalLB's "+
			"own install convention, not a contract, hence configurable.")
	flag.BoolVar(&gameIngressPolicy, "game-ingress-policy", true,
		"Reconcile a per-GameServer ingress NetworkPolicy admitting player traffic to the template's "+
			"advertised ports. When false, the operator ensures the policy is absent instead of merely "+
			"skipping it, so toggling this off converges existing GameServers.")
	flag.Var(&gameIngressFromCIDR, "game-ingress-from-cidr",
		"Source CIDR admitted to advertised game ports by the ingress NetworkPolicy. Repeatable. "+
			"Defaults to 0.0.0.0/0 (games are meant to be publicly reachable) when not supplied.")
	flag.Var(&gameIngressFromSelector, "game-ingress-from-selector",
		"In-cluster peer admitted to advertised game ports by the ingress NetworkPolicy, such as a gateway "+
			"that forwards players: a NetworkPolicyPeer as JSON, with a namespaceSelector and a podSelector "+
			"that are not empty. Repeatable.")
	flag.BoolVar(&probeIngressPolicy, "probe-ingress-policy", false,
		"Reconcile a per-GameServer NetworkPolicy admitting kubelet probes to the game container's "+
			"probe ports only. When false, the operator ensures the policy is absent.")
	flag.Var(&portPoolFlags, "port-pool",
		"A port pool, <pool>=<first>-<last>: a range of Service ports on one shared endpoint, such as a "+
			"relay or port-forwarding edge, that its servers share without collisions. Repeatable.")
	flag.Var(&portPoolTemplateFlags, "port-pool-template",
		"<template>=<pool>: the template's servers get Service ports from the pool, a contiguous block "+
			"each. Repeatable; a template draws from at most one pool.")
	templateHostnames := templateHostnameMap{}
	flag.Func("template-hostname", "Default player-facing hostname for a game template (<template>=<hostname>). Repeatable.", templateHostnames.set)
	flag.Var(&probeIngressFromCIDR, "probe-ingress-from-cidr",
		"Kubelet source CIDR admitted by the probe NetworkPolicy. Repeatable. Defaults to "+
			"10.0.0.0/8, 172.16.0.0/12, 192.168.0.0/16 and 169.254.0.0/16 when not supplied.")
	flag.StringVar(&gameDataStorageClass, "game-data-storage-class", os.Getenv("GAMEPLANE_GAME_DATA_STORAGE_CLASS"),
		"StorageClass for game server data volumes (GameServer spec.storage.storageClassName). "+
			"Empty (default) uses the cluster's default StorageClass. "+
			"Applies when a GameServer does not explicitly set spec.storage.storageClassName.")

	opts := zap.Options{Development: true}
	opts.BindFlags(flag.CommandLine)
	flag.Parse()
	if filesIdleTimeout <= 0 {
		fmt.Fprintln(os.Stderr, "--files-idle-timeout must be positive")
		os.Exit(1)
	}
	if agentMaxUploadBytes < 0 {
		fmt.Fprintln(os.Stderr, "--agent-max-upload-bytes must not be negative")
		os.Exit(1)
	}
	if backupExportTTL < time.Minute || backupExportTTL > 24*time.Hour {
		fmt.Fprintln(os.Stderr, "--backup-export-ttl must be between 1m and 24h")
		os.Exit(1)
	}
	if preRestoreRecoveryPointKeepDays < 0 || preRestoreRecoveryPointKeepDays > controller.MaxPreRestoreRecoveryPointKeepDays {
		fmt.Fprintf(os.Stderr, "--backup-pre-restore-recovery-point-keep-days must be between 0 and %d\n", controller.MaxPreRestoreRecoveryPointKeepDays)
		os.Exit(1)
	}
	if wakeStartLimit < 0 || wakeStartLimit > 128 {
		fmt.Fprintln(os.Stderr, "--wake-start-limit must be between 0 and 128")
		os.Exit(1)
	}
	if agentTokenExpirationSeconds < 600 || agentTokenExpirationSeconds > 3600 {
		fmt.Fprintln(os.Stderr, "agent-token-expiration-seconds must be between 600 and 3600")
		os.Exit(1)
	}
	moduleConfigMapNamespace = cmp.Or(moduleConfigMapNamespace, moduleNamespace)
	if problems := validation.IsDNS1123Label(moduleConfigMapNamespace); len(problems) != 0 {
		fmt.Fprintln(os.Stderr, "invalid --module-configmap-namespace:", strings.Join(problems, "; "))
		os.Exit(1)
	}
	protectedNamespaces := append(strings.Split(gameNamespaces, ","), controlPlaneNamespace, agentCASecretNamespace, moduleNamespace, moduleConfigMapNamespace)
	// A configured credential namespace may differ from the actual operator
	// deployment namespace. Neither may host privileged diagnostic workers.
	if podNamespace := os.Getenv("POD_NAMESPACE"); podNamespace != "" {
		protectedNamespaces = append(protectedNamespaces, podNamespace)
	}

	ctrl.SetLogger(zap.New(zap.UseFlagOptions(&opts)))
	setupLog := ctrl.Log.WithName("setup")

	gameWorkloadPolicy, err := controller.ParseGameWorkloadPolicy(gameWorkloadPolicyJSON)
	if err != nil {
		setupLog.Error(err, "invalid --game-workload-policy")
		os.Exit(1)
	}
	auxiliaryPool, err := controller.ParseAuxiliaryWorkerPool(auxiliaryWorkerPool)
	if err != nil {
		setupLog.Error(err, "invalid --auxiliary-worker-pool")
		os.Exit(1)
	}
	agentResources, err := controller.ParseAuxiliaryResources(agentResourcesJSON)
	if err != nil {
		setupLog.Error(err, "invalid --agent-resources")
		os.Exit(1)
	}
	sentinelResources, err := controller.ParseAuxiliaryResources(sentinelResourcesJSON)
	if err != nil {
		setupLog.Error(err, "invalid --sentinel-resources")
		os.Exit(1)
	}
	if tailscaleMaxSessions < 1 || tailscaleMaxSessions > 256 || tailscaleUDPQueue < 1 || tailscaleUDPQueue > 16 || tailscaleMaxSessions*(tailscaleUDPQueue+1) > 640 {
		fmt.Fprintln(os.Stderr, "invalid Tailscale forwarding limits: need 1-256 sessions, queue 1-16, sessions * (queue + 1) <= 640")
		os.Exit(1)
	}
	tunnelResources, err := controller.ParseAuxiliaryResources(tunnelResourcesJSON)
	if err != nil {
		setupLog.Error(err, "invalid --tunnel-resources")
		os.Exit(1)
	}
	backupResources, err := controller.ParseAuxiliaryResources(backupResourcesJSON)
	if err != nil {
		setupLog.Error(err, "invalid --backup-resources")
		os.Exit(1)
	}
	backupJobBackoff32, err := boundedInt32(backupJobBackoffLimit) // rejects <0 and >MaxInt32
	if err != nil {
		setupLog.Error(err, "invalid --backup-job-backoff-limit value (must be >= 0)", "value", backupJobBackoffLimit)
		os.Exit(1)
	}
	if backupJobActiveDeadlineSeconds <= 0 {
		setupLog.Error(nil, "invalid --backup-job-active-deadline-seconds value (must be > 0)", "value", backupJobActiveDeadlineSeconds)
		os.Exit(1)
	}
	if backupPreparationTimeout <= 0 || backupQuiesceTimeout <= 0 || backupCSICaptureTimeout <= 0 {
		setupLog.Error(nil, "backup preparation, quiesce and CSI capture timeouts must be positive")
		os.Exit(1)
	}

	// Validate capture retention flags while they are still the int64 type
	// flag.Int64Var naturally produces. The minimum of 60 seconds aligns with
	// the CRD's own validation. The maximum of 604800 (7 days) is the
	// ratified ceiling — comfortably inside int32, so the boundedInt32 calls
	// just below (which narrow to the type NetworkCaptureReconciler actually
	// uses) cannot fail in practice, but check the error anyway.
	const captureRetentionMin int64 = 60
	const captureRetentionMax int64 = 604800

	if captureDefaultRetention < captureRetentionMin || captureDefaultRetention > captureRetentionMax {
		setupLog.Error(nil, "invalid --capture-default-retention-seconds value",
			"value", captureDefaultRetention, "min", captureRetentionMin, "max", captureRetentionMax)
		os.Exit(1)
	}

	if captureMaxRetention < captureRetentionMin || captureMaxRetention > captureRetentionMax {
		setupLog.Error(nil, "invalid --capture-max-retention-seconds value",
			"value", captureMaxRetention, "min", captureRetentionMin, "max", captureRetentionMax)
		os.Exit(1)
	}

	// Narrow to int32 once here, for NetworkCaptureReconciler's int32 fields
	// (see boundedInt32's doc comment for why this exact shape satisfies
	// gosec G115). captureRetentionMax above (604800) is already well
	// within int32 range, so these calls cannot fail given the bounds
	// checks just above — but boundedInt32 reports the error rather than
	// silently wrapping, on the off chance the bounds check above is ever
	// relaxed without updating this cast.
	captureDefaultRetention32, err := boundedInt32(captureDefaultRetention)
	if err != nil {
		setupLog.Error(err, "--capture-default-retention-seconds does not fit in int32",
			"value", captureDefaultRetention)
		os.Exit(1)
	}
	captureMaxRetention32, err := boundedInt32(captureMaxRetention)
	if err != nil {
		setupLog.Error(err, "--capture-max-retention-seconds does not fit in int32",
			"value", captureMaxRetention)
		os.Exit(1)
	}

	if captureDefaultRetention > captureMaxRetention {
		setupLog.Error(nil, "--capture-default-retention-seconds cannot exceed --capture-max-retention-seconds",
			"default", captureDefaultRetention, "max", captureMaxRetention)
		os.Exit(1)
	}

	if err := validateAddressManager(addressManager); err != nil {
		setupLog.Error(err, "invalid --address-manager value")
		os.Exit(1)
	}
	portPools, err := controller.ParsePortPools(portPoolFlags, portPoolTemplateFlags)
	if err != nil {
		setupLog.Error(err, "invalid --port-pool value")
		os.Exit(1)
	}

	// Games are meant to be publicly reachable, so an unset
	// --game-ingress-from-cidr defaults to wide-open rather than an empty
	// (and therefore permission-less) list.
	if len(gameIngressFromCIDR) == 0 {
		gameIngressFromCIDR = cidrListFlag{"0.0.0.0/0"}
	}
	for i, cidr := range gameIngressFromCIDR {
		_, ipnet, err := net.ParseCIDR(cidr)
		if err != nil {
			setupLog.Error(err, "invalid --game-ingress-from-cidr value", "cidr", cidr)
			os.Exit(1)
		}
		// ParseCIDR succeeds even when the address has host bits set (e.g.
		// "10.0.0.1/8"), returning the parsed network alongside it — use
		// that canonical form (e.g. "10.0.0.0/8") rather than the raw flag
		// value, so IPBlock.CIDR never carries host bits the apiserver
		// might reject or interpret surprisingly.
		gameIngressFromCIDR[i] = ipnet.String()
	}
	if len(probeIngressFromCIDR) == 0 {
		probeIngressFromCIDR = cidrListFlag{"10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16", "169.254.0.0/16"}
	}
	for i, cidr := range probeIngressFromCIDR {
		_, ipnet, err := net.ParseCIDR(cidr)
		if err != nil {
			setupLog.Error(err, "invalid --probe-ingress-from-cidr value", "cidr", cidr)
			os.Exit(1)
		}
		probeIngressFromCIDR[i] = ipnet.String()
	}

	for _, list := range []struct {
		name  string
		cidrs cidrListFlag
	}{{"--tunnel-egress-except-cidr", tunnelEgressExceptCIDR}, {"--tunnel-egress-allow-cidr", tunnelEgressAllowCIDR}} {
		for i, cidr := range list.cidrs {
			_, ipnet, err := net.ParseCIDR(cidr)
			if err != nil {
				setupLog.Error(err, "invalid "+list.name+" value", "cidr", cidr)
				os.Exit(1)
			}
			list.cidrs[i] = ipnet.String()
		}
	}

	secretNamespaces := []string{agentCASecretNamespace, moduleNamespace}
	if remoteClusters {
		secretNamespaces = append(secretNamespaces, controlPlaneNamespace)
	}
	secretCache, err := secretscope.CacheOptions(gameNamespaces, secretNamespaces...)
	if err != nil {
		setupLog.Error(err, "invalid Secret namespace configuration")
		os.Exit(1)
	}

	if pkiNamespace == "" {
		metricsAddr = "0" // Without a certificate there is no metrics port.
	}
	// Set below: reading the certificate needs the manager's own client.
	var operatorCertificate pki.Source
	mgr, err := ctrl.NewManager(ctrl.GetConfigOrDie(), ctrl.Options{
		Scheme:                 scheme,
		Cache:                  secretCache,
		Metrics:                metricsOptions(metricsAddr, pki.SourceFunc(func() (pki.Material, error) { return operatorCertificate.Load() })),
		HealthProbeBindAddress: probeAddr,
		LeaderElection:         enableLeaderElection,
		LeaderElectionID:       "gameplane-operator.gameplane.local",
		// On a resource-constrained node (the homelab target, and the CI
		// runner) a hammered apiserver can push an informer's initial sync —
		// e.g. the backup controller's VolumeSnapshot watch — past the default
		// 2m CacheSyncTimeout. The manager then exits ("problem running
		// manager: failed to wait for ... caches to sync") and crash-loops,
		// stalling all reconciliation. A larger window lets it ride out the
		// slowness and start cleanly.
		Controller: config.Controller{CacheSyncTimeout: 5 * time.Minute},
	})
	if err != nil {
		setupLog.Error(err, "unable to create manager")
		os.Exit(1)
	}

	var (
		agentClient         *agent.Client
		installCertificates *controller.InstallCertificates
	)
	if pkiNamespace == "" {
		agentClient, err = agent.New(agent.Config{CABundle: agentCABundle, ClientCert: agentClientCert, ClientKey: agentClientKey})
		if err != nil {
			setupLog.Error(err, "unable to build agent client")
			os.Exit(1)
		}
	} else {
		pkiSecrets := newHeldSecrets(mgr.GetAPIReader())
		operatorCertificate = ownCertificate(pkiSecrets, pkiNamespace)
		agentClient = agent.NewWithCaller(pki.ServerCaller{
			Source: operatorCertificate,
			Legacy: legacyCertificate(agentClientCert, agentClientKey, agentCABundle),
		})
		installCertificates = &controller.InstallCertificates{
			Reader:    pkiSecrets,
			Namespace: cmp.Or(pkiCASecretNamespace, pkiNamespace), Name: cmp.Or(pkiCASecret, issuer.CASecret),
			Lifetime: pkiLifetime, RenewBefore: pkiRenewBefore,
			Namespaces: strings.Split(gameNamespaces, ","),
		}
		pkiClient, err := kubernetes.NewForConfigAndClient(mgr.GetConfig(), mgr.GetHTTPClient())
		if err != nil {
			setupLog.Error(err, "unable to build the client for certificate reports")
			os.Exit(1)
		}
		installCertificates.Publisher = kubestore.New(pkiClient, pkiNamespace)
	}

	// Read once before anything reconciles: a server must not look as if the DNS
	// add-on were gone for the first seconds after an operator restart.
	addons := controller.NewAddonReader("", Version, ctrl.Log.WithName("addons"))
	addons.Refresh()
	serveraccess.FollowSFTPHostKeySecret(addons.SFTPHostKeySecret)
	nodeDiagnostics := addons.NodeDiagnostics(protectedNamespaces, ctrl.Log.WithName("addons"))

	if err := (&controller.GameServerReconciler{
		Client:                  mgr.GetClient(),
		APIReader:               mgr.GetAPIReader(),
		Scheme:                  mgr.GetScheme(),
		Addons:                  addons,
		AgentImage:              agentImage,
		AgentResources:          agentResources,
		SentinelResources:       sentinelResources,
		TunnelResources:         tunnelResources,
		TailscaleMaxSessions:    tailscaleMaxSessions,
		TailscaleUDPQueue:       tailscaleUDPQueue,
		AgentImagePullPolicy:    agentImagePullPolicy,
		ImagePullPolicies:       componentImagePullPolicies,
		ConfigInitImage:         configInitImage,
		SentinelImage:           sentinelImage,
		TunnelFrpImage:          tunnelFrpImage,
		TunnelTailscaleImage:    tunnelTailscaleImage,
		TunnelPlayitImage:       tunnelPlayitImage,
		RestrictTunnelEgress:    restrictTunnelEgress,
		TunnelEgressExceptCIDRs: tunnelEgressExceptCIDR,
		TunnelEgressAllowCIDRs:  tunnelEgressAllowCIDR,
		AllowedImageRegistries:  allowedImageRegistries,
		AgentLogLevel:           agentLogLevel,
		AgentMaxUploadBytes:     agentMaxUploadBytes,
		FilesIdleTimeout:        filesIdleTimeout,
		AgentCASecretName:       agentCASecretName,
		AgentCASecretNamespace:  agentCASecretNamespace,
		InstallCertificates:     installCertificates,
		WakeStartLimit:          wakeStartLimit,
		WakeStartNamespace:      controlPlaneNamespaceDefault,
		ControlPlaneNamespace:   controlPlaneNamespace,
		EventRecorder:           mgr.GetEventRecorder("gameserver-controller"),
		AgentClient:             agentClient,
		OperationQuiescer:       agentClient,
		PodAttacher: &controller.StopAttachClient{
			Config:    mgr.GetConfig(),
			Clientset: kubernetes.NewForConfigOrDie(mgr.GetConfig()),
		},
		AddressManager:              addressManager,
		PortPools:                   portPools,
		TemplateHostnames:           templateHostnames,
		MetalLBNamespace:            metalLBNamespace,
		GameIngressPolicyEnabled:    gameIngressPolicy,
		GameIngressFromCIDRs:        gameIngressFromCIDR,
		GameIngressFromSelectors:    gameIngressFromSelector,
		ProbeIngressPolicyEnabled:   probeIngressPolicy,
		ProbeIngressFromCIDRs:       probeIngressFromCIDR,
		CaptureEnabled:              captureEnabled,
		RestrictedWorkloads:         restrictedWorkloads,
		AllowImageDefaultUser:       allowImageDefaultUser,
		GameWorkloadPolicy:          gameWorkloadPolicy,
		AuxiliaryWorkerPool:         auxiliaryPool,
		AgentTokenExpirationSeconds: agentTokenExpirationSeconds,
		NodeDiagnostics:             nodeDiagnostics,
		CaptureSidecarImage:         captureSidecarImage,
		DefaultStorageClassName:     gameDataStorageClass,
	}).SetupWithManager(mgr); err != nil {
		setupLog.Error(err, "unable to set up controller", "controller", "GameServer")
		os.Exit(1)
	}
	if err := (&controller.GameTemplateReconciler{
		Client: mgr.GetClient(),
		Scheme: mgr.GetScheme(),
	}).SetupWithManager(mgr); err != nil {
		setupLog.Error(err, "unable to set up controller", "controller", "GameTemplate")
		os.Exit(1)
	}

	// Shared so backup and recovery-point Jobs never prepare one repository at once.
	repositoryGate := &controller.RepositoryGate{}
	if err := (&controller.BackupReconciler{
		RepositoryGate:           repositoryGate,
		Client:                   mgr.GetClient(),
		Scheme:                   mgr.GetScheme(),
		Clientset:                kubernetes.NewForConfigOrDie(mgr.GetConfig()),
		AgentClient:              agentClient,
		ResticImage:              resticImage,
		AgentImage:               agentImage,
		AgentImagePullPolicy:     corev1.PullPolicy(agentImagePullPolicy),
		BackupResources:          backupResources,
		GameWorkloadPolicy:       gameWorkloadPolicy,
		JobBackoffLimit:          &backupJobBackoff32,
		JobActiveDeadlineSeconds: backupJobActiveDeadlineSeconds,
		EventRecorder:            mgr.GetEventRecorder("backup-controller"),
		PreparationTimeout:       backupPreparationTimeout,
		QuiesceTimeout:           backupQuiesceTimeout,
		CSICaptureTimeout:        backupCSICaptureTimeout,
		HardSameNode:             backupHardSameNode,
	}).SetupWithManager(mgr); err != nil {
		setupLog.Error(err, "unable to set up controller", "controller", "Backup")
		os.Exit(1)
	}
	if err := (&controller.BackupScheduleReconciler{
		Client:    mgr.GetClient(),
		APIReader: mgr.GetAPIReader(),
		Scheme:    mgr.GetScheme(),
	}).SetupWithManager(mgr); err != nil {
		setupLog.Error(err, "unable to set up controller", "controller", "BackupSchedule")
		os.Exit(1)
	}
	if err := (&controller.RestoreReconciler{
		RepositoryGate:            repositoryGate,
		Client:                    mgr.GetClient(),
		APIReader:                 mgr.GetAPIReader(),
		Scheme:                    mgr.GetScheme(),
		OperationQuiescer:         agentClient,
		ResticImage:               resticImage,
		BackupResources:           backupResources,
		GameWorkloadPolicy:        gameWorkloadPolicy,
		JobBackoffLimit:           &backupJobBackoff32,
		JobActiveDeadlineSeconds:  backupJobActiveDeadlineSeconds,
		UploadStagingStorageClass: backupUploadStagingStorageClass,
		PreRestoreRecoveryPoint:   preRestoreRecoveryPoint,
		AgentImage:                agentImage,
		AgentImagePullPolicy:      cmp.Or(componentImagePullPolicies[agentImage], corev1.PullPolicy(agentImagePullPolicy)),
		AgentCASecretName:         agentCASecretName,
		AgentCASecretNamespace:    agentCASecretNamespace,
		InstallCertificates:       installCertificates,
		EventRecorder:             mgr.GetEventRecorder("restore-controller"),
		SafetyCopyKeepDays:        preRestoreRecoveryPointKeepDays,
	}).SetupWithManager(mgr); err != nil {
		setupLog.Error(err, "unable to set up controller", "controller", "Restore")
		os.Exit(1)
	}
	// Runs even with the recovery point switched off, so recovery points taken
	// earlier are still removed after keep-days.
	if err := (&controller.RecoveryPointCleanupReconciler{
		Client:        mgr.GetClient(),
		KeepDays:      preRestoreRecoveryPointKeepDays,
		EventRecorder: mgr.GetEventRecorder("recovery-point-cleanup"),
	}).SetupWithManager(mgr); err != nil {
		setupLog.Error(err, "unable to set up controller", "controller", "RecoveryPointCleanup")
		os.Exit(1)
	}
	// Kept staging claims (spec 048) are removed after the same keep window.
	if err := (&controller.SafetyCopyCleanupReconciler{
		Client:        mgr.GetClient(),
		EventRecorder: mgr.GetEventRecorder("safety-copy-cleanup"),
	}).SetupWithManager(mgr); err != nil {
		setupLog.Error(err, "unable to set up controller", "controller", "SafetyCopyCleanup")
		os.Exit(1)
	}
	if err := (&controller.BackupExportReconciler{
		Client:                 mgr.GetClient(),
		APIReader:              mgr.GetAPIReader(),
		Scheme:                 mgr.GetScheme(),
		AgentImage:             agentImage,
		AgentImagePullPolicy:   cmp.Or(componentImagePullPolicies[agentImage], corev1.PullPolicy(agentImagePullPolicy)),
		ResticImage:            resticImage,
		BackupResources:        backupResources,
		AgentCASecretName:      agentCASecretName,
		AgentCASecretNamespace: agentCASecretNamespace,
		InstallCertificates:    installCertificates,
		DefaultTTL:             backupExportTTL,
		WriterVersion:          Version,
		Now:                    time.Now,
	}).SetupWithManager(mgr); err != nil {
		setupLog.Error(err, "unable to set up controller", "controller", "BackupExport")
		os.Exit(1)
	}

	// Network capture reconciler (manages NetworkCapture CRD lifecycle and sidecar interaction).
	captureClient := agent.NewCaptureClient(agentClient)
	if err := (&controller.NetworkCaptureReconciler{
		Client:                           mgr.GetClient(),
		Scheme:                           mgr.GetScheme(),
		SidecarClient:                    captureClient,
		APIReader:                        mgr.GetAPIReader(),
		RestrictedWorkloads:              restrictedWorkloads,
		NodeDiagnostics:                  nodeDiagnostics,
		ProtectedNamespaces:              protectedNamespaces,
		AgentCASecretName:                agentCASecretName,
		AgentCASecretNamespace:           agentCASecretNamespace,
		InstallCertificates:              installCertificates,
		CaptureEnabled:                   captureEnabled,
		CaptureSidecarImage:              captureSidecarImage,
		ImagePullPolicies:                componentImagePullPolicies,
		CaptureDefaultMaxDurationSeconds: captureDefaultMaxDurationSeconds,
		CaptureDefaultMaxSizeBytes:       captureDefaultMaxSizeBytes,
		CaptureDefaultRetentionSeconds:   captureDefaultRetention32,
		CaptureMaxRetentionSeconds:       captureMaxRetention32,
	}).SetupWithManager(mgr); err != nil {
		setupLog.Error(err, "unable to set up controller", "controller", "NetworkCapture")
		os.Exit(1)
	}

	fetchOptions := modsrc.Options{LocalRoot: moduleLocalRoot, ConfigMapNamespace: moduleConfigMapNamespace}
	if err := (&controller.ModuleSourceReconciler{
		Client:       mgr.GetClient(),
		Scheme:       mgr.GetScheme(),
		Namespace:    moduleNamespace,
		FetchOptions: fetchOptions,
	}).SetupWithManager(mgr); err != nil {
		setupLog.Error(err, "unable to set up controller", "controller", "ModuleSource")
		os.Exit(1)
	}
	if err := (&controller.ModuleReconciler{
		Client:          mgr.GetClient(),
		APIReader:       mgr.GetAPIReader(),
		Scheme:          mgr.GetScheme(),
		Namespace:       moduleNamespace,
		OperatorVersion: Version,
		FetchOptions:    fetchOptions,
		EventRecorder:   mgr.GetEventRecorder("module-controller"),
	}).SetupWithManager(mgr); err != nil {
		setupLog.Error(err, "unable to set up controller", "controller", "Module")
		os.Exit(1)
	}
	if remoteClusters {
		if err := (&controller.ClusterStatusReconciler{
			Client:    mgr.GetClient(),
			Scheme:    mgr.GetScheme(),
			Namespace: controlPlaneNamespace,
		}).SetupWithManager(mgr); err != nil {
			setupLog.Error(err, "unable to set up controller", "controller", "Cluster")
			os.Exit(1)
		}
	}

	if pkiNamespace != "" {
		if err := issuer.CheckLifetimes(pkiLifetime, pkiRenewBefore); err != nil {
			setupLog.Error(err, "invalid certificate lifetimes")
			os.Exit(1)
		}
		metrics.Registry.MustRegister(
			controller.NewPartCertificateCollector(mgr.GetAPIReader(), pkiNamespace),
			controller.NewServerCertificateCollector(mgr.GetClient()),
		)
		if err := setupLegacyReport(mgr, pkiNamespace, agentCASecretNamespace, agentCASecretName, strings.Split(gameNamespaces, ",")); err != nil {
			setupLog.Error(err, "unable to set up the report on old certificates")
			os.Exit(1)
		}
	}

	// Fleet metrics: report GameServers, Backups, Restores and schedules,
	// served on the manager's existing /metrics endpoint. The collectors read
	// the shared cache (populated by the controllers' watches above) at scrape
	// time, so registration order relative to Start doesn't matter.
	metrics.Registry.MustRegister(
		controller.NewGameServerCollector(mgr.GetClient()),
		controller.NewGameServerIdleCollector(mgr.GetClient()),
		controller.NewBackupCollector(mgr.GetClient()),
		controller.NewGameServerPhaseCollector(mgr.GetClient()),
		controller.NewRestoreCollector(mgr.GetClient()),
		controller.NewRestoreFailureCollector(mgr.GetClient()),
		controller.NewBackupScheduleCollector(mgr.GetClient()),
		controller.NewBuildInfoCollector(Version),
	)
	// Only with the Cluster watch: a list would otherwise start an informer.
	if remoteClusters {
		metrics.Registry.MustRegister(controller.NewClusterCollector(mgr.GetClient()))
	}

	if err := mgr.AddHealthzCheck("healthz", healthz.Ping); err != nil {
		setupLog.Error(err, "unable to set up health check")
		os.Exit(1)
	}
	if err := mgr.AddReadyzCheck("readyz", healthz.Ping); err != nil {
		setupLog.Error(err, "unable to set up ready check")
		os.Exit(1)
	}

	if err := mgr.Add(addons); err != nil {
		setupLog.Error(err, "unable to start the add-on reader")
		os.Exit(1)
	}

	setupLog.Info("starting manager")
	if err := mgr.Start(ctrl.SetupSignalHandler()); err != nil {
		setupLog.Error(err, "problem running manager")
		os.Exit(1)
	}
}
