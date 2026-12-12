package auth

import (
	"context"
	"database/sql"
)

type sftpRegistration struct{ cluster, uid string }
type sftpRegistrationKey struct{}

// WithSFTPRegistration pins a request that was authorized by its workload registration.
func WithSFTPRegistration(ctx context.Context, cluster, uid string) context.Context {
	return context.WithValue(ctx, sftpRegistrationKey{}, sftpRegistration{cluster, uid})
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
