package reset

import (
	"context"
	"errors"
	"fmt"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
)

// VerifyDeploymentDrained checks the native API immediately before activation.
// A scale-to-zero request is insufficient while an old pod is still exiting.
func VerifyDeploymentDrained(ctx context.Context, client kubernetes.Interface, namespace string) error {
	if client == nil || namespace == "" {
		return errors.New("missing native API control plane")
	}
	deployment, err := client.AppsV1().Deployments(namespace).Get(ctx, "gameplane-api", metav1.GetOptions{})
	if err != nil {
		return fmt.Errorf("read gameplane-api Deployment: %w", err)
	}
	if deployment == nil || deployment.Name != "gameplane-api" || deployment.Namespace != namespace ||
		deployment.DeletionTimestamp != nil || deployment.Spec.Replicas == nil || *deployment.Spec.Replicas != 0 ||
		deployment.Status.ObservedGeneration < deployment.Generation || deployment.Status.Replicas != 0 ||
		deployment.Status.ReadyReplicas != 0 || deployment.Status.AvailableReplicas != 0 || deployment.Status.UpdatedReplicas != 0 ||
		(deployment.Status.TerminatingReplicas != nil && *deployment.Status.TerminatingReplicas != 0) {
		return errors.New("wait for gameplane-api to scale to zero in access maintenance mode")
	}
	pods, err := client.CoreV1().Pods(namespace).List(ctx, metav1.ListOptions{
		LabelSelector: "app.kubernetes.io/name=gameplane-api",
	})
	if err != nil {
		return fmt.Errorf("list remaining gameplane-api pods: %w", err)
	}
	if pods == nil || len(pods.Items) != 0 || pods.Continue != "" ||
		(pods.RemainingItemCount != nil && *pods.RemainingItemCount != 0) {
		return errors.New("wait for all gameplane-api pods to exit")
	}
	return nil
}
