// Unit tests (no build tag) of the record routes of dns_zone_records.go over
// fake dynamic and typed clients: list, create, update and delete of Admin
// records, refusal of GameServer-owned records, and the read and write errors.

package handlers

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

const dnsFxRecordsPath = dnsFxZonePath + "/records"

// recSeed is a hosted zone whose Admin set holds www (A, published) and mc (A, 600 s),
// and a GameServer set that the hub routed gs.example.com to.
func recSeed() []*unstructured.Unstructured {
	return []*unstructured.Unstructured{
		dnsFxHostedZone("example.com"),
		dnsFxAdminSet("example.com",
			[]any{dnsFxRec("www.example.com", "A", 300, "192.0.2.1"), dnsFxRec("mc.example.com", "A", 600, "192.0.2.2")},
			[]any{dnsFxStatus("example.com", "www.example.com", "A", "Published")}),
		dnsFxServerSet("mc-a", "example.com",
			[]any{dnsFxRec("gs.example.com", "A", 60, "192.0.2.50")},
			[]any{dnsFxStatus("example.com", "gs.example.com", "A", "Published")}),
	}
}

// newRecFx mounts the routes over the seed of recSeed.
func newRecFx(t *testing.T) *dnsFx {
	t.Helper()
	seed := recSeed()
	return newDNSFx(t, seed[0], seed[1], seed[2])
}

func recURL(name, typ string) string {
	return dnsFxRecordsPath + "/" + dnsRecordID(name, typ)
}

func TestDNSRecordsList(t *testing.T) {
	t.Run("hosted zone lists admin records then routed GameServer records", func(t *testing.T) {
		f := newRecFx(t)
		rr := f.admin(http.MethodGet, dnsFxRecordsPath, "")
		dnsFxWant(t, rr, http.StatusOK, "")
		items, _ := dnsFxJSON(t, rr)["items"].([]any)
		if len(items) != 3 {
			t.Fatalf("items = %v, want three rows", items)
		}
		type row struct{ name, owner, state string }
		var got []row
		for _, it := range items {
			m, _ := it.(map[string]any)
			got = append(got, row{m["name"].(string), m["owner"].(string), m["state"].(string)})
		}
		want := []row{
			{"www.example.com", "admin", "Published"},
			{"mc.example.com", "admin", "Pending"},
			{"gs.example.com", "gameplane", "Published"},
		}
		for i := range want {
			if got[i] != want[i] {
				t.Fatalf("rows = %v, want %v", got, want)
			}
		}
	})

	t.Run("hosted zone without an admin set lists only server records", func(t *testing.T) {
		seed := recSeed()
		f := newDNSFx(t, seed[0], seed[2])
		rr := f.admin(http.MethodGet, dnsFxRecordsPath, "")
		dnsFxWant(t, rr, http.StatusOK, "")
		if items, _ := dnsFxJSON(t, rr)["items"].([]any); len(items) != 1 {
			t.Fatalf("items = %v, want the one server record", items)
		}
	})

	t.Run("empty zone is an empty array", func(t *testing.T) {
		f := newDNSFx(t, dnsFxHostedZone("example.com"))
		rr := f.admin(http.MethodGet, dnsFxRecordsPath, "")
		dnsFxWant(t, rr, http.StatusOK, "")
		if !strings.Contains(rr.Body.String(), `"items":[]`) {
			t.Fatalf("body = %s, want an empty items array", rr.Body.String())
		}
	})

	t.Run("provider zone lists only server records and ignores an admin set", func(t *testing.T) {
		seed := recSeed()
		f := newDNSFx(t, dnsFxProviderZone("example.com", "cloudflare"), seed[1], seed[2])
		dnsFxFail(f.dyn, "get", "dnsrecordsets", errors.New("must not be read for a provider zone"))
		rr := f.admin(http.MethodGet, dnsFxRecordsPath, "")
		dnsFxWant(t, rr, http.StatusOK, "")
		items, _ := dnsFxJSON(t, rr)["items"].([]any)
		if len(items) != 1 {
			t.Fatalf("items = %v, want the one server record", items)
		}
		if m, _ := items[0].(map[string]any); m["owner"] != "gameplane" {
			t.Fatalf("row = %v", m)
		}
	})

	t.Run("unknown zone", func(t *testing.T) {
		f := newDNSFx(t)
		dnsFxWant(t, f.admin(http.MethodGet, "/dns/zones/absent/records", ""), http.StatusNotFound, "")
	})

	t.Run("admin set read error", func(t *testing.T) {
		f := newRecFx(t)
		dnsFxFail(f.dyn, "get", "dnsrecordsets", errors.New("apiserver down"))
		dnsFxWant(t, f.admin(http.MethodGet, dnsFxRecordsPath, ""), http.StatusInternalServerError, "")
	})

	t.Run("admin set that does not decode", func(t *testing.T) {
		seed := recSeed()
		seed[1].Object["spec"] = map[string]any{"records": "oops"}
		f := newDNSFx(t, seed[0], seed[1])
		dnsFxWant(t, f.admin(http.MethodGet, dnsFxRecordsPath, ""), http.StatusBadGateway, "")
	})

	t.Run("server record list error", func(t *testing.T) {
		f := newRecFx(t)
		dnsFxFail(f.dyn, "list", "dnsrecordsets", errors.New("apiserver down"))
		dnsFxWant(t, f.admin(http.MethodGet, dnsFxRecordsPath, ""), http.StatusInternalServerError, "")
	})
}

