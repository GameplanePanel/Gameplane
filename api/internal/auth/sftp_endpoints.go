package auth

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/GameplanePanel/gameplane/api/internal/db"
)

// SFTPClusterEndpoint is the SFTP endpoint an admin registered for a remote cluster (spec 040, US4).
type SFTPClusterEndpoint struct {
	Cluster            string    `json:"cluster"`
	Address            string    `json:"address"`
	HostKeyFingerprint string    `json:"hostKeyFingerprint"`
	UpdatedAt          time.Time `json:"updatedAt"`
}

// GetSFTPClusterEndpoint returns the registered endpoint of cluster. found is false when none is set.
func (s *SessionStore) GetSFTPClusterEndpoint(ctx context.Context, cluster string) (SFTPClusterEndpoint, bool, error) {
	uid, err := s.sftpGeneration(ctx, cluster)
	if err != nil {
		return SFTPClusterEndpoint{}, false, err
	}
	return readSFTPEndpoint(ctx, s.db.DB, cluster, uid)
}

func readSFTPEndpoint(ctx context.Context, q db.Reader, cluster, uid string) (SFTPClusterEndpoint, bool, error) {
	var (
		ep        = SFTPClusterEndpoint{Cluster: cluster}
		updatedAt string
	)
	err := q.QueryRowContext(ctx,
		`SELECT address, host_key_fingerprint, updated_at FROM sftp_cluster_endpoints WHERE cluster = ? AND registration_uid=?`, cluster, uid,
	).Scan(&ep.Address, &ep.HostKeyFingerprint, &updatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return SFTPClusterEndpoint{}, false, nil
	}
	if err != nil {
		return SFTPClusterEndpoint{}, false, fmt.Errorf("get sftp cluster endpoint: %w", err)
	}
	ep.UpdatedAt, err = time.Parse(time.RFC3339, updatedAt)
	if err != nil {
		return SFTPClusterEndpoint{}, false, fmt.Errorf("get sftp cluster endpoint: updated_at: %w", err)
	}
	return ep, true, nil
}

// SetSFTPClusterEndpoint stores the endpoint of ep.Cluster, replacing any earlier one, in one transaction.
func (s *SessionStore) SetSFTPClusterEndpoint(ctx context.Context, ep SFTPClusterEndpoint) (SFTPClusterEndpoint, error) {
	return s.SetSFTPClusterEndpointIfCurrent(ctx, ep, "")
}

// ErrSFTPEndpointChanged tells a writer to reload the remote registration.
var ErrSFTPEndpointChanged = errors.New("SFTP endpoint changed")

// SetSFTPClusterEndpointIfCurrent compares the reviewed state inside the same
// user-management transaction that authorizes and replaces the endpoint.
// Clients predating conditional edits omit the version.
func (s *SessionStore) SetSFTPClusterEndpointIfCurrent(ctx context.Context, ep SFTPClusterEndpoint, expected string) (SFTPClusterEndpoint, error) {
	// Resolve the live registration outside the writer lock. Only replace the
	// generation observed before that lookup, or another write for the same
	// live UID. A slow lookup must not overwrite a newer registration.
	var previous sql.NullString
	err := s.db.DB.QueryRowContext(ctx, "SELECT registration_uid FROM sftp_cluster_endpoints WHERE cluster=?", ep.Cluster).Scan(&previous)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return SFTPClusterEndpoint{}, fmt.Errorf("read previous SFTP endpoint generation: %w", err)
	}
	uid, err := s.sftpGeneration(ctx, ep.Cluster)
	if err != nil {
		return SFTPClusterEndpoint{}, err
	}
	tx, err := s.db.BeginUserManagement(ctx)
	if err != nil {
		return SFTPClusterEndpoint{}, fmt.Errorf("set sftp cluster endpoint: begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if err := s.authorizeSFTPManagement(ctx, tx, ep.Cluster, uid, "sftp:endpoint:read", "sftp:endpoint:edit"); err != nil {
		return SFTPClusterEndpoint{}, fmt.Errorf("authorize SFTP endpoint change: %w", err)
	}
	if expected != "" {
		prior, _, err := readSFTPEndpoint(ctx, tx, ep.Cluster, uid)
		if err != nil {
			return SFTPClusterEndpoint{}, err
		}
		if uid == "" || expected != SFTPEndpointVersion(registrationVersion(ep.Cluster, uid), prior.Address, prior.HostKeyFingerprint) {
			return SFTPClusterEndpoint{}, ErrSFTPEndpointChanged
		}
	}
	now := time.Now().UTC().Truncate(time.Second)
	res, err := tx.ExecContext(ctx,
		`INSERT INTO sftp_cluster_endpoints(cluster,address,host_key_fingerprint,updated_at,registration_uid)
		VALUES (?, ?, ?, ?, ?)
		ON CONFLICT (cluster) DO UPDATE SET address=excluded.address, host_key_fingerprint=excluded.host_key_fingerprint,
			updated_at=excluded.updated_at, registration_uid=excluded.registration_uid
		WHERE sftp_cluster_endpoints.registration_uid=excluded.registration_uid OR sftp_cluster_endpoints.registration_uid=?`,
		ep.Cluster, ep.Address, ep.HostKeyFingerprint, now.Format(time.RFC3339), uid, previous)
	if err != nil {
		return SFTPClusterEndpoint{}, fmt.Errorf("set sftp cluster endpoint: update: %w", err)
	}
	if n, err := res.RowsAffected(); err != nil {
		return SFTPClusterEndpoint{}, fmt.Errorf("set sftp cluster endpoint: rows: %w", err)
	} else if n != 1 {
		return SFTPClusterEndpoint{}, ErrCredentialSessionChanged
	}
	if err := tx.Commit(); err != nil {
		return SFTPClusterEndpoint{}, fmt.Errorf("set sftp cluster endpoint: commit: %w", err)
	}
	ep.UpdatedAt = now
	return ep, nil
}
