package addon

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
)

// DefaultMigrationDir is where the main chart mounts MigrationConfigMap into
// the API. The volume is optional and nearly always empty.
const DefaultMigrationDir = "/etc/gameplane/addon-migration"

// ReadMigration returns the add-ons an upgrade could not install, with the
// reason. dir is a mounted MigrationConfigMap; a missing one means none.
func ReadMigration(dir string) (map[Name]Run, error) {
	folder := os.DirFS(dir)
	failed := map[Name]Run{}
	for _, n := range Names() {
		data, err := fs.ReadFile(folder, string(n))
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("read the failed move of %s: %w", n, err)
		}
		var run Run
		if err := json.Unmarshal(data, &run); err != nil {
			return nil, fmt.Errorf("decode the failed move of %s: %w", n, err)
		}
		failed[n] = run
	}
	return failed, nil
}
