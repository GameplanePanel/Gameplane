// Unit tests (no build tag) of the pure parts of dns_zone_records.go: record
// ids, record validation per type, host names, record set decoding and the
// record set reads and writes over a fake dynamic client.

package handlers

import (
	"errors"
	"strings"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/GameplanePanel/gameplane/api/internal/kube"
)

func TestDNSRecordID(t *testing.T) {
	id := dnsRecordID("WWW.Example.com", "a")
	if len(id) != 16 {
		t.Fatalf("id = %q, want 16 hex characters", id)
	}
	if id != dnsRecordID("www.example.com", "A") {
		t.Fatal("id depends on the case of the name or type")
	}
	if id == dnsRecordID("www.example.com", "AAAA") || id == dnsRecordID("mc.example.com", "A") {
		t.Fatal("distinct records share an id")
	}
	if got := recordKey("WWW.Example.com", "cname"); got != "www.example.com|CNAME" {
		t.Fatalf("recordKey = %q", got)
	}
}

func TestRowForAndAdminSetName(t *testing.T) {
	rec := dnsRecord{Name: "www.example.com", Type: "A", TTL: 120, Values: []string{"192.0.2.1"}}
	row := rowFor(rec, dnsOwnerAdmin, "Published")
	if row.ID != dnsRecordID(rec.Name, rec.Type) || row.Name != rec.Name || row.Type != "A" || row.TTL != 120 {
		t.Fatalf("row = %+v", row)
	}
	if row.Owner != "admin" || row.State != "Published" || len(row.Values) != 1 {
		t.Fatalf("row = %+v", row)
	}
	if got := adminSetName("example-com"); got != "admin-example-com" {
		t.Fatalf("adminSetName = %q", got)
	}
}

