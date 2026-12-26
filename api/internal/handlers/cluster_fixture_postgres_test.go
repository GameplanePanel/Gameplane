//go:build postgres

package handlers

import "testing"

func TestPostgresClusterFixtureGeneratedIDs(t *testing.T) {
	checkClusterFixtureGeneratedIDs(t, newPostgresHandlerStore(t))
}
