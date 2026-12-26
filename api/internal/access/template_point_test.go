package access

import (
	"context"
	"database/sql"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/GameplanePanel/gameplane/api/internal/db"
	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
)

func TestPointTemplateReadsFollowApprovalAndWithdrawal(t *testing.T) {
	f := inventoryPolicy(t)
	role, direct := target("role"), target("direct")
	for _, x := range []*Target{&role, &direct} {
		x.Template = fileOrigin
		x.Definitions = map[string]string{"config": "v1"}
	}
	f.direct(role, sa.Viewer)
	f.direct(direct, "", sa.Grant{Action: "server.view"}, sa.Grant{Action: "files.read",
		TemplatePermission: &sa.PermissionReference{Template: fileOrigin, ID: "config", Definition: "v1"}})

	// Each point lookup reads the three actor inputs, membership, Blocks
	// and one combined review. Only a usable role needs its links too.
	check := func(x Target, reads int, source string) Snapshot {
		t.Helper()
		snapshots, queries := inventoryReads(t, f, []Target{x})
		s := snapshots[0]
		if queries != reads {
			t.Fatalf("%s: %d point queries, want %d", x.Name, queries, reads)
		}
		d := checkedPath(t, s, "config/public.txt", source != "")
		if source != "" && (len(d.Grants) != 1 || d.Grants[0].Kind != source || d.Grants[0].Definition != "v1") {
			t.Fatalf("%s: unexpected reviewed source %+v", x.Name, d.Grants)
		}
		return s
	}
	check(role, 6, "")
	check(direct, 6, "")
	p := f.nextMapping(fileMapping("v1", "files.read", "config", "subtree"), 1)
	p.Declared[sa.Viewer] = []string{"config"}
	f.saveMapping(p)
	beforeRole := check(role, 7, "declared")
	beforeDirect := check(direct, 6, "direct-grant")
	f.exec("UPDATE access_template_permissions SET approval_epoch=2 WHERE template_identity=?", fileOrigin)
	if s, err := Load(t.Context(), f.replica, alex, direct); err == nil || !strings.Contains(err.Error(), "differs from its template review") || !reflect.DeepEqual(s, Snapshot{}) {
		t.Fatalf("permission with an unreviewed epoch returned %+v, %v", s, err)
	}
	f.saveMapping(emptyPublication(fileOrigin))
	afterRole := check(role, 6, "")
	afterDirect := check(direct, 6, "")
	if beforeRole.SameAuthority(afterRole) || beforeDirect.SameAuthority(afterDirect) {
		t.Fatal("a withdrawn permission survived the next request")
	}
}

func TestPointTemplateValidatesReviewBeforeGrantsAndPreservesSuspensions(t *testing.T) {
	f := inventoryPolicy(t)
	x := target("one")
	x.Template = "reviewed"
	x.Definitions = map[string]string{"see": "v1"}
	reject := func(message string) {
		t.Helper()
		s, err := Load(t.Context(), f.replica, alex, x)
		if err == nil || !strings.Contains(err.Error(), message) || !reflect.DeepEqual(s, Snapshot{}) {
			t.Fatalf("expected no authority and %q, got %+v, %v", message, s, err)
		}
	}
	f.exec("INSERT INTO access_template_reviews(template_identity,policy) VALUES('reviewed','invalid')")
	reject("decode template review")
	f.exec(`INSERT INTO access_template_permissions(template_identity,permission_id,definition,grant_json,approval_epoch)
		VALUES('reviewed','see','v1','invalid',1)`)
	reject("decode template review")
	f.exec("DELETE FROM access_template_reviews")
	reject("decode approved permission")

	// An unreadable definition neither authorizes nor proves a departure.
	// A removed declaration must suspend its epoch even with no assigned role.
	x.Unverified = map[string]bool{"see": true}
	if s := f.snap(x); len(s.Mismatches) != 0 || len(s.approved) != 0 {
		t.Fatal("unverified permission was used or suspended")
	}
	x.Unverified = nil
	x.Definitions = map[string]string{}
	if s := f.snap(x); !reflect.DeepEqual(s.Mismatches, []Suspension{{Permission: "see", Epoch: 1}}) || len(s.approved) != 0 {
		t.Fatalf("removed declaration was not suspended: %+v", s.Mismatches)
	}
	x.Definitions["see"] = "v1"
	if s := f.snap(x); len(s.Mismatches) != 0 || len(s.approved) != 0 {
		t.Fatal("restoring the definition bypassed the recorded suspension")
	}
	f.exec("UPDATE access_template_permissions SET approval_epoch=2")
	reject("decode approved permission")
}

type pointTemplateFault struct {
	db.Reader
	table string
	err   error
}

func (q pointTemplateFault) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	if !strings.Contains(query, "FROM "+q.table) {
		return q.Reader.QueryContext(ctx, query, args...)
	}
	if q.err != nil {
		return nil, q.err
	}
	// Return an unreadable row from the same database driver.
	return q.Reader.QueryContext(ctx, "SELECT NULL")
}

func TestPointTemplateReadErrorsDiscardPolicy(t *testing.T) {
	f := inventoryPolicy(t)
	x := target("one")
	x.Template = "reviewed"
	x.Definitions = map[string]string{"see": "v1"}
	f.direct(x, sa.Viewer)
	f.exec(`INSERT INTO access_template_permissions(template_identity,permission_id,definition,grant_json,approval_epoch)
		VALUES('reviewed','see','v1','{"action":"server.view"}',1)`)
	status(t, f.snap(x), req("server.view"), Permitted)
	for _, tc := range []struct{ table, scan string }{
		{"access_template_reviews", "scan permission approval"},
		{"access_template_contributions", "scan template contribution"},
	} {
		t.Run(tc.table, func(t *testing.T) {
			q := pointTemplateFault{Reader: f.replica.DB, table: tc.table, err: errors.New("read interrupted")}
			if s, err := LoadIn(t.Context(), q, alex, x); !errors.Is(err, q.err) || !reflect.DeepEqual(s, Snapshot{}) {
				t.Fatalf("query failure returned %+v, %v", s, err)
			}
			q.err = nil
			if s, err := LoadIn(t.Context(), q, alex, x); err == nil || !strings.Contains(err.Error(), tc.scan) || !reflect.DeepEqual(s, Snapshot{}) {
				t.Fatalf("scan failure returned %+v, %v", s, err)
			}
		})
	}
}