func TestNormalizeDNSRecord(t *testing.T) {
	const zone = "example.com"
	tests := []struct {
		name    string
		in      dnsRecord
		ttl     int64
		want    dnsRecord
		wantErr string
	}{
		{
			name: "normalizes case, dot, type and values",
			in:   dnsRecord{Name: " WWW.Example.COM. ", Type: " a ", TTL: 120, Values: []string{" 192.0.2.1 "}},
			ttl:  300,
			want: dnsRecord{Name: "www.example.com", Type: "A", TTL: 120, Values: []string{"192.0.2.1"}},
		},
		{
			name: "at sign is the apex",
			in:   dnsRecord{Name: "@", Type: "TXT", TTL: 300, Values: []string{"v=spf1 -all"}},
			ttl:  300,
			want: dnsRecord{Name: zone, Type: "TXT", TTL: 300, Values: []string{"v=spf1 -all"}},
		},
		{
			name: "omitted ttl takes the zone default",
			in:   dnsRecord{Name: "mc.example.com", Type: "A", Values: []string{"192.0.2.2"}},
			ttl:  900,
			want: dnsRecord{Name: "mc.example.com", Type: "A", TTL: 900, Values: []string{"192.0.2.2"}},
		},
		{
			name: "ttl at both bounds",
			in:   dnsRecord{Name: "a.example.com", Type: "A", TTL: 86400, Values: []string{"192.0.2.3"}},
			ttl:  300,
			want: dnsRecord{Name: "a.example.com", Type: "A", TTL: 86400, Values: []string{"192.0.2.3"}},
		},
		{
			name: "apex MX is allowed",
			in:   dnsRecord{Name: zone, Type: "MX", TTL: 300, Values: []string{"10 mail.example.com"}},
			ttl:  300,
			want: dnsRecord{Name: zone, Type: "MX", TTL: 300, Values: []string{"10 mail.example.com"}},
		},
		{name: "empty name", in: dnsRecord{Type: "A", Values: []string{"192.0.2.1"}}, ttl: 300, wantErr: "name is required"},
		{name: "blank name", in: dnsRecord{Name: "  ", Type: "A", Values: []string{"192.0.2.1"}}, ttl: 300, wantErr: "name is required"},
		{name: "name with a space", in: dnsRecord{Name: "a b.example.com", Type: "A", Values: []string{"192.0.2.1"}}, ttl: 300, wantErr: "DNS name in lower case"},
		{name: "name over 253 characters", in: dnsRecord{Name: strings.Repeat("a.", 130) + zone, Type: "A", Values: []string{"192.0.2.1"}}, ttl: 300, wantErr: "DNS name in lower case"},
		{name: "name outside the zone", in: dnsRecord{Name: "www.other.com", Type: "A", Values: []string{"192.0.2.1"}}, ttl: 300, wantErr: "zone or a name below it"},
		{name: "sibling suffix is not below the zone", in: dnsRecord{Name: "notexample.com", Type: "A", Values: []string{"192.0.2.1"}}, ttl: 300, wantErr: "zone or a name below it"},
		{name: "unknown type", in: dnsRecord{Name: "a.example.com", Type: "PTR", Values: []string{"x"}}, ttl: 300, wantErr: "type must be one of"},
		{name: "SOA is not writable", in: dnsRecord{Name: zone, Type: "SOA", Values: []string{"x"}}, ttl: 300, wantErr: "type must be one of"},
		{name: "empty type", in: dnsRecord{Name: "a.example.com", Values: []string{"192.0.2.1"}}, ttl: 300, wantErr: "type must be one of"},
		{name: "apex NS", in: dnsRecord{Name: zone, Type: "NS", Values: []string{"ns.example.com"}}, ttl: 300, wantErr: "apex NS"},
		{name: "apex CNAME", in: dnsRecord{Name: "@", Type: "CNAME", Values: []string{"other.example.com"}}, ttl: 300, wantErr: "CNAME cannot sit at the zone apex"},
		{name: "ttl below the range", in: dnsRecord{Name: "a.example.com", Type: "A", TTL: 59, Values: []string{"192.0.2.1"}}, ttl: 300, wantErr: "ttl must be between"},
		{name: "ttl above the range", in: dnsRecord{Name: "a.example.com", Type: "A", TTL: 86401, Values: []string{"192.0.2.1"}}, ttl: 300, wantErr: "ttl must be between"},
		{name: "negative ttl", in: dnsRecord{Name: "a.example.com", Type: "A", TTL: -1, Values: []string{"192.0.2.1"}}, ttl: 300, wantErr: "ttl must be between"},
		{name: "default ttl out of range is refused too", in: dnsRecord{Name: "a.example.com", Type: "A", Values: []string{"192.0.2.1"}}, ttl: 10, wantErr: "ttl must be between"},
		{name: "blank value", in: dnsRecord{Name: "a.example.com", Type: "TXT", Values: []string{"ok", "   "}}, ttl: 300, wantErr: "values must be non-empty"},
		{name: "value over 1024 characters", in: dnsRecord{Name: "a.example.com", Type: "TXT", Values: []string{strings.Repeat("x", 1025)}}, ttl: 300, wantErr: "at most 1024 characters"},
		{name: "no values", in: dnsRecord{Name: "a.example.com", Type: "A"}, ttl: 300, wantErr: "between 1 and 32 values"},
		{name: "33 values", in: dnsRecord{Name: "a.example.com", Type: "TXT", Values: make33()}, ttl: 300, wantErr: "between 1 and 32 values"},
		{name: "CNAME with two values", in: dnsRecord{Name: "c.example.com", Type: "CNAME", Values: []string{"a.example.com", "b.example.com"}}, ttl: 300, wantErr: "exactly one value"},
		{name: "bad value names its index", in: dnsRecord{Name: "a.example.com", Type: "A", Values: []string{"192.0.2.1", "nope"}}, ttl: 300, wantErr: "values[1] must be an IPv4 address"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := normalizeDNSRecord(tc.in, zone, tc.ttl)
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("normalizeDNSRecord error = %v, want one containing %q", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("normalizeDNSRecord: %v", err)
			}
			if got.Name != tc.want.Name || got.Type != tc.want.Type || got.TTL != tc.want.TTL || strings.Join(got.Values, "|") != strings.Join(tc.want.Values, "|") {
				t.Fatalf("normalizeDNSRecord = %+v, want %+v", got, tc.want)
			}
		})
	}
}

// make33 returns 33 distinct TXT values, one more than a record set may hold.
func make33() []string {
	out := make([]string, 33)
	for i := range out {
		out[i] = "v" + strings.Repeat("x", i)
	}
	return out
}

