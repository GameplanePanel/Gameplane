//go:build postgres

package db

import "testing"

func TestFreshServerAccessPostgres(t *testing.T) {
	checkFreshServerAccess(t, newPostgresStore(t))
}
