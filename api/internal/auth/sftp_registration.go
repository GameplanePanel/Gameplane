package auth

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
)

type sftpRegistration struct{ cluster, uid string }
type sftpRegistrationKey struct{}

// WithSFTPRegistration pins a request that was authorized by its workload registration.
func WithSFTPRegistration(ctx context.Context, cluster, uid string) context.Context {
	return context.WithValue(ctx, sftpRegistrationKey{}, sftpRegistration{cluster, uid})
}

// SFTPRegistrationVersion lets the dashboard pin its form without exposing
// a raw registration UID to a caller with only SFTP duties.
func SFTPRegistrationVersion(ctx context.Context, cluster string) string {
	pin, ok := ctx.Value(sftpRegistrationKey{}).(sftpRegistration)
	if !ok || pin.cluster != cluster || pin.uid == "" {
		return ""
	}
	return registrationVersion(cluster, pin.uid)
}

func registrationVersion(cluster, uid string) string {
	sum := sha256.Sum256([]byte("sftp-registration\x00" + cluster + "\x00" + uid))
	return hex.EncodeToString(sum[:])
}

// SFTPEndpointVersion covers the address and fingerprint together. The empty
// endpoint has a distinct version on each registration too.
func SFTPEndpointVersion(registration, address, fingerprint string) string {
	if registration == "" {
		return ""
	}
	sum := sha256.Sum256([]byte("sftp-endpoint\x00" + registration + "\x00" + address + "\x00" + fingerprint))
	return hex.EncodeToString(sum[:])
}

func (s *SessionStore) sftpGeneration(ctx context.Context, cluster string) (string, error) {
	if s.workloads == nil {
		return "", nil
	}
	var uid string
	if registrations, ok := s.workloads.(interface {
		RegistrationUID(context.Context, string) (string, error)
	}); ok {
		var err error
		uid, err = registrations.RegistrationUID(ctx, cluster)
		if err != nil {
			return "", err
		}
	} else {
		target, err := s.workloads.ResolveWorkloadScope(ctx, cluster, "*")
		if err != nil {
			return "", err
		}
		if !target.Verified() || target.Cluster != cluster {
			return "", sql.ErrNoRows
		}
		uid = target.RegistrationUID
	}
	if uid == "" {
		return "", sql.ErrNoRows
	}
	if pin, ok := ctx.Value(sftpRegistrationKey{}).(sftpRegistration); ok && (pin.cluster != cluster || pin.uid != uid) {
		return "", sql.ErrNoRows
	}
	return uid, nil
}

func (s *SessionStore) validSFTPGeneration(ctx context.Context, cluster, uid string) bool {
	current, err := s.sftpGeneration(ctx, cluster)
	return err == nil && current == uid
}
