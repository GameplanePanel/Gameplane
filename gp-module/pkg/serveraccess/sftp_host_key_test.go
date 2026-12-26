package serveraccess

import "testing"

func TestSFTPHostKeySecret(t *testing.T) {
	t.Cleanup(func() { sftpHostKeySource.Store(nil) })

	if got := SFTPHostKeySecret(); got != "" {
		t.Fatalf("without a source = %q, want none", got)
	}

	name := ""
	FollowSFTPHostKeySecret(func() string { return name })
	if got := SFTPHostKeySecret(); got != "" {
		t.Fatalf("without the add-on = %q, want none", got)
	}
	if CredentialReserved("own-host-key", "Opaque", nil, SFTPHostKeySecret()) {
		t.Fatal("own-host-key is reserved without the add-on")
	}

	// The add-on is installed while the process runs.
	name = "own-host-key"
	if got := SFTPHostKeySecret(); got != "own-host-key" {
		t.Fatalf("with the add-on = %q, want own-host-key", got)
	}
	if !CredentialReserved("own-host-key", "Opaque", nil, SFTPHostKeySecret()) {
		t.Fatal("own-host-key is not reserved while the add-on uses it")
	}

	name = ""
	t.Setenv("GAMEPLANE_SFTP_HOST_KEY_SECRET", "from-env")
	if got := SFTPHostKeySecret(); got != "from-env" {
		t.Fatalf("from the environment = %q, want from-env", got)
	}
}