func TestCheckDNSValue(t *testing.T) {
	tests := []struct {
		typ, value string
		wantErr    string
	}{
		{typ: "A", value: "192.0.2.1"},
		{typ: "A", value: "2001:db8::1", wantErr: "IPv4 address"},
		{typ: "A", value: "::ffff:192.0.2.1", wantErr: "IPv4 address"},
		{typ: "A", value: "192.0.2", wantErr: "IPv4 address"},
		{typ: "A", value: "", wantErr: "IPv4 address"},
		{typ: "AAAA", value: "2001:db8::1"},
		{typ: "AAAA", value: "192.0.2.1", wantErr: "IPv6 address"},
		{typ: "AAAA", value: "::ffff:192.0.2.1", wantErr: "not IPv4-mapped"},
		{typ: "AAAA", value: "fe80::1%eth0", wantErr: "IPv6 address"},
		{typ: "AAAA", value: "nope", wantErr: "IPv6 address"},
		{typ: "CNAME", value: "target.example.com."},
		{typ: "CNAME", value: "not a host!", wantErr: "host name for a CNAME"},
		{typ: "NS", value: "ns1.example.com"},
		{typ: "NS", value: "-bad-.example.com", wantErr: "host name for a NS"},
		{typ: "MX", value: "10 mail.example.com."},
		{typ: "MX", value: "0 mail.example.com"},
		{typ: "MX", value: "mail.example.com", wantErr: "<priority> <host>"},
		{typ: "MX", value: "10 mail.example.com extra", wantErr: "<priority> <host>"},
		{typ: "MX", value: "x mail.example.com", wantErr: "MX priority"},
		{typ: "MX", value: "70000 mail.example.com", wantErr: "MX priority"},
		{typ: "MX", value: "-1 mail.example.com", wantErr: "MX priority"},
		{typ: "MX", value: "10 bad!host", wantErr: "MX exchange"},
		{typ: "SRV", value: "10 5 25565 mc.example.com."},
		{typ: "SRV", value: "1 2 3", wantErr: "<priority> <weight> <port> <target>"},
		{typ: "SRV", value: "1 2 3 t.example.com extra", wantErr: "<priority> <weight> <port> <target>"},
		{typ: "SRV", value: "a 2 3 t.example.com", wantErr: "SRV priority, weight and port"},
		{typ: "SRV", value: "1 b 3 t.example.com", wantErr: "SRV priority, weight and port"},
		{typ: "SRV", value: "1 2 70000 t.example.com", wantErr: "SRV priority, weight and port"},
		{typ: "SRV", value: "1 2 3 bad!host", wantErr: "SRV target"},
		{typ: "SRV", value: "0 0 0 ."},
		{typ: "MX", value: "0 ."},
		{typ: "MX", value: "10 .", wantErr: "null MX"},
		{typ: "TXT", value: "anything at all, including = and \" characters"},
		{typ: "CAA", value: `0 issue "letsencrypt.org"`},
	}
	for _, tc := range tests {
		t.Run(tc.typ+" "+tc.value, func(t *testing.T) {
			err := checkDNSValue(tc.typ, tc.value)
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("checkDNSValue(%s, %q) = %v, want nil", tc.typ, tc.value, err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("checkDNSValue(%s, %q) = %v, want an error containing %q", tc.typ, tc.value, err, tc.wantErr)
			}
			if tc.value != "" && strings.Contains(err.Error(), tc.value) {
				t.Fatalf("error %q repeats the value", err)
			}
		})
	}
}

func TestValidDNSHostName(t *testing.T) {
	tests := []struct {
		in   string
		want bool
	}{
		{"example.com", true},
		{"example.com.", true},
		{"a", true},
		{"_sip._tcp.example.com", true},
		{"UPPER.Example.COM", true},
		{"a-b.example.com", true},
		{strings.Repeat("a", 63) + ".com", true},
		{"", false},
		{".", false},
		{"..", false},
		{"a..b", false},
		{"-a.example.com", false},
		{"a-.example.com", false},
		{"a b.example.com", false},
		{"bad!host", false},
		{strings.Repeat("a", 64) + ".com", false},
		{strings.Repeat("a.", 127) + "a", false},
	}
	for _, tc := range tests {
		name := tc.in
		if len(name) > 40 {
			name = name[:40]
		}
		t.Run(name, func(t *testing.T) {
			if got := validDNSHostName(tc.in); got != tc.want {
				t.Fatalf("validDNSHostName(%q) = %v, want %v", tc.in, got, tc.want)
			}
		})
	}
}

