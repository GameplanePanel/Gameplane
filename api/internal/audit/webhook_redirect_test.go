package audit

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

// startRedirectDelivery writes one audit row and starts a durable sink that
// posts it to handler. It returns a function that waits for the saved position
// to pass the row.
func startRedirectDelivery(t *testing.T, path string, handler http.Handler) (waitSaved func()) {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	store := newStore(t)
	sink := newDurableSink(srv.URL+"/", store)
	writeAudit(t, New(store, WithWebhookSink(sink)), path)
	startDurable(t, sink)
	return func() { waitCursor(t, store) }
}

// awaitEvent returns the next event the server accepted.
func awaitEvent(t *testing.T, accepted <-chan map[string]any) map[string]any {
	t.Helper()
	select {
	case p := <-accepted:
		return p
	case <-time.After(5 * time.Second):
		t.Fatal("webhook did not receive the event")
		return nil
	}
}

// A redirect that would turn the POST into a GET is a failed attempt, not a
// delivery: the event is retried and the redirect target is never fetched.
func TestDurableWebhook_RedirectToGETIsNotDelivery(t *testing.T) {
	var posts, gets atomic.Int32
	accepted := make(chan map[string]any, 8)
	failed, sent := counterValue(t, "failed"), counterValue(t, "sent")

	waitSaved := startRedirectDelivery(t, "/moved", http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.Method == http.MethodGet {
			gets.Add(1)
			return
		}
		if posts.Add(1) <= 2 {
			http.Redirect(w, req, "/login", http.StatusFound)
			return
		}
		var p map[string]any
		_ = json.NewDecoder(req.Body).Decode(&p)
		w.WriteHeader(http.StatusNoContent)
		accepted <- p
	}))

	if p := awaitEvent(t, accepted); p["path"] != "/moved" {
		t.Errorf("accepted = %v, want /moved", p["path"])
	}
	waitSaved()
	if n := gets.Load(); n != 0 {
		t.Errorf("GET requests = %d, want 0", n)
	}
	if d := counterValue(t, "failed") - failed; d < 2 {
		t.Errorf("failed delta = %v, want at least 2", d)
	}
	if d := counterValue(t, "sent") - sent; d != 1 {
		t.Errorf("sent delta = %v, want 1", d)
	}
}

// A 307 redirect repeats the POST, so it is followed and the event arrives.
func TestDurableWebhook_FollowsRedirectThatKeepsPOST(t *testing.T) {
	accepted := make(chan map[string]any, 8)
	mux := http.NewServeMux()
	mux.Handle("POST /{$}", http.RedirectHandler("/in", http.StatusTemporaryRedirect))
	mux.HandleFunc("POST /in", func(w http.ResponseWriter, req *http.Request) {
		var p map[string]any
		_ = json.NewDecoder(req.Body).Decode(&p)
		w.WriteHeader(http.StatusNoContent)
		accepted <- p
	})
	waitSaved := startRedirectDelivery(t, "/kept", mux)

	p := awaitEvent(t, accepted)
	if hash, _ := p["hash"].(string); p["path"] != "/kept" || hash == "" {
		t.Errorf("payload = %v, want path /kept and a hash", p)
	}
	waitSaved()
}
