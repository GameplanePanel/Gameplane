package controller

import (
	"context"
	"errors"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	gameplanev1alpha1 "github.com/GameplanePanel/gameplane/operator/api/v1alpha1"
)

// gatherSamples returns every sample as "name{label=value,...}" -> value.
func gatherSamples(t *testing.T, c prometheus.Collector) map[string]float64 {
	t.Helper()
	reg := prometheus.NewRegistry()
	if err := reg.Register(c); err != nil {
		t.Fatalf("register collector: %v", err)
	}
	mfs, err := reg.Gather()
	if err != nil {
		t.Fatalf("gather: %v", err)
	}
	out := map[string]float64{}
	for _, mf := range mfs {
		for _, m := range mf.GetMetric() {
			labels := make([]string, 0, len(m.GetLabel()))
			for _, l := range m.GetLabel() {
				labels = append(labels, l.GetName()+"="+l.GetValue())
			}
			sort.Strings(labels)
			out[mf.GetName()+"{"+strings.Join(labels, ",")+"}"] = m.GetGauge().GetValue()
		}
	}
	return out
}

func TestRestoreAndClusterCollectors(t *testing.T) {
	restore := func(name string, phase gameplanev1alpha1.RestorePhase) client.Object {
		return &gameplanev1alpha1.Restore{
			ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "gameplane-games"},
			Status:     gameplanev1alpha1.RestoreStatus{Phase: phase},
		}
	}
	cluster := func(name, phase string) client.Object {
		return &gameplanev1alpha1.Cluster{
			ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "gameplane-system"},
			Status:     gameplanev1alpha1.ClusterStatus{Phase: phase},
		}
	}
	cl := fake.NewClientBuilder().WithScheme(metricsScheme(t)).WithObjects(
		restore("a", gameplanev1alpha1.RestorePhaseRunning),
		restore("b", ""),
		cluster("x", "Healthy"),
		cluster("y", ""),
	).Build()

	cases := []struct {
		name, metric string
		collector    prometheus.Collector
		want         map[string]float64
	}{
		{"restores", "gameplane_restores", NewRestoreCollector(cl), map[string]float64{
			"Pending": 1, "Receiving": 0, "AwaitingConfirmation": 0, "Suspending": 0,
			"Running": 1, "Resuming": 0, "Succeeded": 0, "Failed": 0,
		}},
		{"clusters", "gameplane_clusters", NewClusterCollector(cl), map[string]float64{
			"Unknown": 1, "Healthy": 1, "Unhealthy": 0,
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := collectPhaseCounts(t, tc.collector, tc.metric, "phase")
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("phase counts:\n got %v\nwant %v", got, tc.want)
			}
		})
	}
}

func TestGameServerPhaseAndBuildInfoCollectors(t *testing.T) {
	a := gsWithPhase("a", gameplanev1alpha1.GameServerPhaseRunning)
	a.Spec.TemplateRef.Name = "minecraft"
	cl := fake.NewClientBuilder().WithScheme(metricsScheme(t)).WithObjects(a, gsWithPhase("b", "")).Build()

	cases := []struct {
		name      string
		collector prometheus.Collector
		want      map[string]float64
	}{
		{"server phase", NewGameServerPhaseCollector(cl), map[string]float64{
			"gameplane_gameserver_phase{phase=Running,server=a,server_namespace=gameplane-games,template=minecraft}": 1,
			"gameplane_gameserver_phase{phase=Pending,server=b,server_namespace=gameplane-games,template=}":          1,
		}},
		{"build info", NewBuildInfoCollector("v1.2.3"), map[string]float64{
			"gameplane_operator_build_info{version=v1.2.3}": 1,
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := gatherSamples(t, tc.collector); !reflect.DeepEqual(got, tc.want) {
				t.Errorf("samples:\n got %v\nwant %v", got, tc.want)
			}
		})
	}
}

