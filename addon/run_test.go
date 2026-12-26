package addon

import (
	"errors"
	"strings"
	"testing"
)

const testRunID = "0123456789abcdef0123456789abcdef"

func TestDecodeRequest(t *testing.T) {
	req, values, err := DecodeRequest(SFTP, `{"id":"`+testRunID+`","action":"install","settings":{"serviceType":"NodePort"},"requestedBy":"admin","requestedAt":"2026-12-26T15:00:00Z"}`)
	if err != nil {
		t.Fatalf("install: %v", err)
	}
	if req.ID != testRunID || req.RequestedBy != "admin" || values["serviceType"] != "NodePort" {
		t.Fatalf("install = %+v, values %v", req, values)
	}
	req, values, err = DecodeRequest(DNS, `{"id":"`+testRunID+`","action":"upgrade","requestedBy":"admin","requestedAt":"2026-12-26T15:00:00Z"}`)
	if err != nil || req.Action != ActionUpgrade || values != nil {
		t.Fatalf("upgrade = %+v, values %v, error %v", req, values, err)
	}
}

func TestDecodeRequestRefuses(t *testing.T) {
	entry := func(rest string) string { return `{"id":"` + testRunID + `",` + rest + `}` }
	tests := []struct {
		name   string
		addon  Name
		data   string
		withID bool
	}{
		{"not JSON", SFTP, "install", false},
		{"too long", SFTP, strings.Repeat(" ", maxRequestBytes+1), false},
		{"bad id", SFTP, `{"id":"../x","action":"install"}`, false},
		{"another chart", SFTP, entry(`"action":"install","chart":"oci://example.org/x"`), false},
		{"another namespace", SFTP, entry(`"action":"install","namespace":"kube-system"`), false},
		{"second document", SFTP, entry(`"action":"install"`) + `{}`, false},
		{"unknown action", SFTP, entry(`"action":"uninstall"`), true},
		{"free value", SFTP, entry(`"action":"install","settings":{"image.registry":"example.org"}`), true},
		{"upgrade with settings", SFTP, entry(`"action":"upgrade","settings":{"serviceType":"NodePort"}`), true},
		{"long name", SFTP, entry(`"action":"install","requestedBy":"` + strings.Repeat("a", maxRequester+1) + `"`), true},
		{"unknown add-on", "grafana", entry(`"action":"upgrade"`), true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req, _, err := DecodeRequest(tt.addon, tt.data)
			if !errors.Is(err, ErrBadRequest) {
				t.Fatalf("error = %v, want ErrBadRequest", err)
			}
			if (req.ID != "") != tt.withID {
				t.Fatalf("id = %q, want one: %v", req.ID, tt.withID)
			}
		})
	}
}
