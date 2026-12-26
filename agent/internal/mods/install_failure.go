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
)

type downloadStatus int

func (status downloadStatus) Error() string {
	return fmt.Sprintf("upstream status %d", status)
}

// installFailure returns only safe log categories. Wrapped errors can contain
// credentials, private addresses and filesystem paths.
func installFailure(err error) string {
	var status downloadStatus
	if errors.As(err, &status) {
		if status >= 100 && status <= 599 {
			return fmt.Sprintf("upstream-%d", status)
		}
		return "unknown"
	}

	var network net.Error
	var dns *net.DNSError
	var cert *tls.CertificateVerificationError
	var path *os.PathError
	var link *os.LinkError
	var request *url.Error
	var op *net.OpError
	switch {
	case errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &network) && network.Timeout()):
		return "timeout"
	case errors.Is(err, context.Canceled):
		return "canceled"
	case errors.As(err, &dns):
		return "dns"
	case errors.As(err, &cert):
		return "tls"
	case errors.Is(err, io.ErrUnexpectedEOF):
		return "truncated"
	case errors.As(err, &path), errors.As(err, &link), errors.Is(err, syscall.ENOSPC), errors.Is(err, syscall.EIO), errors.Is(err, syscall.EROFS):
		return "storage"
	case errors.As(err, &request), errors.As(err, &op):
		return "network"
	default:
		return "unknown"
	}
}