func TestSpecRecords(t *testing.T) {
	t.Run("no spec is an empty list", func(t *testing.T) {
		set := &unstructured.Unstructured{Object: map[string]any{"metadata": map[string]any{"name": "s"}}}
		recs, err := specRecords(set)
		if err != nil || len(recs) != 0 {
			t.Fatalf("specRecords = %v, %v, want an empty list", recs, err)
		}
	})
	t.Run("decodes records", func(t *testing.T) {
		set := dnsFxAdminSet("example.com", []any{
			dnsFxRec("www.example.com", "A", 300, "192.0.2.1", "192.0.2.2"),
			dnsFxRec("mail.example.com", "MX", 600, "10 mx.example.com"),
		}, nil)
		recs, err := specRecords(set)
		if err != nil {
			t.Fatalf("specRecords: %v", err)
		}
		if len(recs) != 2 || recs[0].Name != "www.example.com" || recs[0].TTL != 300 || len(recs[0].Values) != 2 || recs[1].Type != "MX" {
			t.Fatalf("records = %+v", recs)
		}
	})
	t.Run("records is not a list", func(t *testing.T) {
		set := dnsFxAdminSet("example.com", nil, nil)
		set.Object["spec"] = map[string]any{"records": "oops"}
		if _, err := specRecords(set); err == nil || !strings.Contains(err.Error(), "read records of") {
			t.Fatalf("specRecords error = %v, want a read error", err)
		}
	})
	t.Run("item is not an object", func(t *testing.T) {
		set := dnsFxAdminSet("example.com", []any{"oops"}, nil)
		if _, err := specRecords(set); err == nil || !strings.Contains(err.Error(), "is not an object") {
			t.Fatalf("specRecords error = %v, want an object error", err)
		}
	})
	t.Run("item does not decode", func(t *testing.T) {
		bad := dnsFxRec("www.example.com", "A", 300, "192.0.2.1")
		bad["ttl"] = "soon"
		set := dnsFxAdminSet("example.com", []any{bad}, nil)
		if _, err := specRecords(set); err == nil || !strings.Contains(err.Error(), "decode record of") {
			t.Fatalf("specRecords error = %v, want a decode error", err)
		}
	})
}

func TestStatusStates(t *testing.T) {
	set := dnsFxAdminSet("example.com", nil, []any{
		dnsFxStatus("example.com", "WWW.example.com", "a", "Published"),
		dnsFxStatus("example.com", "mc.example.com", "A", ""),
		dnsFxStatus("other.com", "www.other.com", "A", "Published"),
		"not an object",
	})
	got := statusStates(set, "example.com")
	if len(got) != 2 {
		t.Fatalf("states = %v, want two entries for the zone", got)
	}
	if got["www.example.com|A"] != "Published" {
		t.Fatalf("www state = %q, want Published (key is case-normalized)", got["www.example.com|A"])
	}
	if got["mc.example.com|A"] != "Pending" {
		t.Fatalf("mc state = %q, want Pending for an empty state", got["mc.example.com|A"])
	}
	if states := statusStates(dnsFxAdminSet("example.com", nil, nil), "example.com"); len(states) != 0 {
		t.Fatalf("states without status = %v, want none", states)
	}
}

func TestAdminRows(t *testing.T) {
	set := dnsFxAdminSet("example.com", []any{
		dnsFxRec("www.example.com", "A", 300, "192.0.2.1"),
		dnsFxRec("mc.example.com", "A", 300, "192.0.2.2"),
	}, []any{dnsFxStatus("example.com", "www.example.com", "A", "Published")})
	rows, err := adminRows(set, "example.com")
	if err != nil {
		t.Fatalf("adminRows: %v", err)
	}
	if len(rows) != 2 || rows[0].State != "Published" || rows[1].State != "Pending" || rows[0].Owner != "admin" {
		t.Fatalf("rows = %+v", rows)
	}

	broken := dnsFxAdminSet("example.com", nil, nil)
	broken.Object["spec"] = map[string]any{"records": "oops"}
	if _, err := adminRows(broken, "example.com"); err == nil {
		t.Fatal("adminRows accepted a record set whose records are not a list")
	}
}

