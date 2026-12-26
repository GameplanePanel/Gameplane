package access

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"

	"github.com/GameplanePanel/gameplane/api/internal/db"
	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
)

// BlockRule is the protected admin's stored exception. An empty server UID
// applies to the entire verified namespace.
type BlockRule struct {
	ID              string        `json:"id"`
	SubjectUser     int64         `json:"subjectUser,omitempty"`
	SubjectRole     string        `json:"subjectRole,omitempty"`
	Cluster         string        `json:"cluster"`
	RegistrationUID string        `json:"registrationUid"`
	Namespace       string        `json:"namespace"`
	NamespaceUID    string        `json:"namespaceUid"`
	Server          string        `json:"server,omitempty"`
	ServerUID       string        `json:"serverUid,omitempty"`
	Action          string        `json:"action"`
	Selectors       []sa.Selector `json:"selectors,omitempty"`
}

// Blocks reads all exceptions for the protected admin recovery path.
func Blocks(ctx context.Context, q db.Reader) ([]BlockRule, error) {
	rows, err := q.QueryContext(ctx, `SELECT id,COALESCE(subject_user,0),COALESCE(subject_role,''),cluster,registration_uid,namespace,namespace_uid,
		server_name,server_uid,action,selectors FROM access_blocks ORDER BY id`)
	if err != nil {
		return nil, fmt.Errorf("list access Blocks: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := []BlockRule{}
	for rows.Next() {
		var b BlockRule
		var raw string
		if err := rows.Scan(&b.ID, &b.SubjectUser, &b.SubjectRole, &b.Cluster, &b.RegistrationUID, &b.Namespace, &b.NamespaceUID, &b.Server, &b.ServerUID, &b.Action, &raw); err != nil {
			return nil, fmt.Errorf("scan access Block: %w", err)
		}
		if err := json.Unmarshal([]byte(raw), &b.Selectors); err != nil {
			return nil, fmt.Errorf("decode Block selectors: %w", err)
		}
		out = append(out, b)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate access Blocks: %w", err)
	}
	return out, nil
}

// WithBlock replaces a single rule in memory for a before/after preview.
func (s Snapshot) WithBlock(id string, proposed *BlockRule) Snapshot {
	s.blocks = slices.DeleteFunc(slices.Clone(s.blocks), func(b block) bool { return b.id == id })
	t := s.Target
	if proposed == nil || proposed.Cluster != t.Cluster || proposed.Namespace != t.Namespace || proposed.Server != "" && proposed.Server != t.Name ||
		(proposed.SubjectUser != s.UserID && !s.blockRole(proposed.SubjectRole)) {
		return s
	}
	stale := proposed.RegistrationUID != t.RegistrationUID || proposed.NamespaceUID != t.NamespaceUID || proposed.ServerUID != "" && proposed.ServerUID != t.UID
	s.blocks = append(s.blocks, block{id: id, role: proposed.SubjectRole, action: proposed.Action, selectors: proposed.Selectors, stale: stale})
	return s
}
