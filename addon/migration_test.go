package addon

import (
	"os"
	"path/filepath"
	"testing"
)

func TestReadMigration(t *testing.T) {
	dir := t.TempDir()
	if failed, err := ReadMigration(filepath.Join(dir, "missing")); err != nil || len(failed) != 0 {
		t.Fatalf("missing volume = %v, %v", failed, err)
	}
	write := func(name, data string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("other", "not an add-on")
	write("sftp", `{"action":"install","version":"0.8.0","state":"failed","requestedBy":"helm upgrade","error":"no room"}`)
	failed, err := ReadMigration(dir)
	if err != nil || len(failed) != 1 {
		t.Fatalf("failed moves = %v, %v", failed, err)
	}
	if run := failed[SFTP]; run.State != RunFailed || run.Version != "0.8.0" || run.Error != "no room" {
		t.Fatalf("sftp = %+v", run)
	}
	write("dns", "{")
	if _, err := ReadMigration(dir); err == nil {
		t.Fatal("a broken entry was read")
	}
	if err := os.Remove(filepath.Join(dir, "dns")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "dns"), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadMigration(dir); err == nil {
		t.Fatal("a folder was read as an entry")
	}
}
