package mods

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"syscall"
	"testing"
)

func TestDownloadStatusError(t *testing.T) {
	if got := downloadStatus(503).Error(); got != "upstream status 503" {
		t.Errorf("download status text = %q", got)
	}
}

func TestInstallFailureLogsOnlySafeCategories(t *testing.T) {
	const privateURL = "https://user:password@private.invalid/mod?token=secret"
	const privatePath = "/data/private/account/mod.zip"
	private := errors.New("private upstream message")
	request := func(err error) error {
		return &url.Error{Op: "Get", URL: privateURL, Err: err}
	}
	for _, tc := range []struct {
		name string
		err  error
		want string
	}{
		{"lowest status", downloadStatus(100), "upstream-100"},
		{"upstream unavailable", downloadStatus(503), "upstream-503"},
		{"highest status", downloadStatus(599), "upstream-599"},
		{"below range", downloadStatus(99), "unknown"},
		{"above range", downloadStatus(600), "unknown"},
		{"untyped status", errors.New("upstream status 502"), "unknown"},
		{"deadline", request(context.DeadlineExceeded), "timeout"},
		{"network timeout", request(&net.DNSError{Name: "private.invalid", IsTimeout: true}), "timeout"},
		{"canceled", request(context.Canceled), "canceled"},
		{"lookup", request(&net.OpError{Op: "dial", Net: "tcp", Err: &net.DNSError{Name: "private.invalid", Server: "10.0.0.1"}}), "dns"},
		{"certificate", request(&tls.CertificateVerificationError{Err: private}), "tls"},
		{"request", request(private), "network"},
		{"connection", &net.OpError{Op: "dial", Net: "tcp", Err: private}, "network"},
		{"incomplete body", request(io.ErrUnexpectedEOF), "truncated"},
		{"path", &os.PathError{Op: "open", Path: privatePath, Err: private}, "storage"},
		{"link", &os.LinkError{Op: "link", Old: privatePath, New: privatePath + ".tmp", Err: private}, "storage"},
		{"space", syscall.ENOSPC, "storage"},
		{"input output", syscall.EIO, "storage"},
		{"read only", syscall.EROFS, "storage"},
		{"unrecognized", private, "unknown"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := fmt.Errorf("install %s at %s: %w", privateURL, privatePath, tc.err)
			if got := installFailure(err); got != tc.want {
				t.Errorf("install failure category = %q, want %q", got, tc.want)
			}
		})
	}
}
