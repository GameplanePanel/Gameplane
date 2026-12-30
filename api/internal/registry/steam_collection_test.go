package registry

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// steamCollectionServer answers both keyless lookups. The bodies follow what
// the live Steam Web API returns for a CS2 collection and for a single map.
func steamCollectionServer(t *testing.T, details, collection string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseForm(); err != nil {
			t.Errorf("parse form: %v", err)
		}
		if got := r.PostForm.Get("publishedfileids[0]"); got != "3518506133" {
			t.Errorf("%s asked for id %q", r.URL.Path, got)
		}
		switch {
		case strings.HasSuffix(r.URL.Path, "/GetPublishedFileDetails/v1/"):
			_, _ = w.Write([]byte(details))
		case strings.HasSuffix(r.URL.Path, "/GetCollectionDetails/v1/"):
			if collection == "" {
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			_, _ = w.Write([]byte(collection))
		default:
			t.Errorf("unexpected request %s", r.URL.Path)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

const (
	steamCS2Item = `{"response":{"result":1,"resultcount":1,"publishedfiledetails":[
		{"publishedfileid":"3518506133","result":1,"title":"Maps","consumer_app_id":730,"time_updated":1719521048}]}}`
	steamIsCollection = `{"response":{"result":1,"resultcount":1,"collectiondetails":[
		{"publishedfileid":"3518506133","result":1,"children":[{"publishedfileid":"1","sortorder":1,"filetype":0}]}]}}`
	steamNotCollection = `{"response":{"result":1,"resultcount":0,"collectiondetails":[
		{"publishedfileid":"3518506133","result":9}]}}`
)

func TestSteamCollectionHasOneInstallableVersion(t *testing.T) {
	srv := steamCollectionServer(t, steamCS2Item, steamIsCollection)
	got, err := testSteamApp(srv.URL, 730).Versions(context.Background(), "3518506133", Filter{ProjectType: "modpack"})
	if err != nil {
		t.Fatalf("Versions: %v", err)
	}
	if len(got) != 1 || got[0].ID != "latest" || got[0].Name != "Latest" || got[0].PublishedAt != "2024-06-27T20:44:08Z" {
		t.Fatalf("got = %+v, want the one version latest", got)
	}
	if got[0].Files == nil || len(got[0].Files) != 0 {
		t.Errorf("files = %#v, want an empty list", got[0].Files)
	}
}

func TestSteamCollectionVersionsRefusesOtherIDs(t *testing.T) {
	for name, tc := range map[string]struct {
		appID               int32
		details, collection string
	}{
		"single item":      {730, steamCS2Item, steamNotCollection},
		"empty answer":     {730, steamCS2Item, `{"response":{}}`},
		"another game":     {4000, steamCS2Item, steamIsCollection},
		"unknown to Steam": {730, `{"response":{"publishedfiledetails":[{"publishedfileid":"3518506133","result":9}]}}`, steamNotCollection},
	} {
		t.Run(name, func(t *testing.T) {
			srv := steamCollectionServer(t, tc.details, tc.collection)
			got, err := testSteamApp(srv.URL, tc.appID).Versions(context.Background(), "3518506133", Filter{ProjectType: "modpack"})
			if err != nil || got == nil || len(got) != 0 {
				t.Fatalf("Versions = %#v, %v; want an empty list", got, err)
			}
		})
	}
}

func TestSteamCollectionVersionsReportsUpstreamFailure(t *testing.T) {
	srv := steamCollectionServer(t, steamCS2Item, "")
	if _, err := testSteamApp(srv.URL, 730).Versions(context.Background(), "3518506133", Filter{ProjectType: "modpack"}); err == nil {
		t.Fatal("a failed collection lookup must be an error, not an empty list")
	}
	details := steamCollectionServer(t, "not json", steamIsCollection)
	if _, err := testSteamApp(details.URL, 730).Versions(context.Background(), "3518506133", Filter{ProjectType: "modpack"}); err == nil {
		t.Fatal("a failed item lookup must be an error, not an empty list")
	}
}