func TestDNSRecordsCreateRejects(t *testing.T) {
	tests := []struct {
		name   string
		body   string
		status int
		msgID  string
		detail string
	}{
		{name: "malformed json", body: `{"name":`, status: http.StatusBadRequest, msgID: "server.common.invalid_json"},
		{name: "unknown field", body: `{"name":"a.example.com","type":"A","values":["192.0.2.1"],"owner":"x"}`, status: http.StatusBadRequest, msgID: "server.common.invalid_json"},
		{name: "name outside the zone", body: `{"name":"a.other.com","type":"A","values":["192.0.2.1"]}`, status: http.StatusUnprocessableEntity, msgID: "server.dns.record_invalid", detail: "zone or a name below it"},
		{name: "unknown type", body: `{"name":"a.example.com","type":"PTR","values":["x"]}`, status: http.StatusUnprocessableEntity, msgID: "server.dns.record_invalid", detail: "type must be one of"},
		{name: "ttl out of range", body: `{"name":"a.example.com","type":"A","ttl":10,"values":["192.0.2.1"]}`, status: http.StatusUnprocessableEntity, msgID: "server.dns.record_invalid", detail: "ttl must be between"},
		{name: "no values", body: `{"name":"a.example.com","type":"A"}`, status: http.StatusUnprocessableEntity, msgID: "server.dns.record_invalid", detail: "between 1 and 32 values"},
		{name: "bad value", body: `{"name":"a.example.com","type":"A","values":["nope"]}`, status: http.StatusUnprocessableEntity, msgID: "server.dns.record_invalid", detail: "values[0]"},
		{name: "duplicate of an admin record", body: `{"name":"WWW.example.com.","type":"a","values":["192.0.2.9"]}`, status: http.StatusConflict, msgID: "server.dns.record_exists"},
		{name: "duplicate of a server record", body: `{"name":"gs.example.com","type":"A","values":["192.0.2.9"]}`, status: http.StatusConflict, msgID: "server.dns.record_exists"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			f := newRecFx(t)
			rr := f.admin(http.MethodPost, dnsFxRecordsPath, tc.body)
			dnsFxWant(t, rr, tc.status, tc.msgID)
			if tc.detail != "" && !strings.Contains(rr.Body.String(), tc.detail) {
				t.Fatalf("body = %s, want the detail %q", rr.Body.String(), tc.detail)
			}
			if got := f.adminRecords(t.Context(), "example.com"); len(got) != 2 {
				t.Fatalf("a refused create changed the admin records: %+v", got)
			}
		})
	}

	t.Run("unknown zone", func(t *testing.T) {
		f := newDNSFx(t)
		dnsFxWant(t, f.admin(http.MethodPost, "/dns/zones/absent/records", `{"name":"a.example.com","type":"A","values":["192.0.2.1"]}`), http.StatusNotFound, "")
	})

	t.Run("provider zone", func(t *testing.T) {
		f := newDNSFx(t, dnsFxProviderZone("example.com", "cloudflare"))
		rr := f.admin(http.MethodPost, dnsFxRecordsPath, `{"name":"a.example.com","type":"A","values":["192.0.2.1"]}`)
		dnsFxWant(t, rr, http.StatusConflict, "server.dns.zone_not_hosted")
	})

	t.Run("admin set read error", func(t *testing.T) {
		f := newRecFx(t)
		dnsFxFail(f.dyn, "get", "dnsrecordsets", errors.New("apiserver down"))
		dnsFxWant(t, f.admin(http.MethodPost, dnsFxRecordsPath, `{"name":"a.example.com","type":"A","values":["192.0.2.1"]}`), http.StatusInternalServerError, "")
	})

	t.Run("admin set that does not decode", func(t *testing.T) {
		seed := recSeed()
		seed[1].Object["spec"] = map[string]any{"records": "oops"}
		f := newDNSFx(t, seed[0], seed[1])
		dnsFxWant(t, f.admin(http.MethodPost, dnsFxRecordsPath, `{"name":"a.example.com","type":"A","values":["192.0.2.1"]}`), http.StatusBadGateway, "")
	})

	t.Run("server record list error", func(t *testing.T) {
		f := newRecFx(t)
		dnsFxFail(f.dyn, "list", "dnsrecordsets", errors.New("apiserver down"))
		dnsFxWant(t, f.admin(http.MethodPost, dnsFxRecordsPath, `{"name":"a.example.com","type":"A","values":["192.0.2.1"]}`), http.StatusInternalServerError, "")
	})

	t.Run("save error on an existing set", func(t *testing.T) {
		f := newRecFx(t)
		dnsFxFail(f.dyn, "update", "dnsrecordsets", errors.New("apiserver down"))
		dnsFxWant(t, f.admin(http.MethodPost, dnsFxRecordsPath, `{"name":"a.example.com","type":"A","values":["192.0.2.1"]}`), http.StatusInternalServerError, "")
	})

	t.Run("save error creating the set", func(t *testing.T) {
		f := newDNSFx(t, dnsFxHostedZone("example.com"))
		dnsFxFail(f.dyn, "create", "dnsrecordsets", errors.New("apiserver down"))
		dnsFxWant(t, f.admin(http.MethodPost, dnsFxRecordsPath, `{"name":"a.example.com","type":"A","values":["192.0.2.1"]}`), http.StatusInternalServerError, "")
	})
}

