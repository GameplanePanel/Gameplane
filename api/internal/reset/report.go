// Package reset inventories the two retired beta grant sources. Report rows
// are evidence for the primary administrator and never enter an allow set.
package reset

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/db"
	"github.com/GameplanePanel/gameplane/api/internal/rbac"
)

// Scope records known-empty and unavailable inventories separately.
type Scope struct {
	Cluster      string   `json:"cluster"`
	Registration string   `json:"registrationUid"`
	Namespace    string   `json:"namespace"`
	NamespaceUID string   `json:"namespaceUid"`
	Unknown      bool     `json:"unknown"`
	Servers      []Server `json:"servers"`
}

// Server records immutable identity, ownership, rollout evidence and beta subjects.
type Server struct {
	Name          string   `json:"name"`
	UID           string   `json:"uid"`
	Owner         string   `json:"ownerId,omitempty"`
	HistoryDigest string   `json:"historyDigest,omitempty"`
	Collaborators []string `json:"collaborators,omitempty"`
}

// ServerIdentity is a partial inventory's immutable cutover observation.
type ServerIdentity struct {
	Name string `json:"name"`
	UID  string `json:"uid"`
}

// Item identifies an assignment independently of its display names.
type Item struct {
	KnownServers     []ServerIdentity `json:"knownServers,omitempty"`
	Origin           string           `json:"inventoryItem,omitempty"`
	Unverified       string           `json:"unverified,omitempty"`
	Primary          string           `json:"retainedPrimary,omitempty"`
	Permissions      []string         `json:"retainedPrimaryPermissions,omitempty"`
	MissingViews     []string         `json:"missingViews,omitempty"`
	Observed         string           `json:"observedAt,omitempty"`
	ID               string           `json:"id"`
	Source           string           `json:"source"`
	Subject          int64            `json:"subjectId,omitempty"`
	Invalid          string           `json:"invalidSubject,omitempty"`
	Cluster          string           `json:"cluster"`
	Registration     string           `json:"registrationUid"`
	Namespace        string           `json:"namespace"`
	NamespaceUID     string           `json:"namespaceUid"`
	Server           string           `json:"server,omitempty"`
	UID              string           `json:"serverUid,omitempty"`
	PriorRole        string           `json:"priorRole,omitempty"`
	PriorPermissions []string         `json:"priorPermissions,omitempty"`
	PriorRouteKeys   []string         `json:"priorRouteKeys,omitempty"`
	RetainsOwner     bool             `json:"retainsOwner,omitempty"`
	Current          int              `json:"currentServers"`
	Future           bool             `json:"futureServers"`
	Unknown          bool             `json:"unknown"`
	Disposition      string           `json:"disposition,omitempty"`
}

// Person shows the surviving authoritative primary assignment and its reach.
type Person struct {
	ID           int64    `json:"id"`
	Name         string   `json:"username"`
	Role         string   `json:"primaryRole"`
	Source       string   `json:"roleSource"`
	Bound        bool     `json:"hasPrimaryBinding"`
	Expands      bool     `json:"primaryAdminExpansion"`
	Permissions  []string `json:"retainedPermissions"`
	MissingViews []string `json:"missingViews,omitempty"`
	Owned        []string `json:"ownedServerUids,omitempty"`
}

// Report is calculated at a consistent SQL snapshot against an observation
// of the registered workloads. Digest excludes the observation wall clock.
type Report struct {
	Observed  string   `json:"observedAt"`
	AuditID   int64    `json:"auditId"`
	AuditHash string   `json:"auditHash"`
	People    []Person `json:"people"`
	Scopes    []Scope  `json:"scopes"`
	Items     []Item   `json:"items"`
	Digest    string   `json:"digest"`
}

// Credential authenticates a particular primary administrator under the
// maintenance fence. No session or login state is created by inspection.
type Credential struct{ session, username, password string }

// BrowserSession selects a previously authenticated browser session for cutover.
func BrowserSession(token string) Credential { return Credential{session: token} }

