package handlers

import (
	"net/http"
	"strconv"
	"testing"

	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/db"
	"github.com/GameplanePanel/gameplane/api/internal/db/dbtest"
)

// sftpCredentialCount counts uid's SFTP keys and SFTP password.
func sftpCredentialCount(t *testing.T, store *db.Store, uid int64) int {
	t.Helper()
	var n int
	if err := store.DB.QueryRowContext(t.Context(), `
		SELECT (SELECT COUNT(*) FROM sftp_ssh_keys WHERE user_id = ?)
		     + (SELECT COUNT(*) FROM sftp_passwords WHERE user_id = ?)`, uid, uid).Scan(&n); err != nil {
		t.Fatalf("count sftp credentials: %v", err)
	}
	return n
}

// An admin password reset takes the account back from whoever held it, so the
// SFTP key and password they may have added must go too.
func TestUsers_ResetPasswordRemovesSFTPCredentials(t *testing.T) {
	auth.SetFastHashParams(t)
	srv, store, _ := newUsersServer(t, &auth.User{ID: 1, Role: "admin"})
	sessions := auth.NewSessionStore(store)
	reset := seedUser(t, store, "sftpreset", "viewer", "")
	other := seedUser(t, store, "sftpother", "viewer", "")
	for _, uid := range []int64{reset, other} {
		if _, err := sessions.AddSFTPKey(t.Context(), uid, "laptop", sftpTestEd25519Line(t)); err != nil {
			t.Fatalf("add key: %v", err)
		}
		if _, err := sessions.GenerateAndStoreSFTPPassword(t.Context(), uid, auth.SFTPPasswordMinLen); err != nil {
			t.Fatalf("sftp password: %v", err)
		}
	}

	code, _ := busyPost(t, srv.URL+"/users/"+strconv.FormatInt(reset, 10)+"/reset-password", `{"password":"longenoughpw1"}`)
	if code != http.StatusNoContent {
		t.Fatalf("reset password: status %d, want 204", code)
	}
	if n := sftpCredentialCount(t, store, reset); n != 0 {
		t.Errorf("reset account keeps %d SFTP credentials, want 0", n)
	}
	if n := sftpCredentialCount(t, store, other); n != 2 {
		t.Errorf("other account has %d SFTP credentials, want 2 (left alone)", n)
	}
}

// When the SFTP credentials cannot be removed, the whole reset is undone: the
// admin sees an error and the old password still stands.
func TestUsers_ResetPasswordUndoneWhenSFTPRemovalFails(t *testing.T) {
	srv, store, _ := newUsersServer(t, &auth.User{ID: 1, Role: "admin"})
	uid := seedUser(t, store, "sftpfail", "viewer", "originalpw123")
	pwHash := func() string {
		t.Helper()
		var h string
		if err := store.DB.QueryRowContext(t.Context(), `SELECT pw_hash FROM users WHERE id = ?`, uid).Scan(&h); err != nil {
			t.Fatalf("read pw_hash: %v", err)
		}
		return h
	}
	before := pwHash()
	dbtest.DropTable(t.Context(), t, store, "sftp_passwords")

	code, _ := busyPost(t, srv.URL+"/users/"+strconv.FormatInt(uid, 10)+"/reset-password", `{"password":"longenoughpw1"}`)
	if code != http.StatusInternalServerError {
		t.Fatalf("reset password: status %d, want 500", code)
	}
	if pwHash() != before {
		t.Error("password changed although the reset failed")
	}
}
