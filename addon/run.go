package addon

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"time"
)

// Installing from the panel (spec 058, User Story 6) goes through two
// ConfigMaps in the panel's namespace. The API writes what the main admin asked
// for into RequestConfigMap and can change nothing else; the add-on installer
// runs Helm and writes StatusConfigMap, which the API only reads.
const (
	RequestConfigMap = "gameplane-addon-requests"
	StatusConfigMap  = "gameplane-addon-installer"

	// MigrationConfigMap holds the features that an upgrade across the split
	// could not move to their add-on: one failed Run per add-on name. The main
	// chart mounts it into the API; see ReadMigration.
	MigrationConfigMap = "gameplane-addon-migration"

	// KeyInstaller holds the InstallerStatus in StatusConfigMap. The other
	// keys of both ConfigMaps are add-on names.
	KeyInstaller = "installer"

	// InstallerFresh is how old an InstallerStatus may be before the
	// installer counts as not running.
	InstallerFresh = 3 * time.Minute

	maxRequestBytes = 8 << 10
	maxRequester    = 256
)

// Action is what a run does.
type Action string

// The two actions. There is no uninstall: that stays a command.
const (
	ActionInstall Action = "install"
	ActionUpgrade Action = "upgrade"
)

// RunRequest is one entry of RequestConfigMap. It names no chart, version or
// namespace: the installer only has the seven charts of its own version.
type RunRequest struct {
	ID          string    `json:"id"`
	Action      Action    `json:"action"`
	Settings    Settings  `json:"settings,omitempty"`
	RequestedBy string    `json:"requestedBy"`
	RequestedAt time.Time `json:"requestedAt"`
}

// RunState is where a run stands.
type RunState string

// States of a run.
const (
	RunRunning   RunState = "running"
	RunSucceeded RunState = "succeeded"
	RunFailed    RunState = "failed"
)

// Run is the last run of one add-on, as the installer reports it.
type Run struct {
	ID          string     `json:"id"`
	Action      Action     `json:"action"`
	Version     string     `json:"version"`
	State       RunState   `json:"state"`
	RequestedBy string     `json:"requestedBy"`
	StartedAt   time.Time  `json:"startedAt"`
	FinishedAt  *time.Time `json:"finishedAt,omitempty"`
	// Error is the reason in Helm's words. Only a failed run has one.
	Error string `json:"error,omitempty"`
	// Attempts counts the starts: a run cut off by a restart is tried again.
	Attempts int `json:"attempts"`
}

// Manager is what an installed add-on is managed with.
type Manager string

// Managers. The panel changes an add-on only when Helm manages it (FR-038).
const (
	ManagerHelm   Manager = "helm"
	ManagerArgoCD Manager = "argocd"
	ManagerFlux   Manager = "flux"
	ManagerOther  Manager = "other"
)

// Observed is what the installer sees of one add-on in the cluster.
type Observed struct {
	Installed bool    `json:"installed"`
	Version   string  `json:"version,omitempty"`
	Manager   Manager `json:"manager,omitempty"`
	// Deployed is true when the last Helm revision ended well.
	Deployed bool `json:"deployed,omitempty"`
	// DeployedAt is when that revision ended.
	DeployedAt *time.Time `json:"deployedAt,omitempty"`
	// Settled is true when a revision has ended well since the add-on was last
	// uninstalled: it has settings, which another install would reset.
	Settled bool `json:"settled,omitempty"`
	// RecordMissing is true when Helm has the add-on but its presence record
	// is gone, so the panel cannot see it. An upgrade writes the record again.
	RecordMissing bool `json:"recordMissing,omitempty"`
}

// InstallerStatus is the KeyInstaller entry of StatusConfigMap.
type InstallerStatus struct {
	// Version is the version of the charts the installer holds.
	Version string            `json:"version"`
	SeenAt  time.Time         `json:"seenAt"`
	Addons  map[Name]Observed `json:"addons"`
}

// ErrBadRequest is returned for a request the installer must not run.
var ErrBadRequest = errors.New("invalid add-on request")

var runIDPattern = regexp.MustCompile(`^[0-9a-f]{32}$`)

// DecodeRequest reads one entry of RequestConfigMap for the add-on n and
// returns it with the Helm values its settings stand for. Everything in the
// entry is checked: whoever controls the API can write it.
func DecodeRequest(n Name, data string) (RunRequest, map[string]any, error) {
	var req RunRequest
	if len(data) > maxRequestBytes {
		return req, nil, fmt.Errorf("%w: longer than %d bytes", ErrBadRequest, maxRequestBytes)
	}
	decoder := json.NewDecoder(bytes.NewReader([]byte(data)))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&req); err != nil {
		return RunRequest{}, nil, fmt.Errorf("%w: %w", ErrBadRequest, err)
	}
	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		return RunRequest{}, nil, fmt.Errorf("%w: text after the request", ErrBadRequest)
	}
	if !runIDPattern.MatchString(req.ID) {
		return RunRequest{}, nil, fmt.Errorf("%w: id is not 32 hexadecimal digits", ErrBadRequest)
	}
	// From here on the request has an ID, so a refusal can be reported on it.
	if len(req.RequestedBy) > maxRequester {
		req.RequestedBy = ""
		return req, nil, fmt.Errorf("%w: requestedBy is too long", ErrBadRequest)
	}
	switch req.Action {
	case ActionInstall:
	case ActionUpgrade:
		if len(req.Settings) > 0 {
			return req, nil, fmt.Errorf("%w: an upgrade keeps its settings and takes none", ErrBadRequest)
		}
		if _, ok := forms[n]; !ok {
			return req, nil, fmt.Errorf("%w: %w: %q", ErrBadRequest, ErrUnknownName, n)
		}
		return req, nil, nil
	default:
		return req, nil, fmt.Errorf("%w: unknown action %q", ErrBadRequest, req.Action)
	}
	values, err := SettingValues(n, req.Settings)
	if err != nil {
		return req, nil, fmt.Errorf("%w: %w", ErrBadRequest, err)
	}
	return req, values, nil
}
