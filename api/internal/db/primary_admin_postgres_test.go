//go:build postgres

package db

import (
	"os"
	"testing"
)

func TestUsablePrimaryAdminPostgresReplicas(t *testing.T) {
	a := newPostgresStore(t)
	var schema string
	if err := a.DB.QueryRowContext(t.Context(), "SELECT current_schema()").Scan(&schema); err != nil {
		t.Fatal(err)
	}
	b, err := Open(t.Context(), "postgres", dsnWithSearchPath(os.Getenv(postgresDSNEnv), schema))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = b.Close() })
	checkLastAdminAcrossReplicas(t, a, b)
}
