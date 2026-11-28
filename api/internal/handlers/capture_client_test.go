package handlers

import (
	"net/http"
	"testing"
)

func TestBuildAgentHTTPClientDialTimeout(t *testing.T) {
	client := buildAgentHTTPClient("", "", "")
	if client == nil {
		t.Fatal("buildAgentHTTPClient returned nil without TLS files")
	}
	transport, ok := client.Transport.(*http.Transport)
	if !ok {
		t.Fatalf("transport is %T, want *http.Transport", client.Transport)
	}
	if transport.DialContext == nil {
		t.Fatal("transport has no dial function, so no dial timeout")
	}
}