func TestIndexOfRecord(t *testing.T) {
	recs := []dnsRecord{{Name: "a.example.com", Type: "A"}, {Name: "b.example.com", Type: "TXT"}}
	if got := indexOfRecord(recs, dnsRecordID("B.example.com", "txt")); got != 1 {
		t.Fatalf("index = %d, want 1", got)
	}
	if got := indexOfRecord(recs, "0000000000000000"); got != -1 {
		t.Fatalf("index = %d, want -1", got)
	}
	if got := indexOfRecord(nil, "x"); got != -1 {
		t.Fatalf("index in nil = %d, want -1", got)
	}
}

func TestGetAdminSet(t *testing.T) {
	ctx := t.Context()
	f := newDNSFx(t, dnsFxAdminSet("example.com", []any{dnsFxRec("www.example.com", "A", 300, "192.0.2.1")}, nil))
	set, err := getAdminSet(ctx, f.target(), "example-com")
	if err != nil || set == nil || set.GetName() != "admin-example-com" {
		t.Fatalf("getAdminSet = %v, %v", set, err)
	}
	set, err = getAdminSet(ctx, f.target(), "absent")
	if err != nil || set != nil {
		t.Fatalf("getAdminSet(absent) = %v, %v, want nil, nil", set, err)
	}
	boom := errors.New("apiserver down")
	dnsFxFail(f.dyn, "get", "dnsrecordsets", boom)
	if _, err := getAdminSet(ctx, f.target(), "example-com"); !errors.Is(err, boom) {
		t.Fatalf("getAdminSet error = %v, want the read error", err)
	}
}

func TestSaveAdminSet(t *testing.T) {
	ctx := t.Context()
	recs := []dnsRecord{{Name: "www.example.com", Type: "A", TTL: 300, Values: []string{"192.0.2.1"}}}

	t.Run("creates the set when none exists", func(t *testing.T) {
		f := newDNSFx(t)
		saved, err := saveAdminSet(ctx, f.target(), "example-com", "example.com", nil, recs)
		if err != nil {
			t.Fatalf("saveAdminSet: %v", err)
		}
		if saved.GetName() != "admin-example-com" || saved.GetNamespace() != dnsFxNS {
			t.Fatalf("saved = %s/%s", saved.GetNamespace(), saved.GetName())
		}
		if kind, _, _ := unstructured.NestedString(saved.Object, "spec", "owner", "kind"); kind != "Admin" {
			t.Fatalf("owner kind = %q, want Admin", kind)
		}
		if z, _, _ := unstructured.NestedString(saved.Object, "spec", "zone"); z != "example.com" {
			t.Fatalf("spec.zone = %q", z)
		}
		if got := f.adminRecords(ctx, "example.com"); len(got) != 1 || got[0].Name != "www.example.com" || got[0].TTL != 300 {
			t.Fatalf("stored records = %+v", got)
		}
	})

	t.Run("replaces the records of an existing set", func(t *testing.T) {
		existing := dnsFxAdminSet("example.com", []any{dnsFxRec("old.example.com", "A", 300, "192.0.2.9")},
			[]any{dnsFxStatus("example.com", "old.example.com", "A", "Published")})
		f := newDNSFx(t, existing)
		saved, err := saveAdminSet(ctx, f.target(), "example-com", "example.com", existing, recs)
		if err != nil {
			t.Fatalf("saveAdminSet: %v", err)
		}
		got, err := specRecords(saved)
		if err != nil || len(got) != 1 || got[0].Name != "www.example.com" {
			t.Fatalf("saved records = %+v, %v", got, err)
		}
		if st := statusStates(saved, "example.com"); st["old.example.com|A"] != "Published" {
			t.Fatalf("update dropped the set's status: %v", st)
		}
	})

	t.Run("create error", func(t *testing.T) {
		f := newDNSFx(t)
		boom := errors.New("create failed")
		dnsFxFail(f.dyn, "create", "dnsrecordsets", boom)
		if _, err := saveAdminSet(ctx, f.target(), "example-com", "example.com", nil, recs); !errors.Is(err, boom) {
			t.Fatalf("saveAdminSet error = %v, want the create error", err)
		}
	})

	t.Run("update error", func(t *testing.T) {
		existing := dnsFxAdminSet("example.com", []any{dnsFxRec("old.example.com", "A", 300, "192.0.2.9")}, nil)
		f := newDNSFx(t, existing)
		boom := errors.New("update failed")
		dnsFxFail(f.dyn, "update", "dnsrecordsets", boom)
		if _, err := saveAdminSet(ctx, f.target(), "example-com", "example.com", existing, recs); !errors.Is(err, boom) {
			t.Fatalf("saveAdminSet error = %v, want the update error", err)
		}
	})
}

