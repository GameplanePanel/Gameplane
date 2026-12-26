package main

import (
	"context"
	"errors"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/GameplanePanel/gameplane/pki"
)

// countingReader answers every Secret with the number of the read.
type countingReader struct {
	client.Reader
	reads int
	err   error
}

func (r *countingReader) Get(_ context.Context, key client.ObjectKey, obj client.Object, _ ...client.GetOption) error {
	r.reads++
	if r.err != nil {
		return r.err
	}
	*obj.(*corev1.Secret) = corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Namespace: key.Namespace, Name: key.Name},
		Data:       map[string][]byte{pki.CertFile: {byte(r.reads)}, pki.KeyFile: []byte("key"), pki.CAFile: []byte("ca")},
	}
	return nil
}

func TestOwnCertificate_ReadsAgainAfterTheHold(t *testing.T) {
	reader := &countingReader{}
	now := time.Unix(1_700_000_000, 0)
	held := newHeldSecrets(reader)
	held.now = func() time.Time { return now }
	source := ownCertificate(held, "gameplane-system")

	for i, step := range []struct {
		wait time.Duration
		want byte
	}{{0, 1}, {secretHold - time.Second, 1}, {time.Second, 2}} {
		now = now.Add(step.wait)
		m, err := source.Load()
		if err != nil {
			t.Fatalf("step %d: %v", i, err)
		}
		if m.Cert[0] != step.want || string(m.Key) != "key" || string(m.CA) != "ca" {
			t.Fatalf("step %d: got read %d, key %q, ca %q; want read %d", i, m.Cert[0], m.Key, m.CA, step.want)
		}
		m.Cert[0] = 99 // the held copy must not change with it
	}
}

func TestHeldSecrets_DoesNotHoldAFailure(t *testing.T) {
	reader := &countingReader{err: errors.New("not there yet")}
	held := newHeldSecrets(reader)
	key := client.ObjectKey{Namespace: "gameplane-system", Name: "gameplane-ca"}
	if err := held.Get(context.Background(), key, &corev1.Secret{}); err == nil {
		t.Fatal("the failed read must be returned")
	}
	reader.err = nil
	if err := held.Get(context.Background(), key, &corev1.Secret{}); err != nil {
		t.Fatalf("second read: %v", err)
	}
	if reader.reads != 2 {
		t.Fatalf("reads = %d, want 2", reader.reads)
	}
}
