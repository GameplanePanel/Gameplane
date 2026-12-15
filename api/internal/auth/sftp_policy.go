package auth

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"

	"github.com/GameplanePanel/gameplane/api/internal/db"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

// ClusterSFTPPolicy represents the live service-management permissions of
// one browser user. Registration UIDs stay attached to each workload grant.
type ClusterSFTPPolicy struct {
	primary  *User
	workload []WorkloadGrants
}

// ReadClusterSFTPPolicy uses one snapshot for the credential, primary role
// and all supplemental duties. The caller supplies a read or management tx.
func ReadClusterSFTPPolicy(ctx context.Context, q db.Reader, actor int64) (ClusterSFTPPolicy, error) {
	var p ClusterSFTPPolicy
	u := UserFromContext(ctx)
	if _, token := MCPTokenFromContext(ctx); token || u == nil || u.ID != actor {
		return p, nil
	}
	if _, err := WorkloadCredentialRole(ctx, q); err != nil {
		if errors.Is(err, ErrCredentialSessionChanged) {
			return p, nil
		}
		return p, fmt.Errorf("verify SFTP service administrator: %w", err)
	}
	perms, err := LoadPrimaryPerms(ctx, q, actor)
	if err != nil {
		return p, fmt.Errorf("read primary SFTP service duties: %w", err)
	}
	work, err := ReadWorkloadGrants(ctx, q, actor)
	if err != nil {
		return p, fmt.Errorf("read SFTP workload grants: %w", err)
	}
	p.primary = &User{ID: actor, Perms: perms}
	p.workload = work
	return p, nil
}

// Allows checks one service duty on the exact registration. The original
// cluster:manage key covered all registrations, including offline ones.
func (p ClusterSFTPPolicy) Allows(cluster, uid, key string) bool {
	target := scope.WorkloadIdentity{Cluster: cluster, Namespace: "*", RegistrationUID: uid}
	if !target.Verified() {
		return false
	}
	switch key {
	case "sftp:endpoint:read", "sftp:endpoint:edit", "sftp:tokens:read", "sftp:tokens:issue", "sftp:tokens:revoke":
	default:
		return false
	}
	if p.primary.Can("cluster:manage", false, "", "") || p.primary.Can(key, true, cluster, "") {
		return true
	}
	for _, g := range p.workload {
		if g.Scope.Covers(target) && slices.Contains(g.Permissions, key) {
			return true
		}
	}
	return false
}

// CanRead reports whether either service settings section is available.
func (p ClusterSFTPPolicy) CanRead(cluster, uid string) bool {
	return p.Allows(cluster, uid, "sftp:endpoint:read") || p.Allows(cluster, uid, "sftp:tokens:read")
}

// authorizeSFTPManagement checks the original browser credential and both
// required duties under the same writer lock as an endpoint or token change.
// Bootstrap service credentials have no browser caller.
func (s *SessionStore) authorizeSFTPManagement(ctx context.Context, tx *sql.Tx, cluster, uid, view, action string) error {
	_, token := MCPTokenFromContext(ctx)
	_, sftp := SFTPCallerFromContext(ctx)
	if token || sftp {
		return ErrCredentialSessionChanged
	}
	u := UserFromContext(ctx)
	pin, pinned := ctx.Value(sftpRegistrationKey{}).(sftpRegistration)
	if !pinned && (u == nil || s.workloads == nil && u.browserDigest == "" && u.mcpDigest == "") {
		return nil
	}
	if !pinned || u == nil || pin.cluster != cluster || pin.uid != uid {
		return ErrCredentialSessionChanged
	}
	p, err := ReadClusterSFTPPolicy(ctx, tx, u.ID)
	if err != nil {
		return err
	}
	if !p.Allows(cluster, uid, view) || !p.Allows(cluster, uid, action) {
		return ErrCredentialSessionChanged
	}
	return nil
}