func TestGameServerRows(t *testing.T) {
	ctx := t.Context()
	server := dnsFxServerSet("mc-a", "example.com",
		[]any{dnsFxRec("mc.example.com", "A", 60, "192.0.2.10"), dnsFxRec("unrouted.example.com", "A", 60, "192.0.2.11")},
		[]any{
			dnsFxStatus("example.com", "mc.example.com", "A", "Published"),
			dnsFxStatus("other.com", "unrouted.example.com", "A", "Published"),
		})
	admin := dnsFxAdminSet("example.com", []any{dnsFxRec("www.example.com", "A", 300, "192.0.2.1")},
		[]any{dnsFxStatus("example.com", "www.example.com", "A", "Published")})

	t.Run("lists only routed GameServer records", func(t *testing.T) {
		f := newDNSFx(t, server, admin)
		rows, err := f.target().gameServerRows(ctx, "example.com")
		if err != nil {
			t.Fatalf("gameServerRows: %v", err)
		}
		if len(rows) != 1 || rows[0].Name != "mc.example.com" || rows[0].Owner != "gameplane" || rows[0].State != "Published" || rows[0].TTL != 60 {
			t.Fatalf("rows = %+v", rows)
		}
		other, err := f.target().gameServerRows(ctx, "other.com")
		if err != nil || len(other) != 1 || other[0].Name != "unrouted.example.com" {
			t.Fatalf("rows for other.com = %+v, %v", other, err)
		}
	})

	t.Run("list error", func(t *testing.T) {
		f := newDNSFx(t, server)
		boom := errors.New("list failed")
		dnsFxFail(f.dyn, "list", "dnsrecordsets", boom)
		if _, err := f.target().gameServerRows(ctx, "example.com"); !errors.Is(err, boom) {
			t.Fatalf("gameServerRows error = %v, want the list error", err)
		}
	})

	t.Run("undecodable record set", func(t *testing.T) {
		broken := dnsFxServerSet("mc-broken", "example.com", nil, nil)
		broken.Object["spec"] = map[string]any{"owner": map[string]any{"kind": "GameServer"}, "records": "oops"}
		f := newDNSFx(t, broken)
		if _, err := f.target().gameServerRows(ctx, "example.com"); err == nil {
			t.Fatal("gameServerRows accepted a GameServer set whose records are not a list")
		}
	})
}

func TestServerOwns(t *testing.T) {
	ctx := t.Context()
	server := dnsFxServerSet("mc-a", "example.com",
		[]any{dnsFxRec("mc.example.com", "A", 60, "192.0.2.10")},
		[]any{dnsFxStatus("example.com", "mc.example.com", "A", "Published")})
	f := newDNSFx(t, server)

	owned, err := f.target().serverOwns(ctx, "example.com", dnsRecord{Name: "MC.example.com", Type: "a"})
	if err != nil || !owned {
		t.Fatalf("serverOwns = %v, %v, want true", owned, err)
	}
	owned, err = f.target().serverOwns(ctx, "example.com", dnsRecord{Name: "mc.example.com", Type: "TXT"})
	if err != nil || owned {
		t.Fatalf("serverOwns for another type = %v, %v, want false", owned, err)
	}
	owned, err = f.target().serverOwns(ctx, "example.com", dnsRecord{Name: "mc.example.com", Type: "CNAME"})
	if err != nil || !owned {
		t.Fatalf("serverOwns for a CNAME on a server name = %v, %v, want true", owned, err)
	}
	owned, err = f.target().serverOwns(ctx, "example.com", dnsRecord{Name: "mc.example.com", Type: "AAAA"})
	if err != nil || owned {
		t.Fatalf("serverOwns for an AAAA next to a server A = %v, %v, want false", owned, err)
	}
	owned, err = f.target().serverOwns(ctx, "other.com", dnsRecord{Name: "mc.example.com", Type: "A"})
	if err != nil || owned {
		t.Fatalf("serverOwns in another zone = %v, %v, want false", owned, err)
	}

	boom := errors.New("list failed")
	dnsFxFail(f.dyn, "list", "dnsrecordsets", boom)
	if _, err := f.target().serverOwns(ctx, "example.com", dnsRecord{Name: "mc.example.com", Type: "A"}); !errors.Is(err, boom) {
		t.Fatalf("serverOwns error = %v, want the list error", err)
	}
}