func TestDNSRecordsCreateLimit(t *testing.T) {
	full := make([]any, 0, dnsMaxRecordsPerZone)
	for i := range dnsMaxRecordsPerZone {
		full = append(full, dnsFxRec(fmt.Sprintf("h%d.example.com", i), "A", 300, "192.0.2.1"))
	}
	f := newDNSFx(t, dnsFxHostedZone("example.com"), dnsFxAdminSet("example.com", full, nil))
	rr := f.admin(http.MethodPost, dnsFxRecordsPath, `{"name":"extra.example.com","type":"A","values":["192.0.2.2"]}`)
	dnsFxWant(t, rr, http.StatusUnprocessableEntity, "server.dns.record_invalid")
	if !strings.Contains(rr.Body.String(), "at most 64") {
		t.Fatalf("body = %s, want the limit named", rr.Body.String())
	}
	if got := f.adminRecords(t.Context(), "example.com"); len(got) != dnsMaxRecordsPerZone {
		t.Fatalf("records = %d, want %d", len(got), dnsMaxRecordsPerZone)
	}
}

func TestDNSRecordsCreateSucceeds(t *testing.T) {
	t.Run("creates the set on the first record and takes the zone default ttl", func(t *testing.T) {
		zone := dnsFxZoneObj("example-com", "example.com", "Hosted", map[string]any{"hosted": dnsFxHostedMap(), "defaultTTL": int64(900)})
		f := newDNSFx(t, zone)
		rr := f.admin(http.MethodPost, dnsFxRecordsPath, `{"name":"@","type":"txt","values":[" v=spf1 -all "]}`)
		dnsFxWant(t, rr, http.StatusCreated, "")
		got := dnsFxJSON(t, rr)
		if got["name"] != "example.com" || got["type"] != "TXT" || got["ttl"] != float64(900) || got["owner"] != "admin" || got["state"] != "Pending" {
			t.Fatalf("row = %v", got)
		}
		if got["id"] != dnsRecordID("example.com", "TXT") {
			t.Fatalf("id = %v, want the hash of the normalized name and type", got["id"])
		}
		if vals, _ := got["values"].([]any); len(vals) != 1 || vals[0] != "v=spf1 -all" {
			t.Fatalf("values = %v, want the trimmed value", got["values"])
		}
		if stored := f.adminRecords(t.Context(), "example.com"); len(stored) != 1 || stored[0].TTL != 900 {
			t.Fatalf("stored = %+v", stored)
		}
	})

	t.Run("appends to an existing set", func(t *testing.T) {
		f := newRecFx(t)
		rr := f.admin(http.MethodPost, dnsFxRecordsPath, `{"name":"new.example.com","type":"A","ttl":120,"values":["192.0.2.7","192.0.2.8"]}`)
		dnsFxWant(t, rr, http.StatusCreated, "")
		stored := f.adminRecords(t.Context(), "example.com")
		if len(stored) != 3 || stored[2].Name != "new.example.com" || stored[2].TTL != 120 || len(stored[2].Values) != 2 {
			t.Fatalf("stored = %+v", stored)
		}
	})

	t.Run("same name with another type is a separate record", func(t *testing.T) {
		f := newRecFx(t)
		rr := f.admin(http.MethodPost, dnsFxRecordsPath, `{"name":"www.example.com","type":"AAAA","values":["2001:db8::1"]}`)
		dnsFxWant(t, rr, http.StatusCreated, "")
		if stored := f.adminRecords(t.Context(), "example.com"); len(stored) != 3 {
			t.Fatalf("stored = %+v", stored)
		}
	})
}

