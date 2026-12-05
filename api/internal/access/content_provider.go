package access

import (
	"context"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// ContentFile contains the single permitted artifact obtained from the server's
// approved provider, loader, project and version.
type ContentFile struct{ URL, Name, VersionName, GameVersion, Loader string }

// ContentResolver verifies an artifact identity or an explicit choice from a
// version with several files before the agent receives a download request.
type ContentResolver func(context.Context, Server, string, string, string, string) (ContentFile, error)

// ContentTemplate returns the exact admitted template for a registry lookup.
func (s Server) ContentTemplate() *unstructured.Unstructured {
	if s.templateSpec == nil {
		return nil
	}
	return (&unstructured.Unstructured{Object: map[string]any{"spec": s.templateSpec}}).DeepCopy()
}
