//go:build postgres

package db

import "testing"

func TestPostgresInvitationIssuerMigration(t *testing.T) {
	invitationIssuerMigration(t, openPostgresSchema(t))
}