func TestDNSRecordsUpdate(t *testing.T) {
	wwwID := recURL("www.example.com", "A")

	t.Run("values change and the state goes back to pending", func(t *testing.T) {
		f := newRecFx(t)
		rr := f.admin(http.MethodPut, wwwID, `{"values":["192.0.2.77"]}`)
		dnsFxWant(t, rr, http.StatusOK, "")
		got := dnsFxJSON(t, rr)
		if got["name"] != "www.example.com" || got["type"] != "A" || got["ttl"] != float64(300) || got["state"] != "Pending" {
			t.Fatalf("row = %v, want the edited record Pending", got)
		}
		if vals, _ := got["values"].([]any); len(vals) != 1 || vals[0] != "192.0.2.77" {
			t.Fatalf("values = %v", got["values"])
		}
	})

	t.Run("an edit that changes nothing keeps the published state", func(t *testing.T) {
		f := newRecFx(t)
		rr := f.admin(http.MethodPut, wwwID, `{"values":["192.0.2.1"]}`)
		dnsFxWant(t, rr, http.StatusOK, "")
		if got := dnsFxJSON(t, rr); got["state"] != "Published" {
			t.Fatalf("row = %v, want Published for an unchanged record", got)
		}
	})

	t.Run("a ttl change goes back to pending", func(t *testing.T) {
		f := newRecFx(t)
		rr := f.admin(http.MethodPut, wwwID, `{"ttl":900,"values":["192.0.2.1"]}`)
		dnsFxWant(t, rr, http.StatusOK, "")
		if got := dnsFxJSON(t, rr); got["state"] != "Pending" {
			t.Fatalf("row = %v, want Pending after a ttl change", got)
		}
	})

	t.Run("rename gives a new id and a pending state", func(t *testing.T) {
		f := newRecFx(t)
		rr := f.admin(http.MethodPut, wwwID, `{"name":"web.example.com","values":["192.0.2.1"]}`)
		dnsFxWant(t, rr, http.StatusOK, "")
		got := dnsFxJSON(t, rr)
		if got["id"] != dnsRecordID("web.example.com", "A") || got["state"] != "Pending" {
			t.Fatalf("row = %v", got)
		}
		stored := f.adminRecords(t.Context(), "example.com")
		if len(stored) != 2 || stored[0].Name != "web.example.com" {
			t.Fatalf("stored = %+v, want the record renamed in place", stored)
		}
	})

	t.Run("type change", func(t *testing.T) {
		f := newRecFx(t)
		rr := f.admin(http.MethodPut, wwwID, `{"type":"aaaa","values":["2001:db8::5"]}`)
		dnsFxWant(t, rr, http.StatusOK, "")
		if got := dnsFxJSON(t, rr); got["type"] != "AAAA" || got["id"] != dnsRecordID("www.example.com", "AAAA") {
			t.Fatalf("row = %v", got)
		}
	})

	t.Run("blank name and type keep the record's own", func(t *testing.T) {
		f := newRecFx(t)
		rr := f.admin(http.MethodPut, wwwID, `{"name":"  ","type":" ","ttl":900,"values":["192.0.2.3"]}`)
		dnsFxWant(t, rr, http.StatusOK, "")
		if got := dnsFxJSON(t, rr); got["name"] != "www.example.com" || got["type"] != "A" || got["ttl"] != float64(900) {
			t.Fatalf("row = %v", got)
		}
	})

	t.Run("renaming onto itself is not a conflict", func(t *testing.T) {
		f := newRecFx(t)
		dnsFxWant(t, f.admin(http.MethodPut, wwwID, `{"name":"WWW.example.com.","values":["192.0.2.4"]}`), http.StatusOK, "")
	})

	rejects := []struct {
		name   string
		path   string
		body   string
		status int
		msgID  string
	}{
		{name: "malformed json", path: wwwID, body: `{"values":`, status: http.StatusBadRequest, msgID: "server.common.invalid_json"},
		{name: "no values", path: wwwID, body: `{"ttl":600}`, status: http.StatusUnprocessableEntity, msgID: "server.dns.record_invalid"},
		{name: "invalid value", path: wwwID, body: `{"values":["nope"]}`, status: http.StatusUnprocessableEntity, msgID: "server.dns.record_invalid"},
		{name: "rename onto another admin record", path: wwwID, body: `{"name":"mc.example.com","values":["192.0.2.1"]}`, status: http.StatusConflict, msgID: "server.dns.record_exists"},
		{name: "rename onto a server record", path: wwwID, body: `{"name":"gs.example.com","values":["192.0.2.1"]}`, status: http.StatusConflict, msgID: "server.dns.record_exists"},
		{name: "unknown id", path: dnsFxRecordsPath + "/0123456789abcdef", body: `{"values":["192.0.2.1"]}`, status: http.StatusNotFound},
		{name: "server record id", path: recURL("gs.example.com", "A"), body: `{"values":["192.0.2.1"]}`, status: http.StatusForbidden, msgID: "server.dns.owned_by_gameplane"},
		{name: "unknown zone", path: "/dns/zones/absent/records/0123456789abcdef", body: `{"values":["192.0.2.1"]}`, status: http.StatusNotFound},
	}
	for _, tc := range rejects {
		t.Run(tc.name, func(t *testing.T) {
			f := newRecFx(t)
			dnsFxWant(t, f.admin(http.MethodPut, tc.path, tc.body), tc.status, tc.msgID)
			stored := f.adminRecords(t.Context(), "example.com")
			if len(stored) != 2 || stored[0].Values[0] != "192.0.2.1" {
				t.Fatalf("a refused update changed the admin records: %+v", stored)
			}
		})
	}

	t.Run("provider zone refuses an unknown id and a server record id", func(t *testing.T) {
		seed := recSeed()
		f := newDNSFx(t, dnsFxProviderZone("example.com", "cloudflare"), seed[2])
		dnsFxWant(t, f.admin(http.MethodPut, dnsFxRecordsPath+"/0123456789abcdef", `{"values":["192.0.2.1"]}`), http.StatusNotFound, "")
		dnsFxWant(t, f.admin(http.MethodPut, recURL("gs.example.com", "A"), `{"values":["192.0.2.1"]}`), http.StatusForbidden, "server.dns.owned_by_gameplane")
	})

	t.Run("lookup of a non-admin id fails to list server records", func(t *testing.T) {
		f := newRecFx(t)
		dnsFxFail(f.dyn, "list", "dnsrecordsets", errors.New("apiserver down"))
		dnsFxWant(t, f.admin(http.MethodPut, dnsFxRecordsPath+"/0123456789abcdef", `{"values":["192.0.2.1"]}`), http.StatusInternalServerError, "")
	})

	t.Run("server ownership check fails", func(t *testing.T) {
		f := newRecFx(t)
		dnsFxFail(f.dyn, "list", "dnsrecordsets", errors.New("apiserver down"))
		dnsFxWant(t, f.admin(http.MethodPut, wwwID, `{"values":["192.0.2.1"]}`), http.StatusInternalServerError, "")
	})

	t.Run("save error", func(t *testing.T) {
		f := newRecFx(t)
		dnsFxFail(f.dyn, "update", "dnsrecordsets", errors.New("apiserver down"))
		dnsFxWant(t, f.admin(http.MethodPut, wwwID, `{"values":["192.0.2.1"]}`), http.StatusInternalServerError, "")
	})

	t.Run("admin set read error", func(t *testing.T) {
		f := newRecFx(t)
		dnsFxFail(f.dyn, "get", "dnsrecordsets", errors.New("apiserver down"))
		dnsFxWant(t, f.admin(http.MethodPut, wwwID, `{"values":["192.0.2.1"]}`), http.StatusInternalServerError, "")
	})

	t.Run("admin set that does not decode", func(t *testing.T) {
		seed := recSeed()
		seed[1].Object["spec"] = map[string]any{"records": "oops"}
		f := newDNSFx(t, seed[0], seed[1])
		dnsFxWant(t, f.admin(http.MethodPut, wwwID, `{"values":["192.0.2.1"]}`), http.StatusBadGateway, "")
	})
}

