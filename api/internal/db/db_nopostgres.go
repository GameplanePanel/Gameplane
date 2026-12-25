//go:build !postgres

package db

import (
	"context"
	"errors"
	"time"
)

func openPostgres(_ context.Context, _ string, _ time.Duration) (*Store, error) {
	return nil, errors.New("postgres support not compiled in — rebuild with -tags postgres")
}
