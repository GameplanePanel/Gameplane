package controller

import (
	"context"
	"log/slog"
	"os"
	"sync"

	"github.com/go-logr/logr"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/manager"

	"github.com/GameplanePanel/gameplane/addon"
	gameplanev1alpha1 "github.com/GameplanePanel/gameplane/operator/api/v1alpha1"
)

// AddonReader follows the add-on charts the operator depends on (spec 058):
// the DNS add-on, the node diagnostics add-on and, for the name of its host
// key Secret, the SFTP add-on. The chart mounts their
// presence records into the operator pod, so installing or removing one takes
// effect without a restart and without a permission on ConfigMaps.
type AddonReader struct {
	*addon.Reader
}

// NewAddonReader returns the operator's reader. An empty dir means the
// GAMEPLANE_ADDONS_DIR environment variable, then the chart's mount path.
func NewAddonReader(dir, version string, log logr.Logger) AddonReader {
	if dir == "" {
		dir = os.Getenv("GAMEPLANE_ADDONS_DIR")
	}
	logger := slog.New(logr.ToSlogHandler(log))
	return AddonReader{Reader: addon.NewReader(dir, version, logger, addon.DNS, addon.SFTP, addon.NodeDiagnostics)}
}

// dnsInstalled reports whether the DNS add-on is installed.
func (a AddonReader) dnsInstalled() bool {
	return a.Reader != nil && a.Get(addon.DNS).Usable()
}

// SFTPHostKeySecret returns the name of the SFTP host key Secret, which no
// game server may use, or "" without the SFTP add-on. The operator reads the
// name only, never the key.
func (a AddonReader) SFTPHostKeySecret() string {
	if a.Reader == nil {
		return ""
	}
	if sftp := a.Get(addon.SFTP).Record.SFTP; sftp != nil {
		return sftp.HostKeySecret
	}
	return ""
}

// NodeDiagnostics returns a function that gives the namespace and storage class
// of the node diagnostics add-on while it is installed. The namespace is checked
// against the protected ones each time it changes: a refused one is logged once
// and leaves node captures off.
func (a AddonReader) NodeDiagnostics(protected []string, log logr.Logger) func() NodeDiagnostics {
	var mu sync.Mutex
	var checked string
	var refused error
	return func() NodeDiagnostics {
		if a.Reader == nil {
			return NodeDiagnostics{}
		}
		status := a.Get(addon.NodeDiagnostics)
		if !status.Usable() || status.Record.Diagnostics == nil {
			return NodeDiagnostics{}
		}
		record := *status.Record.Diagnostics
		mu.Lock()
		defer mu.Unlock()
		if record.Namespace != checked {
			checked = record.Namespace
			if refused = ValidateNodeDiagnosticsNamespace(checked, protected); refused != nil {
				log.Error(refused, "node diagnostics add-on refused, node captures stay off", "namespace", checked)
			}
		}
		if refused != nil {
			return NodeDiagnostics{}
		}
		return NodeDiagnostics{Namespace: record.Namespace, StorageClass: record.StorageClass}
	}
}

// notifier sends one event on changes each time an add-on appears, changes or
// goes. It subscribes at once, so a change before the manager starts it, or
// before this replica leads, is not lost.
func (a AddonReader) notifier(changes chan<- event.GenericEvent) manager.Runnable {
	changed := a.Subscribe()
	return manager.RunnableFunc(func(ctx context.Context) error {
		for {
			select {
			case <-ctx.Done():
				return nil
			case <-changed:
			}
			select {
			case <-ctx.Done():
				return nil
			case changes <- event.GenericEvent{Object: &gameplanev1alpha1.GameServer{}}:
			}
		}
	})
}

// Start reads the records until ctx ends. It is a manager Runnable.
func (a AddonReader) Start(ctx context.Context) error {
	a.Run(ctx)
	return nil
}

// NeedLeaderElection is false: every replica must know which add-ons are
// installed, because every replica serves webhooks and may become leader.
func (AddonReader) NeedLeaderElection() bool { return false }
