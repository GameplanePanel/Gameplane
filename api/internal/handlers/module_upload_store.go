package handlers

import (
	"errors"
	"net/http"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/yaml"

	"github.com/GameplanePanel/gameplane/api/internal/httperr"
)

// The operator indexes the name inside module.yaml, with binaryData
// taking precedence. Labels alone cannot establish which bundle is changed.
func uploadMatches(cm *corev1.ConfigMap, name string) bool {
	if cm == nil || cm.UID == "" || cm.Name == "" || cm.ResourceVersion == "" || cm.DeletionTimestamp != nil ||
		cm.Labels[labelModuleUpload] != "true" || cm.Labels[labelUploadModuleName] != name {
		return false
	}
	raw, ok := cm.BinaryData["module.yaml"]
	if !ok {
		raw = []byte(cm.Data["module.yaml"])
	}
	var meta uploadedMetadata
	return yaml.Unmarshal(raw, &meta) == nil && meta.Name == name
}

func (h modulesHandler) currentUploadSource(w http.ResponseWriter, r *http.Request, original *unstructured.Unstructured, name string) bool {
	current, ok := h.uploadSource(w, r, original.GetName())
	if !ok {
		return false
	}
	if original.GetUID() != current.GetUID() || original.GetGeneration() != current.GetGeneration() {
		httperr.WriteCode(w, r, http.StatusConflict, errors.New("module source changed"))
		return false
	}
	if !sourceAllowsPackage(current, name) {
		http.Error(w, "module is not permitted by this source", http.StatusForbidden)
		return false
	}
	return true
}

// The builder and raw archive endpoints publish into the same storage.
// Recheck the source and bundle identity before writing either form.
func (h modulesHandler) writeUploadedPackage(w http.ResponseWriter, r *http.Request, src *unstructured.Unstructured, name string, files map[string][]byte) bool {
	size := 0
	for _, file := range files {
		size += len(file)
	}
	if !dnsLabelRE.MatchString(name) || len(name) > 63 || size > maxUploadBundleBytes {
		httperr.WriteCode(w, r, http.StatusBadRequest, errors.New("invalid module name or bundle size"))
		return false
	}
	if !h.currentUploadSource(w, r, src, name) || !h.canPublish(w, r) {
		return false
	}
	cm := &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{Name: "module-upload-" + name, Namespace: h.namespace, Labels: map[string]string{labelModuleUpload: "true", labelUploadModuleName: name}},
		BinaryData: files,
	}
	cms := h.k.Typed.CoreV1().ConfigMaps(h.namespace)
	if _, err := cms.Create(r.Context(), cm, metav1.CreateOptions{}); err == nil {
		return true
	} else if !apierrors.IsAlreadyExists(err) {
		httperr.Write(w, r, err)
		return false
	}
	existing, err := cms.Get(r.Context(), cm.Name, metav1.GetOptions{})
	if err != nil {
		httperr.Write(w, r, err)
		return false
	}
	if !uploadMatches(existing, name) || existing.Name != cm.Name || existing.Namespace != h.namespace {
		httperr.WriteCode(w, r, http.StatusConflict, errors.New("existing ConfigMap is not an upload for this module"))
		return false
	}
	if !h.currentUploadSource(w, r, src, name) || !h.canPublish(w, r) {
		return false
	}
	existing.BinaryData = files
	existing.Data = nil
	if _, err := cms.Update(r.Context(), existing, metav1.UpdateOptions{}); err != nil {
		httperr.Write(w, r, err)
		return false
	}
	return true
}
