package handlers

import (
	"net/http"
	"strings"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// rejectRetiredAnnotations applies before normalization so a client cannot
// mistake an accepted generic save for a successful authorization change.
func rejectRetiredAnnotations(w http.ResponseWriter, obj *unstructured.Unstructured) bool {
	for _, key := range []string{collaboratorsAnnotation, collaboratorNamesAnnotation} {
		if _, found := obj.GetAnnotations()[key]; found {
			http.Error(w, "retired collaborator annotations cannot be submitted; use the server access members endpoint", http.StatusBadRequest)
			return true
		}
	}
	return false
}

// protectServerAnnotations reserves Gameplane's annotation domains for the
// controller and dedicated, authorized API operations. Generic CRUD must not
// inject wipe requests or erase lifecycle guards, even for an administrator.
// Description and the unused legacy grace-period hint remain user-editable,
// as do annotations in other domains. On creation there is no
// controller state to restore; the API stamps ownership after this function.
func protectServerAnnotations(desired, live *unstructured.Unstructured) {
	protectAnnotations(desired, live, isGameplaneAnnotation)
}

func protectBackupRestoreAnnotations(resource string, desired, live *unstructured.Unstructured) {
	if resource == "backups" || resource == "restores" || resource == "backupschedules" {
		protectAnnotations(desired, live, func(key string) bool {
			return strings.HasPrefix(key, "gameplane.local/access-") ||
				strings.HasPrefix(key, "backup.gameplane.local/") || strings.HasPrefix(key, "restore.gameplane.local/")
		})
	}
}

func protectAnnotations(desired, live *unstructured.Unstructured, reserved func(string) bool) {
	annotations := desired.GetAnnotations()
	if annotations == nil {
		annotations = map[string]string{}
	}
	for key := range annotations {
		if reserved(key) {
			delete(annotations, key)
		}
	}
	if live != nil {
		for key, value := range live.GetAnnotations() {
			if reserved(key) {
				annotations[key] = value
			}
		}
	}
	desired.SetAnnotations(annotations)
}

func isGameplaneAnnotation(key string) bool {
	switch key {
	case "gameplane.local/description", "gameplane.local/grace-period-seconds":
		// Settings edits description and removes the legacy grace-period hint
		// when migrating it to spec.stopGracePeriodSeconds.
		return false
	}
	domain, _, qualified := strings.Cut(key, "/")
	return qualified && (domain == "gameplane.local" || strings.HasSuffix(domain, ".gameplane.local"))
}
