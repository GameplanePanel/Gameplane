package handlers

import (
	"net/http"
	"testing"

	"github.com/GameplanePanel/gameplane/api/internal/registry"
)

// CurseForge has no engine without the template's game id, so the update check
// must pass it on.
func TestModUpdates_CurseForgeUsesTheTemplateGameID(t *testing.T) {
	k := fakeKubeClient(
		newTemplateObj("minecraft", map[string]any{"provider": "curseforge", "curseforgeGameID": int64(432)}, []any{
			map[string]any{"id": "1.21.4-paper", "loader": "paper", "gameVersion": "1.21.4", "default": true},
		}),
		serverWithVersion("gameplane-games", "alpha", "minecraft", ""),
	)
	fp := &fakeVersionsProvider{byProject: map[string][]registry.Version{
		"238222": {{ID: "2", Files: []registry.File{{Filename: "jei-2.jar"}}}},
	}}
	var cfg registry.Config
	lister := &fakeModLister{mods: []installedMod{managedMod("jei-1.jar", "curseforge", "238222", "1")}}
	rr := do(t, mountUpdatesRouter(t, k, fakeSet{p: fp, cfgOut: &cfg}, lister), http.MethodGet, "/servers/alpha/mods/updates", nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("got %d %s", rr.Code, rr.Body)
	}
	if cfg.CurseForgeGameID != 432 {
		t.Errorf("CurseForgeGameID = %d, want 432", cfg.CurseForgeGameID)
	}
	if resp := decodeUpdates(t, rr.Body.Bytes()); len(resp.Updates) != 1 || len(resp.Errors) != 0 {
		t.Errorf("resp = %+v, want one update", resp)
	}
}
