package rbac

import (
	"testing"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
)

func TestSFTPRegistrationDiscoverySeparatesGenerationAndDuties(t *testing.T) {
	store := migratedStore(t)
	rt := &access.Runtime{Store: store}
	u := &auth.User{ID: 39}
	ctx := auth.WithUser(t.Context(), u)
	exec := func(stmt string) {
		t.Helper()
		if _, err := store.DB.ExecContext(ctx, stmt); err != nil {
			t.Fatal(err)
		}
	}
	exec("INSERT INTO roles(name) VALUES('base'),('endpoint'),('issue'),('tokens')")
	exec("INSERT INTO users(id,username,role) VALUES(39,'alex','base')")
	exec(`INSERT INTO user_role_bindings(user_id,role_name,cluster,namespace,binding_kind,registration_uid,namespace_uid) VALUES
		(39,'base','local','*','primary','',''),
		(39,'endpoint','lab','*','workload','lab-v1',''),
		(39,'issue','test','*','workload','test-v2',''),
		(39,'tokens','games','arena','workload','games-v1','arena-uid')`)
	exec(`INSERT INTO role_permissions(role_name,permission) VALUES
		('base','sftp:tokens:read'),('endpoint','sftp:endpoint:read'),
		('issue','sftp:tokens:issue'),('tokens','sftp:tokens:read')`)
	read := func() auth.ClusterSFTPPolicy {
		t.Helper()
		p, err := ReadClusterSFTPPolicy(ctx, rt, u)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	p := read()
	if !p.CanRead("local", "home") || !p.CanRead("lab", "lab-v1") || p.Allows("lab", "lab-v1", "sftp:tokens:read") {
		t.Fatal("endpoint metadata and service-token metadata were conflated")
	}
	for _, row := range [][2]string{{"lab", "lab-v2"}, {"test", "test-v2"}, {"games", "games-v1"}, {"other", "lab-v1"}} {
		if p.CanRead(row[0], row[1]) {
			t.Fatalf("disclosed registration %v", row)
		}
	}
	exec("INSERT INTO role_permissions(role_name,permission) VALUES('base','cluster:manage')")
	p = read()
	if !p.CanRead("lab", "lab-v2") || !p.Allows("lab", "lab-v2", "sftp:tokens:issue") || p.CanRead("lab", "") {
		t.Fatal("broad management requires a verified registration")
	}
	if mcp, err := ReadClusterSFTPPolicy(auth.WithMCPToken(ctx, 99), rt, u); err != nil || mcp.CanRead("lab", "lab-v1") {
		t.Fatalf("MCP inherited browser-only management: %v", err)
	}
	exec("UPDATE users SET suspended=1 WHERE id=39")
	if p = read(); p.CanRead("local", "home") || p.CanRead("lab", "lab-v1") {
		t.Fatal("suspended user retained service authority")
	}
	exec("UPDATE users SET suspended=0 WHERE id=39")
	exec("INSERT INTO member_account_invitations(user_id,registration_uid,namespace_uid,server_uid,email,session_epoch) VALUES(39,'','','','',0)")
	if p = read(); p.CanRead("local", "home") || p.CanRead("lab", "lab-v1") {
		t.Fatal("pending setup retained service authority")
	}
}
