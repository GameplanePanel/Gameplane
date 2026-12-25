package main

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestPeerListFlag(t *testing.T) {
	const router = `{"namespaceSelector":{"matchLabels":{"kubernetes.io/metadata.name":"mc"}},"podSelector":{"matchLabels":{"app":"router"}}}`
	const edge = `{"namespaceSelector":{"matchLabels":{"team":"edge"}},"podSelector":{"matchExpressions":[{"key":"app","operator":"Exists"}]}}`
	var peers peerListFlag
	if peers.String() != "" {
		t.Fatalf("empty flag prints %q", peers.String())
	}
	for _, value := range []string{router, edge} {
		if err := peers.Set(value); err != nil {
			t.Fatal(err)
		}
	}
	for name, invalid := range map[string]string{
		"not JSON":                 `app=router`,
		"unknown field":            `{"namespaceSelectors":{}}`,
		"trailing data":            router + router,
		"no selector":              `{}`,
		"namespace only":           `{"namespaceSelector":{"matchLabels":{"a":"b"}}}`,
		"pod only":                 `{"podSelector":{"matchLabels":{"a":"b"}}}`,
		"empty namespace selector": `{"namespaceSelector":{},"podSelector":{"matchLabels":{"a":"b"}}}`,
		"empty pod selector":       `{"namespaceSelector":{"matchLabels":{"a":"b"}},"podSelector":{}}`,
		"CIDR":                     `{"ipBlock":{"cidr":"0.0.0.0/0"}}`,
		"bad operator":             strings.Replace(edge, "Exists", "Perhaps", 1),
	} {
		if err := peers.Set(invalid); err == nil {
			t.Errorf("%s: accepted %s", name, invalid)
		}
	}
	if len(peers) != 2 || peers[0].PodSelector.MatchLabels["app"] != "router" {
		t.Fatalf("unexpected peers: %+v", peers)
	}
	var decoded peerListFlag
	if err := json.Unmarshal([]byte(peers.String()), &decoded); err != nil || len(decoded) != 2 {
		t.Fatalf("flag prints %q: %v", peers.String(), err)
	}
}