func TestDNSRecordsDelete(t *testing.T) {
	wwwID := recURL("www.example.com", "A")

	t.Run("removes the record and keeps the others in order", func(t *testing.T) {
		seed := recSeed()
		set := dnsFxAdminSet("example.com", []any{
			dnsFxRec("a.example.com", "A", 300, "192.0.2.1"),
			dnsFxRec("b.example.com", "A", 300, "192.0.2.2"),
			dnsFxRec("c.example.com", "A", 300, "192.0.2.3"),
		}, nil)
		f := newDNSFx(t, seed[0], set)
		dnsFxWant(t, f.admin(http.MethodDelete, recURL("b.example.com", "A"), ""), http.StatusNoContent, "")
		stored := f.adminRecords(t.Context(), "example.com")
		if len(stored) != 2 || stored[0].Name != "a.example.com" || stored[1].Name != "c.example.com" {
			t.Fatalf("stored = %+v", stored)
		}
	})

	t.Run("removes the first and the last record", func(t *testing.T) {
		f := newRecFx(t)
		dnsFxWant(t, f.admin(http.MethodDelete, wwwID, ""), http.StatusNoContent, "")
		dnsFxWant(t, f.admin(http.MethodDelete, recURL("mc.example.com", "A"), ""), http.StatusNoContent, "")
		if stored := f.adminRecords(t.Context(), "example.com"); len(stored) != 0 {
			t.Fatalf("stored = %+v, want an empty set", stored)
		}
	})

	rejects := []struct {
		name   string
		path   string
		status int
		msgID  string
	}{
		{name: "unknown id", path: dnsFxRecordsPath + "/0123456789abcdef", status: http.StatusNotFound},
		{name: "server record id", path: recURL("gs.example.com", "A"), status: http.StatusForbidden, msgID: "server.dns.owned_by_gameplane"},
		{name: "unknown zone", path: "/dns/zones/absent/records/0123456789abcdef", status: http.StatusNotFound},
	}
	for _, tc := range rejects {
		t.Run(tc.name, func(t *testing.T) {
			f := newRecFx(t)
			dnsFxWant(t, f.admin(http.MethodDelete, tc.path, ""), tc.status, tc.msgID)
			if stored := f.adminRecords(t.Context(), "example.com"); len(stored) != 2 {
				t.Fatalf("a refused delete changed the admin records: %+v", stored)
			}
		})
	}

	t.Run("zone without an admin set", func(t *testing.T) {
		f := newDNSFx(t, dnsFxHostedZone("example.com"))
		dnsFxWant(t, f.admin(http.MethodDelete, dnsFxRecordsPath+"/0123456789abcdef", ""), http.StatusNotFound, "")
	})

	t.Run("provider zone refuses a server record id", func(t *testing.T) {
		seed := recSeed()
		f := newDNSFx(t, dnsFxProviderZone("example.com", "cloudflare"), seed[2])
		dnsFxWant(t, f.admin(http.MethodDelete, recURL("gs.example.com", "A"), ""), http.StatusForbidden, "server.dns.owned_by_gameplane")
	})

	t.Run("lookup of a non-admin id fails to list server records", func(t *testing.T) {
		f := newRecFx(t)
		dnsFxFail(f.dyn, "list", "dnsrecordsets", errors.New("apiserver down"))
		dnsFxWant(t, f.admin(http.MethodDelete, dnsFxRecordsPath+"/0123456789abcdef", ""), http.StatusInternalServerError, "")
	})

	t.Run("save error", func(t *testing.T) {
		f := newRecFx(t)
		dnsFxFail(f.dyn, "update", "dnsrecordsets", errors.New("apiserver down"))
		dnsFxWant(t, f.admin(http.MethodDelete, wwwID, ""), http.StatusInternalServerError, "")
	})

	t.Run("admin set read error", func(t *testing.T) {
		f := newRecFx(t)
		dnsFxFail(f.dyn, "get", "dnsrecordsets", errors.New("apiserver down"))
		dnsFxWant(t, f.admin(http.MethodDelete, wwwID, ""), http.StatusInternalServerError, "")
	})

	t.Run("admin set that does not decode", func(t *testing.T) {
		seed := recSeed()
		seed[1].Object["spec"] = map[string]any{"records": "oops"}
		f := newDNSFx(t, seed[0], seed[1])
		dnsFxWant(t, f.admin(http.MethodDelete, wwwID, ""), http.StatusBadGateway, "")
	})
}

