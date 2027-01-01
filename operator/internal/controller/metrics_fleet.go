package controller

import (
	"cmp"
	"context"

	"github.com/prometheus/client_golang/prometheus"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	ctrllog "sigs.k8s.io/controller-runtime/pkg/log"

	gameplanev1alpha1 "github.com/GameplanePanel/gameplane/operator/api/v1alpha1"
)

// Like the phase collectors in metrics.go, these read the shared informer
// cache at scrape time and skip their samples when the list fails. The
// namespace label is server_namespace because a scrape adds its own namespace.

var allRestorePhases = []gameplanev1alpha1.RestorePhase{
	gameplanev1alpha1.RestorePhasePending,
	gameplanev1alpha1.RestorePhaseReceiving,
	gameplanev1alpha1.RestorePhaseAwaitingConfirmation,
	gameplanev1alpha1.RestorePhaseSuspending,
	gameplanev1alpha1.RestorePhaseRunning,
	gameplanev1alpha1.RestorePhaseResuming,
	gameplanev1alpha1.RestorePhaseSucceeded,
	gameplanev1alpha1.RestorePhaseFailed,
}

// clusterPhases mirrors the ClusterStatus.Phase enum.
var clusterPhases = []string{"Unknown", "Healthy", "Unhealthy"}

var restoresDesc = prometheus.NewDesc(
	"gameplane_restores",
	"Number of Restores currently in each phase, as observed by the operator.",
	[]string{"phase"}, nil,
)

var clustersDesc = prometheus.NewDesc(
	"gameplane_clusters",
	"Number of registered Clusters currently in each health phase.",
	[]string{"phase"}, nil,
)

// NewRestoreCollector counts Restores by phase.
func NewRestoreCollector(reader client.Reader) prometheus.Collector {
	return &phaseCollector{
		desc:        restoresDesc,
		logName:     "restore fleet metric",
		knownPhases: phaseStrings(allRestorePhases),
		emptyPhase:  string(gameplanev1alpha1.RestorePhasePending),
		phases: func(ctx context.Context) ([]string, error) {
			var list gameplanev1alpha1.RestoreList
			if err := reader.List(ctx, &list); err != nil {
				return nil, err
			}
			out := make([]string, len(list.Items))
			for i := range list.Items {
				out[i] = string(list.Items[i].Status.Phase)
			}
			return out, nil
		},
	}
}

var restoreLastFailureDesc = prometheus.NewDesc(
	"gameplane_restore_last_failure_timestamp_seconds",
	"Unix time the newest failed Restore of a GameServer ended.",
	[]string{"server_namespace", "server"}, nil,
)

type restoreFailureCollector struct{ reader client.Reader }

// NewRestoreFailureCollector reports when a Restore of each GameServer last
// failed. Unlike a count of failed Restores, deleting an old one cannot hide a
// new failure. A server without a failed Restore has no sample.
func NewRestoreFailureCollector(reader client.Reader) prometheus.Collector {
	return &restoreFailureCollector{reader: reader}
}

func (c *restoreFailureCollector) Describe(ch chan<- *prometheus.Desc) {
	ch <- restoreLastFailureDesc
}

func (c *restoreFailureCollector) Collect(ch chan<- prometheus.Metric) {
	var list gameplanev1alpha1.RestoreList
	if err := c.reader.List(context.Background(), &list); err != nil {
		ctrllog.Log.WithName("metrics").V(1).Info("restore failure metric: list failed", "error", err)
		return
	}
	last := make(map[client.ObjectKey]int64)
	for i := range list.Items {
		rs := &list.Items[i]
		if rs.Status.Phase != gameplanev1alpha1.RestorePhaseFailed || rs.Status.CompletionTime == nil {
			continue
		}
		key := client.ObjectKey{Namespace: rs.Namespace, Name: rs.Spec.ServerRef.Name}
		last[key] = max(last[key], rs.Status.CompletionTime.Unix())
	}
	for key, at := range last {
		ch <- prometheus.MustNewConstMetric(restoreLastFailureDesc, prometheus.GaugeValue, float64(at),
			key.Namespace, key.Name)
	}
}

