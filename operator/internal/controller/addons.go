package controller

import (
	"context"
	"log/slog"
	"os"

	"github.com/go-logr/logr"

	"github.com/GameplanePanel/gameplane/addon"
)

// AddonReader follows the add-on charts the operator depends on (spec 058):
// the DNS add-on and the node diagnostics add-on. The chart mounts their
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
	return AddonReader{Reader: addon.NewReader(dir, version, logger, addon.DNS, addon.NodeDiagnostics)}
}

// Start reads the records until ctx ends. It is a manager Runnable.
func (a AddonReader) Start(ctx context.Context) error {
	a.Run(ctx)
	return nil
}

// NeedLeaderElection is false: every replica must know which add-ons are
// installed, because every replica serves webhooks and may become leader.
func (AddonReader) NeedLeaderElection() bool { return false }