func TestGameServerRowsNameTheServer(t *testing.T) {
	// A GameServer row carries the owning server's name from spec.owner.name,
	// which the zone detail shows under the Gameplane chip.
	server := dnsFxServerSet("mc-a", "example.com",
		[]any{dnsFxRec("mc.example.com", "A", 60, "192.0.2.10")},
		[]any{dnsFxStatus("example.com", "mc.example.com", "A", "Published")})
	if err := unstructured.SetNestedField(server.Object, "mc-survival", "spec", "owner", "name"); err != nil {
		t.Fatalf("set owner name: %v", err)
	}
	f := newDNSFx(t, server)
	rows, err := f.target().gameServerRows(t.Context(), "example.com")
	if err != nil || len(rows) != 1 || rows[0].Server != "mc-survival" {
		t.Fatalf("rows = %+v, %v, want one row with server mc-survival", rows, err)
	}
}

func TestGameServerRowsSkipAdminSets(t *testing.T) {
	// An Admin set routed to the zone must never be listed as a GameServer record.
	admin := dnsFxAdminSet("example.com", []any{dnsFxRec("www.example.com", "A", 300, "192.0.2.1")},
		[]any{dnsFxStatus("example.com", "www.example.com", "A", "Published")})
	f := newDNSFx(t, admin)
	rows, err := f.target().gameServerRows(t.Context(), "example.com")
	if err != nil || len(rows) != 0 {
		t.Fatalf("rows = %+v, %v, want none", rows, err)
	}
	list, err := f.dyn.Resource(kube.GVRDNSRecordSet).List(t.Context(), metav1.ListOptions{})
	if err != nil || len(list.Items) != 1 {
		t.Fatalf("seeded sets = %d, %v", len(list.Items), err)
	}
}

func TestCNAMEConflict(t *testing.T) {
	recs := []dnsRecord{
		{Name: "www.example.com", Type: "A"},
		{Name: "alias.example.com", Type: "CNAME"},
		{Name: "mc.example.com", Type: "TXT"},
	}
	tests := []struct {
		name    string
		skip    int
		rec     dnsRecord
		wantErr string
	}{
		{name: "CNAME next to A is refused", skip: -1, rec: dnsRecord{Name: "www.example.com", Type: "CNAME"}, wantErr: "must be the only record"},
		{name: "A next to CNAME is refused", skip: -1, rec: dnsRecord{Name: "alias.example.com", Type: "A"}, wantErr: "cannot hold other records"},
		{name: "TXT next to CNAME is refused", skip: -1, rec: dnsRecord{Name: "alias.example.com", Type: "TXT"}, wantErr: "cannot hold other records"},
		{name: "same name and type is not a conflict", skip: -1, rec: dnsRecord{Name: "www.example.com", Type: "A"}},
		{name: "same CNAME name and type is not a conflict", skip: -1, rec: dnsRecord{Name: "alias.example.com", Type: "CNAME"}},
		{name: "different name is fine for a CNAME", skip: -1, rec: dnsRecord{Name: "other.example.com", Type: "CNAME"}},
		{name: "different name is fine for an A", skip: -1, rec: dnsRecord{Name: "other.example.com", Type: "A"}},
		{name: "skipped record is ignored for a CNAME", skip: 0, rec: dnsRecord{Name: "www.example.com", Type: "CNAME"}},
		{name: "skipped CNAME is ignored for an A", skip: 1, rec: dnsRecord{Name: "alias.example.com", Type: "A"}},
		{name: "skip does not hide another record", skip: 2, rec: dnsRecord{Name: "www.example.com", Type: "CNAME"}, wantErr: "must be the only record"},
		{name: "empty set", skip: -1, rec: dnsRecord{Name: "www.example.com", Type: "CNAME"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			set := recs
			if tc.name == "empty set" {
				set = nil
			}
			err := cnameConflict(set, tc.skip, tc.rec)
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("cnameConflict = %v, want nil", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("cnameConflict = %v, want an error containing %q", err, tc.wantErr)
			}
		})
	}
}