// NewClusterCollector counts Clusters by health phase. Register it only when
// remote clusters are watched: the CRD and RBAC may be absent otherwise.
func NewClusterCollector(reader client.Reader) prometheus.Collector {
	return &phaseCollector{
		desc:        clustersDesc,
		logName:     "cluster fleet metric",
		knownPhases: clusterPhases,
		emptyPhase:  "Unknown",
		phases: func(ctx context.Context) ([]string, error) {
			var list gameplanev1alpha1.ClusterList
			if err := reader.List(ctx, &list); err != nil {
				return nil, err
			}
			out := make([]string, len(list.Items))
			for i := range list.Items {
				out[i] = list.Items[i].Status.Phase
			}
			return out, nil
		},
	}
}

var modulesHeldDesc = prometheus.NewDesc(
	"gameplane_modules_held",
	"Number of Modules with an update that waits for a confirmation of its release notes.",
	nil, nil,
)

type modulesHeldCollector struct{ reader client.Reader }

// NewModulesHeldCollector counts Modules with a held update.
func NewModulesHeldCollector(reader client.Reader) prometheus.Collector {
	return &modulesHeldCollector{reader: reader}
}

func (c *modulesHeldCollector) Describe(ch chan<- *prometheus.Desc) { ch <- modulesHeldDesc }

func (c *modulesHeldCollector) Collect(ch chan<- prometheus.Metric) {
	var list gameplanev1alpha1.ModuleList
	if err := c.reader.List(context.Background(), &list); err != nil {
		ctrllog.Log.WithName("metrics").V(1).Info("held modules metric: list failed", "error", err)
		return
	}
	held := 0
	for i := range list.Items {
		if list.Items[i].Status.HeldUpdate != nil {
			held++
		}
	}
	ch <- prometheus.MustNewConstMetric(modulesHeldDesc, prometheus.GaugeValue, float64(held))
}

var gameServerPhaseDesc = prometheus.NewDesc(
	"gameplane_gameserver_phase",
	"Current lifecycle phase of each GameServer; always 1.",
	[]string{"server_namespace", "server", "template", "phase"}, nil,
)

type gameServerPhaseCollector struct{ reader client.Reader }

// NewGameServerPhaseCollector reports the current phase of every GameServer.
func NewGameServerPhaseCollector(reader client.Reader) prometheus.Collector {
	return &gameServerPhaseCollector{reader: reader}
}

func (c *gameServerPhaseCollector) Describe(ch chan<- *prometheus.Desc) {
	ch <- gameServerPhaseDesc
}

func (c *gameServerPhaseCollector) Collect(ch chan<- prometheus.Metric) {
	var list gameplanev1alpha1.GameServerList
	if err := c.reader.List(context.Background(), &list); err != nil {
		ctrllog.Log.WithName("metrics").V(1).Info("gameserver phase metric: list failed", "error", err)
		return
	}
	for i := range list.Items {
		gs := &list.Items[i]
		ch <- prometheus.MustNewConstMetric(gameServerPhaseDesc, prometheus.GaugeValue, 1,
			gs.Namespace, gs.Name, gs.Spec.TemplateRef.Name,
			string(cmp.Or(gs.Status.Phase, gameplanev1alpha1.GameServerPhasePending)))
	}
}

var (
	scheduleLabels      = []string{"server_namespace", "schedule", "server"}
	scheduleLastRunDesc = prometheus.NewDesc(
		"gameplane_backup_schedule_last_run_timestamp_seconds",
		"Unix time a BackupSchedule last fired.", scheduleLabels, nil,
	)
	scheduleLastSuccessDesc = prometheus.NewDesc(
		"gameplane_backup_schedule_last_success_timestamp_seconds",
		"Unix time of a BackupSchedule's last successful Backup.", scheduleLabels, nil,
	)
	scheduleLastRunSucceededDesc = prometheus.NewDesc(
		"gameplane_backup_schedule_last_run_succeeded",
		"Whether a BackupSchedule's newest Backup succeeded (1) or not, or not yet (0).", scheduleLabels, nil,
	)
	scheduleNextRunDesc = prometheus.NewDesc(
		"gameplane_backup_schedule_next_run_timestamp_seconds",
		"Unix time a BackupSchedule fires next.", scheduleLabels, nil,
	)
	scheduleSuspendedDesc = prometheus.NewDesc(
		"gameplane_backup_schedule_suspended",
		"Whether a BackupSchedule is suspended (1) or not (0).", scheduleLabels, nil,
	)
)

