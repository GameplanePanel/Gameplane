package addoninstall

import (
	"context"
	"fmt"
	"maps"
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

	helmPending     = "pending-"
	helmDeployed    = "deployed"
	helmUninstalled = "uninstalled"

	// abandonedAfter is when a Helm operation nobody ended counts as cut
	// off. It is twice the time Helm waits by default.
	abandonedAfter = 10 * time.Minute
)

var secretResource = corev1.SchemeGroupVersion.WithResource("secrets")

// release is the newest Helm revision of an add-on; status is empty when
// there is none.
type release struct {
	status string
	secret metav1.PartialObjectMetadata
}

func (r release) pending() bool { return strings.HasPrefix(r.status, helmPending) }

func (i *Installer) latestRelease(ctx context.Context, n addon.Name) (release, error) {
	// Metadata only: a release Secret holds the whole packaged chart.
	secrets, err := i.Metadata.Resource(secretResource).Namespace(i.Namespace).List(ctx, metav1.ListOptions{
		LabelSelector: "owner=helm,name=" + addon.ChartName(n),
	})
	if err != nil {
		return release{}, fmt.Errorf("list Helm releases of %s: %w", n, err)
	}
	var latest release
	newest := -1
	for _, secret := range secrets.Items {
		revision, err := strconv.Atoi(secret.Labels["version"])
		if err != nil || revision <= newest {
			continue
		}
		newest = revision
		latest = release{status: secret.Labels["status"], secret: secret}
	}
	return latest, nil
}

// observe reports one add-on as the cluster has it.
func (i *Installer) observe(ctx context.Context, n addon.Name) (addon.Observed, release, error) {
	latest, err := i.latestRelease(ctx, n)
	if err != nil {
		return addon.Observed{}, release{}, err
	}
	record, err := i.Client.CoreV1().ConfigMaps(i.Namespace).Get(ctx, addon.RecordName(n), metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return addon.Observed{}, latest, nil
	}
	if err != nil {
		return addon.Observed{}, release{}, fmt.Errorf("read the record of %s: %w", n, err)
	}
	return addon.Observed{
		Installed: true,
		Version:   record.Data[addon.KeyVersion],
		Manager:   managerOf(record, latest),
		Deployed:  latest.status == helmDeployed,
	}, latest, nil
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

// releaseLock removes the revision an interrupted Helm left behind, which
// blocks every later one. A fresh one is only removed when the interrupted
// run was the installer's own: it may be an admin's command at work.
func (i *Installer) releaseLock(ctx context.Context, latest release, resumed bool) error {
	if !latest.pending() {
		return nil
	}
	if !resumed && i.now().Sub(latest.secret.CreationTimestamp.Time) < abandonedAfter {
		return nil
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