func TestDNSRecordsCNAMEExclusive(t *testing.T) {
	const recordInvalid = "server.dns.record_invalid"

	t.Run("create A then CNAME on the same name is refused", func(t *testing.T) {
		f := newRecFx(t)
		rr := f.admin(http.MethodPost, dnsFxRecordsPath, `{"name":"www.example.com","type":"CNAME","values":["mc.example.com."]}`)
		dnsFxWant(t, rr, http.StatusUnprocessableEntity, recordInvalid)
		if !strings.Contains(rr.Body.String(), "only record for its name") {
			t.Fatalf("body = %s", rr.Body.String())
		}
		if got := f.adminRecords(t.Context(), "example.com"); len(got) != 2 {
			t.Fatalf("records = %+v, want unchanged", got)
		}
	})

	t.Run("create CNAME then A on the same name is refused", func(t *testing.T) {
		f := newRecFx(t)
		dnsFxWant(t, f.admin(http.MethodPost, dnsFxRecordsPath, `{"name":"alias.example.com","type":"CNAME","values":["www.example.com."]}`), http.StatusCreated, "")
		rr := f.admin(http.MethodPost, dnsFxRecordsPath, `{"name":"alias.example.com","type":"A","values":["192.0.2.9"]}`)
		dnsFxWant(t, rr, http.StatusUnprocessableEntity, recordInvalid)
		if !strings.Contains(rr.Body.String(), "cannot hold other records") {
			t.Fatalf("body = %s", rr.Body.String())
		}
		if got := f.adminRecords(t.Context(), "example.com"); len(got) != 3 {
			t.Fatalf("records = %+v, want only the CNAME added", got)
		}
	})

	t.Run("update that renames a record onto a CNAME's name is refused", func(t *testing.T) {
		seed := recSeed()
		set := dnsFxAdminSet("example.com", []any{
			dnsFxRec("www.example.com", "A", 300, "192.0.2.1"),
			dnsFxRec("alias.example.com", "CNAME", 300, "www.example.com."),
		}, nil)
		f := newDNSFx(t, seed[0], set)
		rr := f.admin(http.MethodPut, recURL("www.example.com", "A"), `{"name":"alias.example.com","values":["192.0.2.1"]}`)
		dnsFxWant(t, rr, http.StatusUnprocessableEntity, recordInvalid)
		if got := f.adminRecords(t.Context(), "example.com"); got[0].Name != "www.example.com" {
			t.Fatalf("records = %+v, want unchanged", got)
		}
	})

	t.Run("update that renames a CNAME onto a name holding data is refused", func(t *testing.T) {
		seed := recSeed()
		set := dnsFxAdminSet("example.com", []any{
			dnsFxRec("www.example.com", "A", 300, "192.0.2.1"),
			dnsFxRec("alias.example.com", "CNAME", 300, "www.example.com."),
		}, nil)
		f := newDNSFx(t, seed[0], set)
		rr := f.admin(http.MethodPut, recURL("alias.example.com", "CNAME"), `{"name":"www.example.com","values":["mc.example.com."]}`)
		dnsFxWant(t, rr, http.StatusUnprocessableEntity, recordInvalid)
	})

	t.Run("update that changes a record's type to CNAME next to a sibling is refused", func(t *testing.T) {
		seed := recSeed()
		set := dnsFxAdminSet("example.com", []any{
			dnsFxRec("www.example.com", "A", 300, "192.0.2.1"),
			dnsFxRec("www.example.com", "TXT", 300, "hello"),
		}, nil)
		f := newDNSFx(t, seed[0], set)
		rr := f.admin(http.MethodPut, recURL("www.example.com", "TXT"), `{"type":"CNAME","values":["mc.example.com."]}`)
		dnsFxWant(t, rr, http.StatusUnprocessableEntity, recordInvalid)
	})

	t.Run("updating the CNAME itself is allowed", func(t *testing.T) {
		seed := recSeed()
		set := dnsFxAdminSet("example.com", []any{
			dnsFxRec("www.example.com", "A", 300, "192.0.2.1"),
			dnsFxRec("alias.example.com", "CNAME", 300, "www.example.com."),
		}, nil)
		f := newDNSFx(t, seed[0], set)
		rr := f.admin(http.MethodPut, recURL("alias.example.com", "CNAME"), `{"values":["mc.example.com."],"ttl":600}`)
		dnsFxWant(t, rr, http.StatusOK, "")
		got := f.adminRecords(t.Context(), "example.com")
		if got[1].Values[0] != "mc.example.com." || got[1].TTL != 600 {
			t.Fatalf("records = %+v", got)
		}
	})

	t.Run("renaming a CNAME to a free name is allowed", func(t *testing.T) {
		seed := recSeed()
		set := dnsFxAdminSet("example.com", []any{dnsFxRec("alias.example.com", "CNAME", 300, "www.example.com.")}, nil)
		f := newDNSFx(t, seed[0], set)
		dnsFxWant(t, f.admin(http.MethodPut, recURL("alias.example.com", "CNAME"), `{"name":"alias2.example.com","values":["www.example.com."]}`), http.StatusOK, "")
	})
}

