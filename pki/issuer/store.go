package issuer

import (
	"context"
	"errors"
)

// ErrNotFound reports that an object does not exist.
var ErrNotFound = errors.New("not found")

// ErrConflict reports that an object was created or changed by someone else
// since it was read. The next pass starts from what is there then.
var ErrConflict = errors.New("changed by someone else")

// Secret is one stored Secret.
type Secret struct {
	Namespace, Name string
	Annotations     map[string]string
	Data            map[string][]byte
	// Version is the store's mark for optimistic locking.
	Version string
}

func (s *Secret) managed() bool { return s.Annotations[ManagedByKey] == ManagedByValue }

// Store is where certificates and part lists are kept: Kubernetes, or a
// folder for the Docker Compose panel.
type Store interface {
	// PartLists returns the content of every part list by its name.
	PartLists(ctx context.Context) (map[string][]byte, error)
	GetSecret(ctx context.Context, namespace, name string) (*Secret, error)
	CreateSecret(ctx context.Context, secret *Secret) error
	UpdateSecret(ctx context.Context, secret *Secret) error
	DeleteSecret(ctx context.Context, secret *Secret) error
	// Publish writes a public object, creating it when missing.
	Publish(ctx context.Context, name string, data map[string]string) error
	// Published reads a public object another part wrote.
	Published(ctx context.Context, name string) (map[string]string, error)
}