func TestServerConflict(t *testing.T) {
	rows := []dnsRecordRow{
		rowFor(dnsRecord{Name: "mc.example.com", Type: "A"}, dnsOwnerGameplane, "Published"),
		rowFor(dnsRecord{Name: "alias.example.com.", Type: "CNAME"}, dnsOwnerGameplane, "Published"),
	}
	tests := []struct {
		rec  dnsRecord
		want bool
	}{
		{dnsRecord{Name: "mc.example.com", Type: "A"}, true},
		{dnsRecord{Name: "MC.example.com", Type: "cname"}, true},
		{dnsRecord{Name: "mc.example.com", Type: "AAAA"}, false},
		{dnsRecord{Name: "mc.example.com", Type: "TXT"}, false},
		{dnsRecord{Name: "alias.example.com", Type: "TXT"}, true},
		{dnsRecord{Name: "other.example.com", Type: "CNAME"}, false},
	}
	for _, tc := range tests {
		if got := serverConflict(rows, tc.rec); got != tc.want {
			t.Errorf("serverConflict(%+v) = %v, want %v", tc.rec, got, tc.want)
		}
	}
}

func TestAdminStates(t *testing.T) {
	recs := []dnsRecord{
		{Name: "www.example.com", Type: "A", TTL: 300, Values: []string{"192.0.2.77"}},
		{Name: "mc.example.com", Type: "A", TTL: 300, Values: []string{"192.0.2.2"}},
		{Name: "new.example.com", Type: "A", TTL: 300, Values: []string{"192.0.2.3"}},
	}
	status := func() []any {
		www := dnsFxStatus("example.com", "www.example.com", "A", "Published")
		www["appliedValues"] = []any{"192.0.2.1"}
		mc := dnsFxStatus("example.com", "mc.example.com", "A", "Published")
		mc["appliedValues"] = []any{"192.0.2.2"}
		return []any{www, mc}
	}

	t.Run("published only where the applied values match", func(t *testing.T) {
		set := dnsFxAdminSet("example.com", nil, status())
		got := adminStates(set, "example.com", recs)
		if got["www.example.com|A"] != "Pending" || got["mc.example.com|A"] != "Published" || got["new.example.com|A"] != "Pending" {
			t.Fatalf("states = %v", got)
		}
	})

	t.Run("a status older than the spec is pending", func(t *testing.T) {
		set := dnsFxAdminSet("example.com", nil, status())
		set.SetGeneration(3)
		if err := unstructured.SetNestedField(set.Object, int64(2), "status", "observedGeneration"); err != nil {
			t.Fatal(err)
		}
		if got := adminStates(set, "example.com", recs); got["mc.example.com|A"] != "Pending" {
			t.Fatalf("states = %v, want mc Pending until the hub observes generation 3", got)
		}
		if err := unstructured.SetNestedField(set.Object, int64(3), "status", "observedGeneration"); err != nil {
			t.Fatal(err)
		}
		if got := adminStates(set, "example.com", recs); got["mc.example.com|A"] != "Published" {
			t.Fatalf("states = %v, want mc Published once observed", got)
		}
	})

	t.Run("other states pass through", func(t *testing.T) {
		set := dnsFxAdminSet("example.com", nil, []any{dnsFxStatus("example.com", "mc.example.com", "A", "NotPublished")})
		if got := adminStates(set, "example.com", recs); got["mc.example.com|A"] != "NotPublished" {
			t.Fatalf("states = %v", got)
		}
	})
}

func TestStatusApplied(t *testing.T) {
	with := dnsFxStatus("example.com", "WWW.example.com", "a", "Published")
	with["appliedValues"] = []any{"192.0.2.1", "192.0.2.2"}
	set := dnsFxAdminSet("example.com", nil, []any{
		with,
		dnsFxStatus("example.com", "mc.example.com", "A", "Published"),
		dnsFxStatus("other.com", "www.other.com", "A", "Published"),
		"not an object",
	})
	got := statusApplied(set, "example.com")
	if len(got) != 1 || len(got["www.example.com|A"]) != 2 || got["www.example.com|A"][1] != "192.0.2.2" {
		t.Fatalf("applied = %v, want only the www entry", got)
	}
}
