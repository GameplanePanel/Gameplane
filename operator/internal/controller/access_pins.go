package controller

import (
	"context"
	"fmt"
	"strconv"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	gp "github.com/GameplanePanel/gameplane/operator/api/v1alpha1"
)

const (
	accessServerUID          = "gameplane.local/access-server-uid"
	accessBackupUID          = "gameplane.local/access-backup-uid"
	accessSourceServerUID    = "gameplane.local/access-source-server-uid"
	accessCreatorID          = "gameplane.local/access-creator-id"
	accessCreatorName        = "gameplane.local/access-creator-name"
	accessDestinationUID     = "gameplane.local/access-destination-uid"
	accessSourceGeneration   = "gameplane.local/access-source-generation"
	accessTemplateUID        = "gameplane.local/access-template-uid"
	accessTemplateGeneration = "gameplane.local/access-template-generation"
	accessTemplateRevision   = "gameplane.local/access-template-revision"
	accessModpackRequestID   = "gameplane.local/access-modpack-request-id"
	accessModIDs             = "gameplane.local/access-mod-ids"
)

// reviewedRestoreTemplate resolves the exact configuration admitted for a CSI
// clone. Changes to status do not invalidate a queued request.
func reviewedRestoreTemplate(ctx context.Context, reader client.Reader, rs *gp.Restore, source *gp.GameServer) (*gp.GameTemplate, error) {
	if _, scoped := rs.Annotations[accessSourceServerUID]; !scoped {
		return effectiveGameTemplate(ctx, reader, source)
	}
	rev, provided := rs.Annotations[accessTemplateRevision]
	effective, pinned := source.Annotations[effectiveTemplateAnnotation]
	if !provided || pinned && effective == "" || !matchesAccessPin(rs.Annotations, accessSourceServerUID, source) ||
		source.Generation <= 0 || rs.Annotations[accessSourceGeneration] != strconv.FormatInt(source.Generation, 10) ||
		rev != effective {
		return nil, fmt.Errorf("reviewed source configuration changed: %w", errLifecycleGenerationChanged)
	}
	var installed gp.GameTemplate
	if err := reader.Get(ctx, client.ObjectKey{Name: source.Spec.TemplateRef.Name}, &installed); err != nil {
		return nil, err
	}
	if installed.UID == "" || installed.DeletionTimestamp != nil || string(installed.UID) != rs.Annotations[accessTemplateUID] ||
		installed.Generation <= 0 || rs.Annotations[accessTemplateGeneration] != strconv.FormatInt(installed.Generation, 10) {
		return nil, fmt.Errorf("reviewed template changed: %w", errLifecycleGenerationChanged)
	}
	if rev == "" {
		return &installed, nil
	}
	return loadTemplateSnapshot(ctx, reader, source, rev)
}

func matchesAccessPin(annotations map[string]string, key string, obj metav1.Object) bool {
	uid, provided := annotations[key]
	return !provided || (uid != "" && uid == string(obj.GetUID()) && obj.GetDeletionTimestamp() == nil)
}

// verifyRestoreSource checks the specific source authorized by the API before
// the worker first pins a copy. A reason is terminal; read errors are retried.
func verifyRestoreSource(ctx context.Context, reader client.Reader, rs *gp.Restore, src *gp.Backup) (string, error) {
	if !matchesAccessPin(rs.Annotations, accessBackupUID, src) {
		return "authorized source backup was replaced", nil
	}
	if _, pinned := src.Annotations[accessDestinationUID]; pinned && src.Spec.Strategy != "volume-snapshot" {
		ok, err := readApprovedDestination(ctx, reader, rs.Namespace, src.Spec.RepoRef, src.Annotations)
		if err != nil {
			return "", err
		}
		if !ok {
			return "source backup repository is no longer approved", nil
		}
	}
	uid, provided := rs.Annotations[accessSourceServerUID]
	if !provided {
		return "", nil
	}
	if uid == "" {
		return "authorized source server has no UID", nil
	}
	if source, pinned := src.Annotations[accessServerUID]; pinned && source != uid {
		return "authorized backup belongs to another server UID", nil
	}
	hasCaptureIdentity := false
	if manifest := src.Status.CaptureManifest; manifest != nil && manifest.ServerUID != "" {
		if manifest.ServerUID != uid {
			return "capture belongs to another server UID", nil
		}
		hasCaptureIdentity = true
	}
	if origin := src.Spec.Origin; origin != nil && origin.ServerUID != "" {
		if origin.ServerUID != uid {
			return "backup origin belongs to another server UID", nil
		}
		hasCaptureIdentity = true
	}
	if hasCaptureIdentity {
		return "", nil
	}
	var gs gp.GameServer
	if err := reader.Get(ctx, client.ObjectKey{Namespace: src.Namespace, Name: src.Spec.ServerRef.Name}, &gs); err != nil {
		if apierrors.IsNotFound(err) {
			return "authorized source server no longer exists", nil
		}
		return "", fmt.Errorf("read authorized restore source server: %w", err)
	}
	if !matchesAccessPin(rs.Annotations, accessSourceServerUID, &gs) {
		return "authorized source server was replaced", nil
	}
	return "", nil
}
