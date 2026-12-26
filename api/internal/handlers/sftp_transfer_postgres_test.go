//go:build postgres

package handlers

import "testing"

func TestPostgresSFTPTransferRevalidatesLiveBlocks(t *testing.T) {
	exerciseSFTPTransferBlocks(t, newPostgresHandlerStore)
}