type backupScheduleCollector struct{ reader client.Reader }

// NewBackupScheduleCollector reports each BackupSchedule's run times. A time
// that is unset has no sample, nor has the next run of a suspended schedule.
func NewBackupScheduleCollector(reader client.Reader) prometheus.Collector {
	return &backupScheduleCollector{reader: reader}
}

func (c *backupScheduleCollector) Describe(ch chan<- *prometheus.Desc) {
	ch <- scheduleLastRunDesc
	ch <- scheduleLastSuccessDesc
	ch <- scheduleLastRunSucceededDesc
	ch <- scheduleNextRunDesc
	ch <- scheduleSuspendedDesc
}

func (c *backupScheduleCollector) Collect(ch chan<- prometheus.Metric) {
	ctx := context.Background()
	var list gameplanev1alpha1.BackupScheduleList
	var backups gameplanev1alpha1.BackupList
	var servers gameplanev1alpha1.GameServerList
	for _, l := range []client.ObjectList{&list, &backups, &servers} {
		if err := c.reader.List(ctx, l); err != nil {
			ctrllog.Log.WithName("metrics").V(1).Info("backup schedule metric: list failed", "error", err)
			return
		}
	}
	serverUIDs := make(map[client.ObjectKey]types.UID, len(servers.Items))
	for i := range servers.Items {
		serverUIDs[client.ObjectKeyFromObject(&servers.Items[i])] = servers.Items[i].UID
	}
	bySchedule := make(map[string][]*gameplanev1alpha1.Backup)
	for i := range backups.Items {
		if b := &backups.Items[i]; b.Spec.Origin != nil {
			bySchedule[b.Spec.Origin.ScheduleUID] = append(bySchedule[b.Spec.Origin.ScheduleUID], b)
		}
	}
	for i := range list.Items {
		s := &list.Items[i]
		gauge := func(desc *prometheus.Desc, v float64) {
			ch <- prometheus.MustNewConstMetric(desc, prometheus.GaugeValue, v,
				s.Namespace, s.Name, s.Spec.ServerRef.Name)
		}
		// The reconciler notes a success only when the schedule next fires, so
		// status alone would show a healthy daily schedule as failing all day.
		last := s.Status.LastSuccessfulTime
		serverUID := serverUIDs[client.ObjectKey{Namespace: s.Namespace, Name: s.Spec.ServerRef.Name}]
		var newest *gameplanev1alpha1.Backup
		for _, b := range bySchedule[string(s.UID)] {
			if !backupFromSchedule(b, s, serverUID) {
				continue
			}
			if newest == nil || b.CreationTimestamp.After(newest.CreationTimestamp.Time) {
				newest = b
			}
			if backupRestorable(b) && (last == nil || b.Status.CompletionTime.After(last.Time)) {
				last = b.Status.CompletionTime
			}
		}
		if t := s.Status.LastScheduleTime; t != nil {
			gauge(scheduleLastRunDesc, float64(t.Unix()))
			// Judged by the newest Backup and not by the times: with overlapping
			// runs an older one can finish after the newest started or failed.
			succeeded := 0.0
			if newest != nil && backupRestorable(newest) {
				succeeded = 1
			}
			gauge(scheduleLastRunSucceededDesc, succeeded)
		}
		if last != nil {
			gauge(scheduleLastSuccessDesc, float64(last.Unix()))
		}
		suspended := 0.0
		if s.Spec.Suspend {
			suspended = 1
		} else if t := s.Status.NextScheduleTime; t != nil {
			gauge(scheduleNextRunDesc, float64(t.Unix()))
		}
		gauge(scheduleSuspendedDesc, suspended)
	}
}

// NewBuildInfoCollector reports the operator's version.
func NewBuildInfoCollector(version string) prometheus.Collector {
	return prometheus.NewGaugeFunc(prometheus.GaugeOpts{
		Name:        "gameplane_operator_build_info",
		Help:        "Operator build information; always 1.",
		ConstLabels: prometheus.Labels{"version": version},
	}, func() float64 { return 1 })
}