func TestDNSRecordsStateFollowsTheHub(t *testing.T) {
	wwwID := recURL("www.example.com", "A")
	applied := func(values ...any) *unstructured.Unstructured {
		st := dnsFxStatus("example.com", "www.example.com", "A", "Published")
		st["appliedValues"] = values
		return dnsFxAdminSet("example.com", []any{dnsFxRec("www.example.com", "A", 300, "192.0.2.77")}, []any{st})
	}

	t.Run("list shows pending while the hub still serves the old values", func(t *testing.T) {
		f := newDNSFx(t, dnsFxHostedZone("example.com"), applied("192.0.2.1"))
		items, _ := dnsFxJSON(t, f.admin(http.MethodGet, dnsFxRecordsPath, ""))["items"].([]any)
		if m, _ := items[0].(map[string]any); len(items) != 1 || m["state"] != "Pending" {
			t.Fatalf("items = %v, want www Pending", items)
		}
	})

	t.Run("a repeated edit is pending until the hub applies it", func(t *testing.T) {
		f := newDNSFx(t, dnsFxHostedZone("example.com"), applied("192.0.2.1"))
		rr := f.admin(http.MethodPut, wwwID, `{"values":["192.0.2.77"]}`)
		dnsFxWant(t, rr, http.StatusOK, "")
		if got := dnsFxJSON(t, rr); got["state"] != "Pending" {
			t.Fatalf("row = %v, want Pending", got)
		}
	})

	t.Run("a no-op edit of an applied record stays published", func(t *testing.T) {
		f := newDNSFx(t, dnsFxHostedZone("example.com"), applied("192.0.2.77"))
		rr := f.admin(http.MethodPut, wwwID, `{"values":["192.0.2.77"]}`)
		dnsFxWant(t, rr, http.StatusOK, "")
		if got := dnsFxJSON(t, rr); got["state"] != "Published" {
			t.Fatalf("row = %v, want Published", got)
		}
	})
}

