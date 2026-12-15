package handlers

import (
	"net/http"
	"net/url"
	"strings"
)

// Recovery identities are opaque single values. Multiple attributes can
// describe one resource, but must agree before any resource is touched.
func singleRecoveryValue(values []string) (string, bool) {
	if len(values) != 1 {
		return "", false
	}
	v := values[0]
	return v, v != "" && strings.TrimSpace(v) == v && !strings.ContainsAny(v, ",\r\n\t")
}

func recoveryHeader(r *http.Request, name string) (string, bool) {
	var value string
	for key, values := range r.Header {
		if !strings.EqualFold(key, name) {
			continue
		}
		uid, ok := singleRecoveryValue(values)
		if !ok || value != "" {
			return "", false
		}
		value = uid
	}
	return value, true
}

func recoveryIdentityMatches(r *http.Request, header, uid string) bool {
	selected, ok := recoveryHeader(r, header)
	return ok && (selected == "" || selected == uid)
}

// Download anchors carry only the backup UID. A conditional deletion
// supplies the reviewed version as well, for the Kubernetes precondition.
func recoverySelection(r *http.Request, backup bool) (uid, version string, valid bool) {
	q, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		return "", "", false
	}
	if _, ok := recoveryHeader(r, "X-Gameplane-Server-UID"); !ok {
		return "", "", false
	}
	header, ok := recoveryHeader(r, "X-Gameplane-Backup-UID")
	if !ok || (!backup && header != "") {
		return "", "", false
	}
	for key := range q {
		if strings.EqualFold(key, "expectedUID") && key != "expectedUID" || strings.EqualFold(key, "expectedResourceVersion") && key != "expectedResourceVersion" {
			return "", "", false
		}
	}
	if !q.Has("expectedUID") && !q.Has("expectedResourceVersion") {
		return header, "", true
	}
	uid, ok = singleRecoveryValue(q["expectedUID"])
	if !ok || header != "" && header != uid {
		return "", "", false
	}
	if r.Method == http.MethodDelete {
		version, ok = singleRecoveryValue(q["expectedResourceVersion"])
		return uid, version, ok
	}
	return uid, "", r.Method == http.MethodGet && !q.Has("expectedResourceVersion")
}
