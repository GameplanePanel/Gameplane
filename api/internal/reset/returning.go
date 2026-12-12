package reset

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/GameplanePanel/gameplane/api/internal/db"
)

// ReturningScope describes present inventory separately from its historical identity.
type ReturningScope struct {
	Namespace    string `json:"namespace"`
	NamespaceUID string `json:"namespaceUid"`
	Registration string `json:"registrationUid"`
	Status       string `json:"status"`
	Partial      bool   `json:"partial"`
	Servers      int    `json:"observedServers"`
}

// ReturningReview contains observations for the queue. Each new item is inert
// and cannot serve as the historical source of a replacement grant.
type ReturningReview struct {
	Marker Item             `json:"marker"`
	Scopes []ReturningScope `json:"scopes"`
	Items  []Item           `json:"items"`
}

// InventoryMarker resolves a pending row from the fenced cutover. A fresh
// installation and a decided marker have no inventory to rediscover.
func InventoryMarker(ctx context.Context, q db.Reader, id string) (Item, error) {
	var item Item
	var raw, status string
	err := q.QueryRowContext(ctx, `SELECT evidence,disposition FROM access_reset_review
		WHERE source='inventory' AND id=? AND EXISTS
		(SELECT 1 FROM access_reset_state WHERE id=1 AND active=1 AND recovery_point<>'')`, id).Scan(&raw, &status)
	if err != nil {
		return item, fmt.Errorf("read cutover inventory marker: %w", err)
	}
	if status != "pending" {
		return item, db.ErrAccessConflict
	}
	if err := json.Unmarshal([]byte(raw), &item); err != nil {
		return item, fmt.Errorf("decode cutover inventory evidence: %w", err)
	}
	if item.Source != "inventory" || !item.Unknown || item.ID != id || itemID(item) != id {
		return item, errors.New("invalid cutover inventory evidence")
	}
	return item, nil
}

type observationKey struct {
	registration, namespace, server, principal string
}

func observation(it Item) observationKey {
	principal := it.Invalid
	if it.Subject != 0 {
		principal = strconv.FormatInt(it.Subject, 10)
	}
	return observationKey{it.Registration, it.NamespaceUID, it.UID, principal}
}

// InspectReturning compares a fresh observation to immutable cutover evidence.
// Both pending and decided observations suppress duplicates. Matching a name
// never supplies a missing UID or proves a historical relationship.
func InspectReturning(ctx context.Context, q db.Reader, id string, live []Scope) (ReturningReview, error) {
	marker, err := InventoryMarker(ctx, q, id)
	out := ReturningReview{Marker: marker, Scopes: []ReturningScope{}, Items: []Item{}}
	if err != nil {
		return out, err
	}
	rows, err := q.QueryContext(ctx, `SELECT evidence FROM access_reset_review WHERE cluster=?
		AND source IN ('collaborator','returning-observation') AND registration_uid=?`, marker.Cluster, marker.Registration)
	if err != nil {
		return out, fmt.Errorf("list recorded registration observations: %w", err)
	}
	seen := map[observationKey]bool{}
	for rows.Next() {
		var raw string
		var it Item
		if err := rows.Scan(&raw); err != nil {
			_ = rows.Close()
			return out, fmt.Errorf("scan registration observation: %w", err)
		}
		if err := json.Unmarshal([]byte(raw), &it); err != nil {
			_ = rows.Close()
			return out, fmt.Errorf("decode registration observation: %w", err)
		}
		seen[observation(it)] = true
	}
	if err := finishRows(rows); err != nil {
		return out, fmt.Errorf("finish reading registration observations: %w", err)
	}
	for _, s := range live {
		if s.Cluster != marker.Cluster || marker.Namespace != "*" && s.Namespace != "*" && marker.Namespace != s.Namespace {
			continue
		}
		result := ReturningScope{Namespace: s.Namespace, NamespaceUID: s.NamespaceUID, Registration: s.Registration, Partial: s.Unknown, Servers: len(s.Servers)}
		switch {
		case marker.Registration == "":
			result.Status = "former-registration-unknown"
		case s.Registration == "":
			result.Status = "unavailable"
		case s.Registration != marker.Registration:
			result.Status = "registration-changed"
		case s.Namespace == "*" || s.NamespaceUID == "":
			result.Status = "unavailable"
		case marker.NamespaceUID != "" && marker.NamespaceUID != s.NamespaceUID:
			result.Status = "namespace-changed"
		default:
			result.Status = "namespace-matched"
			if marker.NamespaceUID == "" {
				result.Status = "former-namespace-unknown"
			}
			if err := collectReturning(ctx, q, marker, s, seen, &out); err != nil {
				return out, err
			}
		}
		out.Scopes = append(out.Scopes, result)
	}
	if len(out.Scopes) == 0 {
		out.Scopes = append(out.Scopes, ReturningScope{Namespace: marker.Namespace, Status: "unavailable", Partial: true})
	}
	slices.SortFunc(out.Scopes, func(a, b ReturningScope) int { return strings.Compare(a.Namespace, b.Namespace) })
	slices.SortFunc(out.Items, func(a, b Item) int { return strings.Compare(a.ID, b.ID) })
	return out, nil
}

func collectReturning(ctx context.Context, q db.Reader, marker Item, s Scope, seen map[observationKey]bool, out *ReturningReview) error {
	for _, server := range s.Servers {
		if server.UID == "" {
			continue
		}
		reason := "former-server-unknown"
		for _, old := range marker.KnownServers {
			if old.UID == server.UID {
				reason = "relationship-unverified"
				break
			}
			if old.Name == server.Name {
				reason = "server-changed"
			}
		}
		if marker.NamespaceUID == "" {
			reason = "former-namespace-unknown"
		}
		for _, raw := range server.Collaborators {
			raw = strings.TrimSpace(raw)
			if raw == "" {
				continue
			}
			it := Item{Source: "returning-observation", Origin: marker.ID, Cluster: marker.Cluster, Registration: s.Registration,
				Namespace: s.Namespace, NamespaceUID: s.NamespaceUID, Server: server.Name, UID: server.UID, Unverified: reason, Invalid: raw}
			subject, err := strconv.ParseInt(raw, 10, 64)
			if err == nil && subject > 0 && raw == strconv.FormatInt(subject, 10) {
				var role string
				err = q.QueryRowContext(ctx, "SELECT role FROM users WHERE id=?", subject).Scan(&role)
				if err != nil && !errors.Is(err, sql.ErrNoRows) {
					return fmt.Errorf("read returning collaborator role: %w", err)
				}
				if err == nil {
					it.Subject, it.Primary, it.Invalid = subject, role, ""
					it.RetainsOwner = raw == server.Owner
				}
			}
			key := observation(it)
			if seen[key] {
				continue
			}
			seen[key] = true
			it.ID = itemID(it)
			out.Items = append(out.Items, it)
		}
	}
	return nil
}

// EnqueueReturning records only the observations from InspectReturning. The caller
// computes the review under the same writer lock, checks its token and audits the change.
func EnqueueReturning(ctx context.Context, tx *sql.Tx, result ReturningReview) error {
	for _, item := range result.Items {
		if item.Source != "returning-observation" || item.Origin != result.Marker.ID || item.Unverified == "" {
			return db.ErrAccessChange
		}
	}
	return enqueue(ctx, tx, Report{Items: result.Items, Observed: db.NowTimestamp()})
}
