package handlers

import (
	"net/http"

	"github.com/GameplanePanel/gameplane/api/internal/httperr"
)

// Directory rows identify an account without disclosing its profile or sign-in details.
func (h *userHandler) directory(w http.ResponseWriter, req *http.Request) {
	rows, err := h.db.DB.QueryContext(req.Context(), "SELECT id,username FROM users ORDER BY id")
	if err != nil {
		httperr.Write(w, req, err)
		return
	}
	defer func() { _ = rows.Close() }()
	type entry struct {
		ID       int64  `json:"id"`
		Username string `json:"username"`
	}
	entries := []entry{}
	for rows.Next() {
		var item entry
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
