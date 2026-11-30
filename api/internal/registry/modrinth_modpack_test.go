package registry

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

// Modrinth answers every version of a modpack whatever loader is asked, so a
// Forge server must not be offered the pack's Fabric-only versions (spec 035
// Q5, quickstart scenario 11).
func TestModrinthModpackVersionsFilterLoader(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`[
			{"id":"fab","name":"Fabric","version_number":"1.0","game_versions":["1.20.1"],"loaders":["fabric"],"date_published":"2025-03-01T00:00:00Z","files":[]},
			{"id":"forge","name":"Forge","version_number":"1.0","game_versions":["1.20.1"],"loaders":["Forge"],"date_published":"2025-02-01T00:00:00Z","files":[]},
			{"id":"both","name":"Both","version_number":"1.0","game_versions":["1.20.1"],"loaders":["fabric","forge"],"date_published":"2025-01-01T00:00:00Z","files":[]},
			{"id":"none","name":"None","version_number":"1.0","game_versions":["1.20.1"],"loaders":[],"date_published":"2024-01-01T00:00:00Z","files":[]}
		]`))
	}))
	defer srv.Close()
	m := testModrinth(srv.URL)

	for _, tc := range []struct {
		name   string
		filter Filter
		want   []string
	}{
		{"modpack on a forge server", Filter{Loader: "forge", GameVersion: "1.20.1", ProjectType: "modpack"}, []string{"forge", "both"}},
		{"modpack with no loader filter", Filter{ProjectType: "modpack"}, []string{"fab", "forge", "both", "none"}},
		{"mods keep Modrinth's own filter", Filter{Loader: "forge", GameVersion: "1.20.1"}, []string{"fab", "forge", "both", "none"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := m.Versions(context.Background(), "pack", tc.filter)
			if err != nil {
				t.Fatalf("Versions: %v", err)
			}
			ids := make([]string, 0, len(got))
			for _, v := range got {
				ids = append(ids, v.ID)
			}
			if len(ids) != len(tc.want) {
				t.Fatalf("ids = %v, want %v", ids, tc.want)
			}
			for i := range ids {
				if ids[i] != tc.want[i] {
					t.Fatalf("ids = %v, want %v", ids, tc.want)
				}
			}
		})
	}
}
