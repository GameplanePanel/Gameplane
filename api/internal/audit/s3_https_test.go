package audit

import (
	"errors"
	"testing"
)

// The plain-HTTP opt-in is refused: S3 keys and audit events never cross
// plain HTTP. (Only an in-package loopback httptest fake passes, through the
// netguard test-binary exception.)
func TestNewS3SinkRefusesPlainHTTP(t *testing.T) {
	for _, endpoint := range []string{"s3.example.internal", "minio.gameplane-system:9000", "10.0.0.5:9000", "localhost:9000"} {
		t.Run(endpoint, func(t *testing.T) {
			sink, err := NewS3Sink(S3Config{Endpoint: endpoint, Bucket: "b", Insecure: true, AccessKey: "k", SecretKey: "s"})
			if !errors.Is(err, ErrS3PlainHTTP) || sink != nil {
				t.Fatalf("NewS3Sink(insecure %s) = %v, %v; want ErrS3PlainHTTP", endpoint, sink, err)
			}
		})
	}
}

// Without the opt-in the sink always targets https.
func TestNewS3SinkUsesHTTPS(t *testing.T) {
	sink, err := NewS3Sink(S3Config{Endpoint: "s3.example.internal", Bucket: "b", AccessKey: "k", SecretKey: "s"})
	if err != nil {
		t.Fatalf("NewS3Sink: %v", err)
	}
	if scheme := sink.client.EndpointURL().Scheme; scheme != "https" {
		t.Fatalf("endpoint scheme = %q, want https", scheme)
	}
}
