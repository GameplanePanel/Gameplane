package handlers

import (
	"net/http"
	"strings"

	"github.com/GameplanePanel/gameplane/api/internal/httperr"
)

// Directory rows identify an account without disclosing its profile or sign-in details.
type directoryEntry struct {
	ID       int64  `json:"id"`
	Username string `json:"username"`
}

func (h *userHandler) directory(w http.ResponseWriter, req *http.Request) {
	query := "SELECT id,username FROM users ORDER BY id"
	var args []any
	if prefix := req.URL.Query()["usernamePrefix"]; len(prefix) != 0 {
		if len(prefix) != 1 || len(prefix[0]) == 0 || len(prefix[0]) > 254 {
			http.Error(w, "invalid username prefix", http.StatusBadRequest)
			return
		}
		// Escape LIKE metacharacters so an underscore matches only an underscore.
		query = "SELECT id,username FROM users WHERE LOWER(username) LIKE LOWER(?) ESCAPE '!' ORDER BY LOWER(username),id LIMIT 10"
		args = []any{strings.NewReplacer("!", "!!", "%", "!%", "_", "!_").Replace(prefix[0]) + "%"}
	}
	rows, err := h.db.DB.QueryContext(req.Context(), query, args...)
	if err != nil {
		httperr.Write(w, req, err)
		return
	}
	defer func() { _ = rows.Close() }()
	entries := []directoryEntry{}
	for rows.Next() {
		var item directoryEntry
		if err := rows.Scan(&item.ID, &item.Username); err != nil {
			httperr.Write(w, req, err)
			return
		}
		entries = append(entries, item)
	}
	if err := rows.Err(); err != nil {
		httperr.Write(w, req, err)
		return
	}
	writeJSON(w, entries)
}
