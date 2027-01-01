package issuer

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

// dataLink names the current generation of a Secret's folder, as the kubelet
// does for a mounted Secret, so a reader never sees two halves.
const dataLink = "..data"

// FileStore keeps certificates in a folder, for the Docker Compose panel. Each
// Secret is a subfolder with one file per key.
type FileStore struct {
	dir   string
	parts []Part
	// owners gives a subfolder to the user its reader runs as.
	owners map[string]int
}

// NewFileStore returns a store in dir for a fixed part list. owners maps a
// Secret name to a user id; it needs a process that may change owners. A dir
// that does not exist is created for the caller and its group only; other
// readers need one that is there and that they may enter, such as a volume.
func NewFileStore(dir string, parts []Part, owners map[string]int) (*FileStore, error) {
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return nil, fmt.Errorf("create %s: %w", dir, err)
	}
	return &FileStore{dir: dir, parts: parts, owners: owners}, nil
}

// PartLists returns the fixed list.
func (f *FileStore) PartLists(context.Context) (map[string][]byte, error) {
	data, err := json.Marshal(f.parts)
	if err != nil {
		return nil, fmt.Errorf("encode part list: %w", err)
	}
	return map[string][]byte{"compose": data}, nil
}

// GetSecret reads the current generation. The namespace plays no part.
func (f *FileStore) GetSecret(_ context.Context, namespace, name string) (*Secret, error) {
	generation, err := os.Readlink(filepath.Join(f.dir, name, dataLink))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("%s: %w", name, ErrNotFound)
	}
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", name, err)
	}
	folder := filepath.Join(f.dir, name, generation)
	entries, err := os.ReadDir(folder)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("%s: %w", name, ErrNotFound)
	}
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", name, err)
	}
	data := map[string][]byte{}
	for _, entry := range entries {
		content, err := fs.ReadFile(os.DirFS(folder), entry.Name())
		if err != nil {
			return nil, fmt.Errorf("read %s: %w", name, err)
		}
		data[entry.Name()] = content
	}
	return &Secret{
		Namespace: namespace, Name: name, Data: data, Version: generation,
		// The folder belongs to the issuer alone.
		Annotations: map[string]string{ManagedByKey: ManagedByValue},
	}, nil
}

// CreateSecret writes the first generation.
func (f *FileStore) CreateSecret(_ context.Context, secret *Secret) error {
	return f.write(secret.Name, secret.Data)
}

// UpdateSecret writes a new generation and removes the older ones.
func (f *FileStore) UpdateSecret(_ context.Context, secret *Secret) error {
	return f.write(secret.Name, secret.Data)
}

// DeleteSecret removes the subfolder.
func (f *FileStore) DeleteSecret(_ context.Context, secret *Secret) error {
	if err := os.RemoveAll(filepath.Join(f.dir, secret.Name)); err != nil {
		return fmt.Errorf("remove %s: %w", secret.Name, err)
	}
	return nil
}

// Publish writes a public object as a subfolder.
func (f *FileStore) Publish(_ context.Context, name string, data map[string]string) error {
	content := make(map[string][]byte, len(data))
	for key, value := range data {
		content[key] = []byte(value)
	}
	return f.write(name, content)
}

// Published finds nothing: a panel on Docker Compose has no other writer.
func (f *FileStore) Published(_ context.Context, name string) (map[string]string, error) {
	return nil, fmt.Errorf("%s: %w", name, ErrNotFound)
}

func (f *FileStore) write(name string, data map[string][]byte) error {
	folder := filepath.Join(f.dir, name)
	owner, owned := f.owners[name]
	mode := os.FileMode(0o700)
	if name == Status || name == CABundle {
		mode = 0o755
	}
	if err := os.MkdirAll(folder, mode); err != nil {
		return fmt.Errorf("create %s: %w", folder, err)
	}
	generation := "..g" + strconv.FormatInt(time.Now().UnixNano(), 10)
	written := []string{folder, filepath.Join(folder, generation)}
	if err := os.Mkdir(written[1], mode); err != nil {
		return fmt.Errorf("create %s: %w", written[1], err)
	}
	for _, key := range slices.Sorted(maps.Keys(data)) {
		path := filepath.Join(folder, generation, key)
		if err := os.WriteFile(path, data[key], mode&0o666); err != nil {
			return fmt.Errorf("write %s: %w", path, err)
		}
		written = append(written, path)
	}
	if owned {
		for _, path := range written {
			if err := os.Chown(path, owner, owner); err != nil {
				return fmt.Errorf("give %s to user %d: %w", path, owner, err)
			}
		}
	}
	// Readers open the plain names, which always go through the link.
	for key := range data {
		if err := os.Symlink(filepath.Join(dataLink, key), filepath.Join(folder, key)); err != nil && !errors.Is(err, fs.ErrExist) {
			return fmt.Errorf("link %s: %w", key, err)
		}
	}
	next := filepath.Join(folder, "..data_next")
	if err := os.Remove(next); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("remove %s: %w", next, err)
	}
	if err := os.Symlink(generation, next); err != nil {
		return fmt.Errorf("link %s: %w", generation, err)
	}
	if err := os.Rename(next, filepath.Join(folder, dataLink)); err != nil {
		return fmt.Errorf("switch %s to %s: %w", name, generation, err)
	}
	return f.removeOld(folder, generation)
}

// removeOld drops earlier generations, and those of a write that was cut off.
func (f *FileStore) removeOld(folder, current string) error {
	entries, err := os.ReadDir(folder)
	if err != nil {
		return fmt.Errorf("read %s: %w", folder, err)
	}
	for _, entry := range entries {
		if !entry.IsDir() || entry.Name() == current || !strings.HasPrefix(entry.Name(), "..g") {
			continue
		}
		if err := os.RemoveAll(filepath.Join(folder, entry.Name())); err != nil {
			return fmt.Errorf("remove an old generation: %w", err)
		}
	}
	return nil
}
