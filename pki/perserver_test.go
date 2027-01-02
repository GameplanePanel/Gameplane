package pki

import "testing"

func TestExpectAt(t *testing.T) {
	for address, want := range map[string]Expect{
		"arena-agent.games.svc.cluster.local:8090":       {Role: RoleAgent, Namespace: "games", Server: "arena"},
		"arena-agent.games.svc.cluster.local:9091":       {Role: RoleCapture, Namespace: "games", Server: "arena"},
		"my-agent-agent.games.svc.cluster.local:8090":    {Role: RoleAgent, Namespace: "games", Server: "my-agent"},
		"export-1.games.svc.cluster.local:9443":          {Role: RoleArchiveWorker, Namespace: "games", Server: "export-1"},
		"arena.games.svc.cluster.local:8090":             {},
		"-agent.games.svc.cluster.local:8090":            {},
		"arena-agent.games.svc.cluster.local:443":        {},
		"arena-agent.games.example.com:8090":             {},
		"arena-agent.games.other.svc.cluster.local:8090": {},
		"arena-agent.svc.cluster.local:8090":             {},
		"127.0.0.1:8090":                                 {},
		"arena-agent.games.svc.cluster.local":            {},
	} {
		got, err := ExpectAt(address)
		if got != want || (err == nil) != (want != Expect{}) {
			t.Errorf("%s: %+v, %v; want %+v", address, got, err, want)
		}
	}
	// A caller must not even open a connection it cannot check.
	if _, err := (ServerCaller{}).Transport().DialTLSContext(t.Context(), "tcp", "127.0.0.1:8090"); err == nil {
		t.Error("dialled an address without a server name")
	}
}
