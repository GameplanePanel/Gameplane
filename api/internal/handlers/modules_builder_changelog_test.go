package handlers

import (
	"net/http"
	"slices"
	"strings"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/GameplanePanel/gameplane/gp-module/pkg/validator"
	"github.com/GameplanePanel/gameplane/modulenotes"
)

func TestBuilderChangelog(t *testing.T) {
	k := fakeKubeClient(newUploadSource("uploads"))
	r := mountModulesRouter(t, k)
	draft := decodeBody[BuilderScaffoldResponse](t, do(t, r, http.MethodPost, "/modules/builder/scaffold", BuilderScaffoldRequest{Name: "my-game"}), 200)
	if _, err := modulenotes.Parse([]byte(draft.ChangelogYaml), "1.0.0"); err != nil {
		t.Fatalf("scaffolded notes: %v\n%s", err, draft.ChangelogYaml)
	}

	validate := func(changelog string) []string {
		body := BuilderValidateRequest{ModuleYaml: draft.ModuleYaml, TemplateYaml: draft.TemplateYaml, ChangelogYaml: changelog}
		var files []string
		for _, f := range decodeBody[BuilderValidateResponse](t, do(t, r, http.MethodPost, "/modules/builder/validate", body), 200).Findings {
			if f.File == modulenotes.FileName {
				files = append(files, string(f.Level))
			}
		}
		return files
	}
	if got := validate(draft.ChangelogYaml); len(got) != 0 {
		t.Errorf("findings for good notes: %v", got)
	}
	if got := validate("releases: ["); !slices.Contains(got, string(validator.SeverityError)) {
		t.Errorf("findings for damaged notes: %v", got)
	}

	export := BuilderExportRequest{
		Name: "my-game", ModuleYaml: draft.ModuleYaml, TemplateYaml: draft.TemplateYaml, ReadmeMd: draft.ReadmeMd,
		TargetSource: "uploads", ChangelogYaml: "releases: [",
	}
	if rr := do(t, r, http.MethodPost, "/modules/builder/export", export); rr.Code != http.StatusBadRequest {
		t.Errorf("damaged notes exported: %d %s", rr.Code, rr.Body)
	}
	export.ChangelogYaml = strings.TrimSpace(draft.ChangelogYaml) + "\n"
	if rr := do(t, r, http.MethodPost, "/modules/builder/export", export); rr.Code != http.StatusCreated {
		t.Fatalf("export: %d %s", rr.Code, rr.Body)
	}
	cm, err := k.Typed.CoreV1().ConfigMaps("gameplane-system").Get(t.Context(), "module-upload-my-game", metav1.GetOptions{})
	if err != nil || string(cm.BinaryData[modulenotes.FileName]) != export.ChangelogYaml {
		t.Errorf("stored notes: %q err=%v", cm.BinaryData[modulenotes.FileName], err)
	}
}