// LocalPassword selects the existing local login for offline recovery.
func LocalPassword(username, password string) Credential {
	return Credential{username: username, password: password}
}

// Admin resolves the active protected primary administrator in the maintenance snapshot.
func (c Credential) Admin(ctx context.Context, q db.Reader, migrated bool) (int64, error) {
	id, err := c.resolveAdmin(ctx, q, migrated)
	if err != nil {
		return 0, fmt.Errorf("verify administrator credential: %w", err)
	}
	if !migrated {
		return id, nil
	}
	// An interrupted upgrade may have the primary binding migration but
	// predate one-time account setup. Only inspect tables that existed then.
	setup, err := db.HasMigration(ctx, q, "039_member_account_invitations.sql")
	if err != nil {
		return 0, fmt.Errorf("check account setup schema: %w", err)
	}
	if setup {
		var pending bool
		if err := q.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM member_account_invitations WHERE user_id=?)", id).Scan(&pending); err != nil {
			return 0, fmt.Errorf("check recovery administrator activation: %w", err)
		}
		if pending {
			return 0, errors.New("activated primary administrator required")
		}
	}
	return id, nil
}

func (c Credential) resolveAdmin(ctx context.Context, q db.Reader, migrated bool) (int64, error) {
	if c.username != "" {
		return c.localAdmin(ctx, q, migrated)
	}
	if c.session == "" {
		return 0, errors.New("primary administrator session required")
	}
	sum := sha256.Sum256([]byte(c.session))
	epoch, err := db.HasMigration(ctx, q, "019_session_epoch.sql")
	if err != nil {
		return 0, fmt.Errorf("read session epoch migration marker: %w", err)
	}
	query := `SELECT u.id,s.expires_at FROM sessions s JOIN users u ON u.id=s.user_id
	 JOIN user_role_bindings b ON b.user_id=u.id AND b.role_name=u.role JOIN roles r ON u.role=r.name
	 JOIN role_permissions p ON r.name=p.role_name WHERE r.name='admin' AND r.builtin=1 AND p.permission='*'
	 AND b.cluster='local' AND b.namespace='*' AND s.token=?`
	if epoch {
		query += " AND u.session_epoch=s.session_epoch"
	}
	if migrated {
		query += " AND b.binding_kind='primary' AND u.suspended=0"
	}
	var id int64
	var expires string
	if err := q.QueryRowContext(ctx, query, hex.EncodeToString(sum[:])).Scan(&id, &expires); err != nil {
		return 0, errors.New("valid primary administrator session required")
	}
	until, err := time.Parse(time.RFC3339, expires)
	if err != nil || !time.Now().Before(until) {
		return 0, errors.New("valid primary administrator session required")
	}
	return id, nil
}

// Recover after a backup's browser sessions expire without opening an old API
// or changing the recovered policy. Require an already enabled local login,
// its actual password, and the protected logical primary in this same snapshot.
func (c Credential) localAdmin(ctx context.Context, q db.Reader, migrated bool) (int64, error) {
	refused := errors.New("valid local primary administrator credential required")
	var raw string
	err := q.QueryRowContext(ctx, "SELECT value FROM config WHERE key='auth'").Scan(&raw)
	if err == nil {
		providers, configErr := db.ParseSignInProviders(raw, false)
		if configErr != nil || !db.LocalLoginEnabled(providers) {
			return 0, refused
		}
	} else if !errors.Is(err, sql.ErrNoRows) {
		return 0, fmt.Errorf("read authentication configuration for access reset: %w", err)
	}
	query := `SELECT u.id,u.pw_hash FROM users u JOIN user_role_bindings b ON b.user_id=u.id AND b.role_name=u.role
		JOIN roles r ON r.name=u.role JOIN role_permissions p ON p.role_name=r.name
		WHERE u.username=? AND u.pw_hash IS NOT NULL AND u.pw_hash<>'' AND r.name='admin' AND r.builtin=1 AND p.permission='*'
		AND b.cluster='local' AND b.namespace='*'`
	if migrated {
		query += " AND b.binding_kind='primary' AND u.suspended=0"
	}
	var id int64
	var hash string
	if c.password == "" {
		return 0, refused
	}
	if err := q.QueryRowContext(ctx, query, c.username).Scan(&id, &hash); err != nil {
		return 0, refused
	}
	ok, err := auth.VerifyPassword(ctx, c.password, hash)
	if err != nil || !ok {
		return 0, refused
	}
	return id, nil
}

