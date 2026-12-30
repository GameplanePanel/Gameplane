package handlers

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/GameplanePanel/gameplane/addon"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
)

// sftpTokenDataKey is the Secret key that holds the SFTP service token.
const sftpTokenDataKey = "token"

// sftpTokenInterval is how often the token Secret is read again. The SFTP pod needs up to two minutes to see a
// changed Secret in its volume, so a replaced token works on both sides at about the same time.
const sftpTokenInterval = 30 * time.Second

// SFTPTokenFollower registers the service token of the SFTP add-on in this cluster (spec 040, spec 058), so its
// pod can log in without an admin step. The add-on can be installed long after the API started.
//
// Removing the add-on does not revoke the token: its Secret is kept for the next install, and a revoked token
// can never be registered again.
type SFTPTokenFollower struct {
	// Record returns the add-on's presence record, and false while it is not installed.
	Record func() (addon.SFTPRecord, bool)
	// Changed receives a value when an add-on appears, changes or goes. It may be nil.
	Changed <-chan struct{}
	Kube    *kube.Client
	// Namespace is the release namespace, where the Secret lives.
	Namespace string
	// Seed registers the token (auth.SessionStore.SeedSFTPServiceToken).
	Seed   func(ctx context.Context, raw string) error
	Logger *slog.Logger

	seeded  string
	lastErr string
}

// Run registers the token now, after each add-on change and when the Secret changes, until ctx ends.
func (f *SFTPTokenFollower) Run(ctx context.Context) {
	ticker := time.NewTicker(sftpTokenInterval)
	defer ticker.Stop()
	for {
		f.Sync(ctx)
		select {
		case <-ctx.Done():
			return
		case <-f.Changed:
		case <-ticker.C:
		}
	}
}

// Sync registers the token once. A failure is logged the first time and tried again on the next call.
func (f *SFTPTokenFollower) Sync(ctx context.Context) {
	err := f.sync(ctx)
	switch {
	case err == nil:
		f.lastErr = ""
	case ctx.Err() == nil && err.Error() != f.lastErr:
		f.lastErr = err.Error()
		f.Logger.Error("sftp: local service token not registered, SFTP logins fail until it is", "err", err)
	}
}

func (f *SFTPTokenFollower) sync(ctx context.Context) error {
	rec, installed := f.Record()
	if !installed || !rec.Local || rec.ServiceTokenSecret == "" {
		f.seeded = ""
		return nil
	}
	secrets := f.Kube.Secrets(f.Namespace)
	if secrets == nil {
		return errors.New("no access to Secrets in this cluster")
	}
	secret, err := secrets.Get(ctx, rec.ServiceTokenSecret, metav1.GetOptions{})
	if err != nil {
		return fmt.Errorf("read sftp service token secret: %w", err)
	}
	token := string(secret.Data[sftpTokenDataKey])
	if token == "" {
		return fmt.Errorf("sftp service token secret %s has no %q key", rec.ServiceTokenSecret, sftpTokenDataKey)
	}
	if token == f.seeded {
		return nil
	}
	if err := f.Seed(ctx, token); err != nil {
		return err
	}
	f.seeded = token
	return nil
}
