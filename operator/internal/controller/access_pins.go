package controller

import (
	"context"
	"fmt"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	gp "github.com/GameplanePanel/gameplane/operator/api/v1alpha1"
)

const (
	accessServerUID       = "gameplane.local/access-server-uid"
	accessBackupUID       = "gameplane.local/access-backup-uid"
	accessSourceServerUID = "gameplane.local/access-source-server-uid"
	accessDestinationUID  = "gameplane.local/access-destination-uid"
)

func matchesAccessPin(annotations map[string]string, key string, obj metav1.Object) bool {
	uid, provided := annotations[key]
	return !provided || (uid != "" && uid == string(obj.GetUID()) && obj.GetDeletionTimestamp() == nil)
}

// verifyRestoreSource checks the specific source authorized by the API before
// the worker first pins a copy. Older restores still use their admission flow.
func verifyRestoreSource(ctx context.Context, reader client.Reader, rs *gp.Restore, src *gp.Backup) error {
	if !matchesAccessPin(rs.Annotations, accessBackupUID, src) {
		return fmt.Errorf("authorized source backup was replaced")
	}
	uid, provided := rs.Annotations[accessSourceServerUID]
	if !provided {
		return nil
	}
	if uid == "" {
		return fmt.Errorf("authorized source server has no UID")
	}
	if manifest := src.Status.CaptureManifest; manifest != nil && manifest.ServerUID != "" {
		if manifest.ServerUID != uid {
			return fmt.Errorf("capture belongs to another server UID")
		}
		return nil
	}
	if origin := src.Spec.Origin; origin != nil && origin.ServerUID != "" {
		if origin.ServerUID != uid {
			return fmt.Errorf("backup origin belongs to another server UID")
		}
		return nil
	}
	var gs gp.GameServer
	if err := reader.Get(ctx, client.ObjectKey{Namespace: src.Namespace, Name: src.Spec.ServerRef.Name}, &gs); err != nil {
		return err
	}
	if !matchesAccessPin(rs.Annotations, accessSourceServerUID, &gs) {
		return fmt.Errorf("authorized source server was replaced")
	}
	return nil
}