// Inspect computes the report without executing any write.
func Inspect(ctx context.Context, store *db.Store, credential Credential, scopes []Scope) (Report, error) {
	opts := &sql.TxOptions{ReadOnly: true}
	if store.Driver == "postgres" {
		opts.Isolation = sql.LevelRepeatableRead
	}
	tx, err := store.DB.BeginTx(ctx, opts)
	if err != nil {
		return Report{}, fmt.Errorf("begin access reset inspection: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	_, migrated, err := store.ResetSchema(ctx, tx)
	if err != nil {
		return Report{}, fmt.Errorf("inspect reset schema: %w", err)
	}
	if _, err = credential.Admin(ctx, tx, migrated); err != nil {
		return Report{}, fmt.Errorf("verify inspection administrator: %w", err)
	}
	if migrated {
		// A partial schema can lack some of these tables. Activation always
		// repeats this check after completing the migrations under lock.
		ready, err := db.HasMigration(ctx, tx, "039_member_account_invitations.sql")
		if err != nil {
			return Report{}, fmt.Errorf("inspect initial access schema: %w", err)
		}
		var active int
		if err := tx.QueryRowContext(ctx, "SELECT active FROM access_reset_state WHERE id=1").Scan(&active); err != nil {
			return Report{}, fmt.Errorf("inspect activation status: %w", err)
		}
		if ready && active == 0 {
			if err := verifyInactivePolicy(ctx, tx); err != nil {
				return Report{}, fmt.Errorf("verify access state during inspection: %w", err)
			}
		}
	}
	return build(ctx, tx, migrated, scopes)
}

func build(ctx context.Context, q db.Reader, migrated bool, scopes []Scope) (Report, error) {
	out := Report{Scopes: scopes, People: []Person{}, Items: []Item{}}
	if err := q.QueryRowContext(ctx, "SELECT id,COALESCE(hash,'') FROM audit_events ORDER BY id DESC LIMIT 1").Scan(&out.AuditID, &out.AuditHash); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return out, fmt.Errorf("read access reset audit position: %w", err)
	}
	filter := ""
	if migrated {
		filter = " AND b.binding_kind='primary'"
	}
	hasSource, err := db.HasMigration(ctx, q, "022_user_role_source.sql")
	if err != nil {
		return out, fmt.Errorf("read role source migration marker: %w", err)
	}
	source := "u.role_source"
	if !hasSource {
		// Project exactly the source migration 022 derives for existing users.
		source = "CASE WHEN EXISTS(SELECT 1 FROM oidc_links l WHERE l.user_id=u.id) THEN 'sso' ELSE 'manual' END"
	}
	rows, err := q.QueryContext(ctx, "SELECT u.id,u.username,u.role,"+source+`,(SELECT COUNT(*) FROM user_role_bindings b
		WHERE b.user_id=u.id AND b.role_name=u.role AND b.cluster='local' AND b.namespace='*'`+filter+") FROM users u ORDER BY u.id")
	if err != nil {
		return out, fmt.Errorf("list accounts for access reset: %w", err)
	}
	users := map[int64]int{}
	for rows.Next() {
		var p Person
		var n int
		if err := rows.Scan(&p.ID, &p.Name, &p.Role, &p.Source, &n); err != nil {
			_ = rows.Close()
			return out, fmt.Errorf("scan access reset account: %w", err)
		}
		p.Bound = n == 1
		users[p.ID] = len(out.People)
		out.People = append(out.People, p)
	}
	if err := finishRows(rows); err != nil {
		return out, fmt.Errorf("finish reading access reset accounts: %w", err)
	}
	roles, err := rolePermissions(ctx, q)
	if err != nil {
		return out, fmt.Errorf("read pre-cutover role permissions: %w", err)
	}
	for i := range out.People {
		p := &out.People[i]
		var exists bool
		p.Permissions, exists = roles[p.Role]
		if !exists {
			return out, fmt.Errorf("account %d has no matching primary role definition", p.ID)
		}
		// Confirming an unbound administrator creates the missing primary
		// binding. Its new reach must be visible before that confirmation.
		p.Expands = p.Role == "admin" && slices.Contains(p.Permissions, "*")
		p.MissingViews = missingViews(p.Permissions)
	}
	seen := map[string]bool{}
	add := func(it Item) {
		if index, ok := users[it.Subject]; ok {
			p := out.People[index]
			it.Primary = p.Role
			it.Permissions = p.Permissions
			it.MissingViews = p.MissingViews
		}
		it.ID = itemID(it)
		if !seen[it.ID] {
			out.Items = append(out.Items, it)
			seen[it.ID] = true
		}
	}
	for _, scope := range scopes {
		base := Item{Cluster: scope.Cluster, Registration: scope.Registration, Namespace: scope.Namespace, NamespaceUID: scope.NamespaceUID, Unknown: scope.Unknown}
		if scope.Unknown {
			it := base
			it.Source = "inventory"
			for _, server := range scope.Servers {
				if server.UID != "" {
					it.KnownServers = append(it.KnownServers, ServerIdentity{Name: server.Name, UID: server.UID})
				}
			}
			add(it)
		}
		for _, s := range scope.Servers {
			if owner, err := strconv.ParseInt(s.Owner, 10, 64); err == nil {
				if i, ok := users[owner]; ok {
					out.People[i].Owned = append(out.People[i].Owned, s.UID)
				}
			}
			for _, raw := range s.Collaborators {
				raw = strings.TrimSpace(raw)
				if raw == "" {
					continue
				}
				it := base
				it.Source = "collaborator"
				it.Server, it.UID, it.Current = s.Name, s.UID, 1
				id, err := strconv.ParseInt(raw, 10, 64)
				_, exists := users[id]
				if err != nil || id <= 0 || !exists {
					it.Invalid = raw
				} else {
					it.Subject = id
					owner, err := strconv.ParseInt(s.Owner, 10, 64)
					it.RetainsOwner = err == nil && owner == id
					// The retired fallback matched these route keys on this
					// UID only. It never granted full-object or owner changes.
					it.PriorRouteKeys = []string{"servers:console", "servers:read", "servers:write"}
				}
				add(it)
			}
		}
	}
	where := "WHERE u.id IS NULL OR NOT (b.cluster='local' AND b.namespace='*' AND b.role_name=u.role)"
	if migrated {
		where = "WHERE b.binding_kind='legacy'"
	}
	rows, err = q.QueryContext(ctx, "SELECT b.user_id,b.role_name,b.cluster,b.namespace FROM user_role_bindings b LEFT JOIN users u ON b.user_id=u.id "+where+" ORDER BY b.user_id,b.role_name,b.cluster,b.namespace")
	if err != nil {
		return out, fmt.Errorf("list supplemental role bindings: %w", err)
	}
	for rows.Next() {
		it := Item{Source: "supplemental", Future: true, Unknown: true}
		if err := rows.Scan(&it.Subject, &it.PriorRole, &it.Cluster, &it.Namespace); err != nil {
			_ = rows.Close()
			return out, fmt.Errorf("scan supplemental role binding: %w", err)
		}
		if _, exists := users[it.Subject]; !exists {
			it.Invalid, it.Subject = strconv.FormatInt(it.Subject, 10), 0
		}
		it.PriorPermissions = roles[it.PriorRole]
		found := false
		for _, s := range scopes {
			if s.Cluster == it.Cluster && s.Unknown && s.Namespace == "*" && it.Namespace != "*" {
				// An offline registration still has an identity, but the
				// previous namespace UID remains unverified.
				it.Registration = s.Registration
				continue
			}
			if s.Cluster != it.Cluster || it.Namespace != "*" && s.Namespace != it.Namespace {
				continue
			}
			if !found {
				it.Unknown = false
			}
			found = true
			it.Registration = s.Registration
			it.Unknown = it.Unknown || s.Unknown
			it.Current += len(s.Servers)
			if it.Namespace != "*" {
				it.NamespaceUID = s.NamespaceUID
			}
		}
		add(it)
	}
	if err := finishRows(rows); err != nil {
		return out, fmt.Errorf("finish reading supplemental role bindings: %w", err)
	}
	sort.Slice(out.Items, func(i, j int) bool { return out.Items[i].ID < out.Items[j].ID })
	out.Digest, err = fencedDigest(ctx, q, migrated, out)
	if err != nil {
		return out, fmt.Errorf("compute access reset digest: %w", err)
	}
	out.Observed = db.NowTimestamp()
	return out, nil
}

// Read each definition once. A custom wildcard cannot supply admin
// authority or hide a missing view in the retained-permissions report.
func rolePermissions(ctx context.Context, q db.Reader) (map[string][]string, error) {
	rows, err := q.QueryContext(ctx, `SELECT r.name,r.builtin,p.permission FROM roles r
		LEFT JOIN role_permissions p ON p.role_name=r.name ORDER BY r.name,p.permission`)
	if err != nil {
		return nil, fmt.Errorf("list role permissions: %w", err)
	}
	defer func() { _ = rows.Close() }()
	roles := make(map[string][]string)
	for rows.Next() {
		var name string
		var builtin int
		var key sql.NullString
		if err := rows.Scan(&name, &builtin, &key); err != nil {
			return nil, fmt.Errorf("scan role permission: %w", err)
		}
		keys := roles[name]
		if key.Valid && (key.String != "*" || (name == "admin" && builtin == 1)) {
			keys = append(keys, key.String)
		}
		roles[name] = keys
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate role permissions: %w", err)
	}
	return roles, nil
}

func itemID(it Item) string {
	key, _ := json.Marshal([]any{it.Source, it.Subject, it.Invalid, it.Cluster, it.Registration, it.Namespace, it.NamespaceUID, it.Server, it.UID, it.PriorRole})
	digest := sha256.Sum256(key)
	return hex.EncodeToString(digest[:])
}

func finishRows(rows *sql.Rows) error {
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return err
	}
	return rows.Close()
}

func missingViews(keys []string) []string {
	if slices.Contains(keys, "*") {
		return nil
	}
	var missing []string
	views := map[string]bool{}
	for _, key := range keys {
		views[key] = true
		permission, _ := rbac.LookupFleetPermission(key)
		for _, op := range permission.Operations {
			if !op.Mutation {
				views[op.ID] = true
			}
		}
		switch key {
		case "users:read":
			views["users:lookup"], views["bindings:read"] = true, true
		case "roles:read":
			views["scopeRoles:read"] = true
		case "servers:read":
			for _, v := range []string{"server.view", "logs.live", "settings.security.view"} {
				views[v] = true
			}
		}
	}
	for _, key := range keys {
		p, _ := rbac.LookupFleetPermission(key)
		for _, op := range p.Operations {
			if !op.Mutation {
				continue
			}
			for _, v := range op.Views {
				if !slices.ContainsFunc(v.AnyOf, func(k string) bool { return views[k] }) {
					missing = append(missing, fmt.Sprintf("%s on %s requires %s", key, v.Target, strings.Join(v.AnyOf, " or ")))
				}
			}
		}
	}
	slices.Sort(missing)
	return slices.Compact(missing)
}