func TestDNSRecordsCNAMENextToServerRecord(t *testing.T) {
	t.Run("an admin CNAME on a server name is refused", func(t *testing.T) {
		f := newRecFx(t)
		rr := f.admin(http.MethodPost, dnsFxRecordsPath, `{"name":"gs.example.com","type":"CNAME","values":["www.example.com."]}`)
		dnsFxWant(t, rr, http.StatusConflict, "server.dns.record_exists")
	})
	t.Run("an admin AAAA on a server name is allowed", func(t *testing.T) {
		f := newRecFx(t)
		rr := f.admin(http.MethodPost, dnsFxRecordsPath, `{"name":"gs.example.com","type":"AAAA","values":["2001:db8::1"]}`)
		dnsFxWant(t, rr, http.StatusCreated, "")
	})
}

func TestDNSRecordsProviderZoneLeavesAKeptAdminSet(t *testing.T) {
	seed := recSeed()
	f := newDNSFx(t, dnsFxProviderZone("example.com", "cloudflare"), seed[1], seed[2])
	wwwID := recURL("www.example.com", "A")
	dnsFxWant(t, f.admin(http.MethodPut, wwwID, `{"values":["192.0.2.9"]}`), http.StatusNotFound, "")
	dnsFxWant(t, f.admin(http.MethodDelete, wwwID, ""), http.StatusNotFound, "")
	recs := f.adminRecords(t.Context(), "example.com")
	if len(recs) != 2 || recs[0].Values[0] != "192.0.2.1" {
		t.Fatalf("kept admin records = %+v, want them unchanged", recs)
	}
}
