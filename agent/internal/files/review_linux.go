package files

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"strings"

	"github.com/GameplanePanel/gameplane/agent/internal/httpjson"
	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
)

var (
	treeReviewKey = []byte(rand.Text())
	treeReviews   = make(chan struct{}, 2)
)

// reviewTree inspects one explicitly selected directory. Every result is an
// aggregate. No names, file bytes or errors from inside the tree leave the agent.
func (h *handler) reviewTree(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	name, valid := sa.CanonicalFilePath(q.Get("path"))
	if h.policy == nil || !valid || name == "." || len(q["path"]) != 1 || !h.allowed(name, "list") {
		http.Error(w, "file selection unavailable", http.StatusForbidden)
		return
	}
	mac := hmac.New(sha256.New, treeReviewKey)
	mac.Write([]byte(name + "\x00" + r.Header.Get(sa.FilePolicyHeader)))
	tag := hex.EncodeToString(mac.Sum(nil))
	w.Header().Set("Cache-Control", "no-store")
	// A subsequent policy recheck can reuse this selection's earlier result.
	// Dispatch always checks the live filesystem again, including new children.
	if q.Get("policyTag") == tag {
		httpjson.Write(w, http.StatusOK, map[string]string{"policyTag": tag})
		return
	}
	select {
	case treeReviews <- struct{}{}:
		defer func() { <-treeReviews }()
	case <-r.Context().Done():
		http.Error(w, "file selection unavailable", http.StatusServiceUnavailable)
		return
	}
	comps, err := h.components(name)
	if err != nil {
		http.Error(w, "file selection unavailable", http.StatusForbidden)
		return
	}
	result := map[string]bool{}
	entry, err := h.statEntry(comps)
	if err == nil && entry.Dir {
		for _, action := range []string{"delete", "archiveCreate", "archiveDownload"} {
			if !h.allowed(name, action) {
				continue
			}
			if action == "delete" {
				result[action] = h.reviewDelete(comps)
				continue
			}
			h.operation = action
			archive := selectionArchive{h: h, ctx: r.Context(), names: map[string]bool{}}
			result[action] = archive.add(comps, strings.Join(comps, "/")) == nil
		}
	}
	httpjson.Write(w, http.StatusOK, map[string]any{"policyTag": tag, "actions": result})
}

func (h *handler) reviewDelete(comps []string) bool {
	root, err := openRoot(h.root)
	if err != nil {
		return false
	}
	defer closeFD(root)
	parent, name, err := h.locate(root, comps)
	if err != nil {
		return false
	}
	defer closeFD(parent)
	remaining := maxArchiveEntries
	h.reviewRemaining = &remaining
	return h.entryEffects(parent, parentsOf(comps), name, "", true) == nil
}
