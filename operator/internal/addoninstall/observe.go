package addoninstall

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/GameplanePanel/gameplane/addon"
)

const (
	argoPrefix = "argocd.argoproj.io/"
	fluxLabel  = "helm.toolkit.fluxcd.io/name"

	helmPending      = "pending-"
	helmDeployed     = "deployed"
	helmSuperseded   = "superseded"
	helmUninstalled  = "uninstalled"
	helmUninstalling = "uninstalling"

	// attemptLabel is on every Helm revision the installer makes. Helm copies
	// the labels of a revision to the next one, so a revision made by someone's
	// own command repeats the value of the one before it.
	attemptLabel = "gameplane.local/addon-attempt"

	// maxReleaseBytes bounds an unpacked Helm revision.
	maxReleaseBytes = 32 << 20
)

var secretResource = corev1.SchemeGroupVersion.WithResource("secrets")

// release is the newest Helm revision of an add-on; status is empty when
// there is none.
type release struct {
	status string
	secret metav1.PartialObjectMetadata
	// settled: a revision has ended well since the last uninstall.
	settled bool
	// ownAttempt: the installer made this revision, not someone's own command.
	ownAttempt bool
}

func (r release) pending() bool { return strings.HasPrefix(r.status, helmPending) }

// changedAt is when Helm last wrote the revision. Helm copies the time of the
// first revision to the later ones, so an older time than the revision's own
// start says nothing.
func (r release) changedAt() time.Time {
	created := r.secret.CreationTimestamp.UTC()
	if seconds, err := strconv.ParseInt(r.secret.Labels["modifiedAt"], 10, 64); err == nil {
		if modified := time.Unix(seconds, 0).UTC(); modified.After(created) {
			return modified
		}
	}
	return created
}

func (i *Installer) latestRelease(ctx context.Context, n addon.Name) (release, error) {
	// Metadata only: a release Secret holds the whole packaged chart.
	secrets, err := i.Metadata.Resource(secretResource).Namespace(i.Namespace).List(ctx, metav1.ListOptions{
		LabelSelector: "owner=helm,name=" + addon.ChartName(n),
	})
	if err != nil {
		return release{}, fmt.Errorf("list Helm releases of %s: %w", n, err)
	}
	revisions := map[int]metav1.PartialObjectMetadata{}
	for _, secret := range secrets.Items {
		if revision, err := strconv.Atoi(secret.Labels["version"]); err == nil {
			revisions[revision] = secret
		}
	}
	if len(revisions) == 0 {
		return release{}, nil
	}
	newestFirst := slices.Sorted(maps.Keys(revisions))
	slices.Reverse(newestFirst)
	newest := revisions[newestFirst[0]]
	latest := release{status: newest.Labels["status"], secret: newest}
	attempt := newest.Labels[attemptLabel]
	ours := attempt != "" && strings.HasPrefix(attempt, migrationAttempt) == i.migrating
	latest.ownAttempt = ours && !slices.ContainsFunc(newestFirst[1:], func(revision int) bool {
		return revisions[revision].Labels[attemptLabel] == attempt
	})
	for _, revision := range newestFirst {
		status := revisions[revision].Labels["status"]
		if status == helmUninstalled || status == helmUninstalling {
			break
		}
		if status == helmDeployed || status == helmSuperseded {
			latest.settled = true
			break
		}
	}
	return latest, nil
}

// observe reports one add-on as the cluster has it.
func (i *Installer) observe(ctx context.Context, n addon.Name) (addon.Observed, release, error) {
	latest, err := i.latestRelease(ctx, n)
	if err != nil {
		return addon.Observed{}, release{}, err
	}
	seen := addon.Observed{Installed: true, Deployed: latest.status == helmDeployed, Settled: latest.settled}
	if seen.Deployed {
		at := latest.changedAt()
		seen.DeployedAt = &at
	}
	record, err := i.Client.CoreV1().ConfigMaps(i.Namespace).Get(ctx, addon.RecordName(n), metav1.GetOptions{})
	switch {
	case err == nil:
		seen.Version, seen.Manager = record.Data[addon.KeyVersion], managerOf(record, latest)
		return seen, latest, nil
	case !apierrors.IsNotFound(err):
		return addon.Observed{}, release{}, fmt.Errorf("read the record of %s: %w", n, err)
	case !latest.settled:
		return addon.Observed{}, latest, nil
	}
	// Someone removed the record of an add-on that Helm still has. Only the
	// revision itself then tells the version.
	seen.RecordMissing, seen.Manager = true, addon.ManagerHelm
	if seen.Version, err = i.releasedVersion(ctx, latest.secret.Name); err != nil {
		return addon.Observed{}, release{}, err
	}
	return seen, latest, nil
}

// releasedVersion reads the chart version out of a Helm revision: Helm keeps
// it as base64 of gzipped JSON.
func (i *Installer) releasedVersion(ctx context.Context, name string) (string, error) {
	secret, err := i.Client.CoreV1().Secrets(i.Namespace).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return "", fmt.Errorf("read the Helm revision %s: %w", name, err)
	}
	packed, err := gzip.NewReader(base64.NewDecoder(base64.StdEncoding, bytes.NewReader(secret.Data["release"])))
	if err != nil {
		return "", fmt.Errorf("unpack the Helm revision %s: %w", name, err)
	}
	var stored struct {
		Chart struct {
			Metadata struct {
				Version string `json:"version"`
			} `json:"metadata"`
		} `json:"chart"`
	}
	if err := json.NewDecoder(io.LimitReader(packed, maxReleaseBytes)).Decode(&stored); err != nil {
		return "", fmt.Errorf("decode the Helm revision %s: %w", name, err)
	}
	return stored.Chart.Metadata.Version, nil
}

// managerOf tells who manages an installed add-on. Flux makes real Helm
// releases, so its label comes before the release; Argo CD applies rendered
// files and leaves no release.
func managerOf(record *corev1.ConfigMap, latest release) addon.Manager {
	if _, ok := record.Labels[fluxLabel]; ok {
		return addon.ManagerFlux
	}
	for _, set := range []map[string]string{record.Labels, record.Annotations} {
		for key := range maps.Keys(set) {
			if strings.HasPrefix(key, argoPrefix) {
				return addon.ManagerArgoCD
			}
		}
	}
	if latest.status == "" || latest.status == helmUninstalled {
		return addon.ManagerOther
	}
	return addon.ManagerHelm
}

// releaseLock removes the revision an interrupted run of the installer left
// behind, which blocks every later one. There is one installer and it runs one
// Helm per add-on, so its own unfinished revision has no Helm at work. Any
// other may be an admin's command that is still running, however old it is.
func (i *Installer) releaseLock(ctx context.Context, latest release) error {
	if !latest.pending() {
		return nil
	}
	if !latest.ownAttempt {
		return fmt.Errorf("another Helm command is changing this add-on, or was cut off (%s); wait for it, or if none is running, delete the Secret %s in the namespace %s, then try again",
			latest.status, latest.secret.Name, i.Namespace)
	}
	i.Logger.Info("removing the unfinished Helm revision of an interrupted run", "secret", latest.secret.Name, "status", latest.status)
	uid := latest.secret.UID
	err := i.Client.CoreV1().Secrets(i.Namespace).Delete(ctx, latest.secret.Name, metav1.DeleteOptions{
		Preconditions: &metav1.Preconditions{UID: &uid},
	})
	if err != nil && !apierrors.IsNotFound(err) {
		return fmt.Errorf("remove the unfinished Helm revision: %w", err)
	}
	return nil
}