func TestBackupScheduleCollector(t *testing.T) {
	at := func(sec int64) *metav1.Time { return &metav1.Time{Time: time.Unix(sec, 0)} }
	schedule := func(name string, suspend bool, status gameplanev1alpha1.BackupScheduleStatus) *gameplanev1alpha1.BackupSchedule {
		return &gameplanev1alpha1.BackupSchedule{
			ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "games"},
			Spec: gameplanev1alpha1.BackupScheduleSpec{
				ServerRef: gameplanev1alpha1.LocalObjectRef{Name: "srv"},
				Suspend:   suspend,
			},
			Status: status,
		}
	}
	full := gameplanev1alpha1.BackupScheduleStatus{
		LastScheduleTime: at(100), LastSuccessfulTime: at(90), NextScheduleTime: at(200),
	}
	const prefix = "gameplane_backup_schedule_"
	key := func(metric, name string) string {
		return prefix + metric + "{schedule=" + name + ",server=srv,server_namespace=games}"
	}

	cases := []struct {
		name string
		obj  *gameplanev1alpha1.BackupSchedule
		want map[string]float64
	}{
		{"all times", schedule("a", false, full), map[string]float64{
			key("last_run_timestamp_seconds", "a"):     100,
			key("last_success_timestamp_seconds", "a"): 90,
			key("next_run_timestamp_seconds", "a"):     200,
			key("suspended", "a"):                      0,
		}},
		{"suspended", schedule("b", true, full), map[string]float64{
			key("last_run_timestamp_seconds", "b"):     100,
			key("last_success_timestamp_seconds", "b"): 90,
			key("suspended", "b"):                      1,
		}},
		{"never run", schedule("c", false, gameplanev1alpha1.BackupScheduleStatus{}), map[string]float64{
			key("suspended", "c"): 0,
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cl := fake.NewClientBuilder().WithScheme(metricsScheme(t)).WithObjects(tc.obj).Build()
			if got := gatherSamples(t, NewBackupScheduleCollector(cl)); !reflect.DeepEqual(got, tc.want) {
				t.Errorf("samples:\n got %v\nwant %v", got, tc.want)
			}
		})
	}
}

// A success shows at once, although the schedule's status learns of it only at
// the next run. Backups that are not this schedule's or not restorable do not count.
func TestBackupScheduleCollectorReadsBackups(t *testing.T) {
	at := func(sec int64) *metav1.Time { return &metav1.Time{Time: time.Unix(sec, 0)} }
	backup := func(name, scheduleUID, serverUID, snapshot string, done int64) *gameplanev1alpha1.Backup {
		return &gameplanev1alpha1.Backup{
			ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "games"},
			Spec: gameplanev1alpha1.BackupSpec{Origin: &gameplanev1alpha1.BackupOrigin{
				ScheduleName: "daily", ScheduleUID: scheduleUID, ServerUID: serverUID,
			}},
			Status: gameplanev1alpha1.BackupStatus{
				Phase: gameplanev1alpha1.BackupPhaseSucceeded, CompletionTime: at(done), SnapshotID: snapshot,
			},
		}
	}
	cl := fake.NewClientBuilder().WithScheme(metricsScheme(t)).WithObjects(
		&gameplanev1alpha1.GameServer{ObjectMeta: metav1.ObjectMeta{Name: "srv", Namespace: "games", UID: "server"}},
		&gameplanev1alpha1.BackupSchedule{
			ObjectMeta: metav1.ObjectMeta{Name: "daily", Namespace: "games", UID: "schedule"},
			Spec:       gameplanev1alpha1.BackupScheduleSpec{ServerRef: gameplanev1alpha1.LocalObjectRef{Name: "srv"}},
			Status:     gameplanev1alpha1.BackupScheduleStatus{LastScheduleTime: at(100), LastSuccessfulTime: at(50)},
		},
		backup("done", "schedule", "server", "snap", 120),
		backup("no-snapshot", "schedule", "server", "", 130),
		backup("other-schedule", "old", "server", "snap", 140),
		backup("other-server", "schedule", "old", "snap", 150),
	).Build()
	got := gatherSamples(t, NewBackupScheduleCollector(cl))
	const key = "gameplane_backup_schedule_last_success_timestamp_seconds{schedule=daily,server=srv,server_namespace=games}"
	if got[key] != 120 {
		t.Errorf("last success = %v, want 120 (samples %v)", got[key], got)
	}
}

func TestFleetCollectorsSkipOnListError(t *testing.T) {
	cl := fake.NewClientBuilder().WithScheme(metricsScheme(t)).WithInterceptorFuncs(interceptor.Funcs{
		List: func(context.Context, client.WithWatch, client.ObjectList, ...client.ListOption) error {
			return errors.New("cache not ready")
		},
	}).Build()

	cases := map[string]prometheus.Collector{
		"restores":  NewRestoreCollector(cl),
		"clusters":  NewClusterCollector(cl),
		"servers":   NewGameServerPhaseCollector(cl),
		"schedules": NewBackupScheduleCollector(cl),
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			if got := gatherSamples(t, c); len(got) != 0 {
				t.Errorf("samples = %v, want none", got)
			}
		})
	}
}
