package mods

import (
	"context"
	"crypto/rand"
	"errors"
	"io/fs"
	"os"
	"strings"
)

var errContentChanged = errors.New("installed content changed")

// A manifest entry alone can be stale. Pin the installed project and
// backing file before fetching anything and confirm both at publication.
type installedContent struct {
	name string
	info fs.FileInfo
	meta ModMeta
}

func (h *handler) replacement(root *os.Root, name string, next *ModMeta) *installedContent {
	if name == "" || next == nil || strings.TrimSpace(next.Provider) == "" || strings.TrimSpace(next.ProjectID) == "" {
		return nil
	}
	info, err := root.Lstat(name)
	if err != nil || !h.listed(name, info) {
		return nil
	}
	meta := manifestAt(root).Mods[name]
	if meta == nil || meta.Provider != next.Provider || meta.ProjectID != next.ProjectID {
		return nil
	}
	return &installedContent{name: name, info: info, meta: *meta}
}

func (h *handler) listed(name string, info fs.FileInfo) bool {
	safe, err := safeName(name)
	if err != nil || safe != name {
		return false
	}
	if h.extract {
		return info.IsDir()
	}
	return info.Mode().IsRegular() && h.extAllowed(name)
}

func (old *installedContent) matches(root *os.Root) bool {
	return old.matchesAt(root, "")
}

func (old *installedContent) matchesAt(root *os.Root, name string) bool {
	if old == nil {
		return true
	}
	if name == "" {
		name = old.name
	}
	info, err := root.Lstat(name)
	if err != nil || !os.SameFile(info, old.info) || info.Size() != old.info.Size() || !info.ModTime().Equal(old.info.ModTime()) {
		return false
	}
	meta := manifestAt(root).Mods[old.name]
	return meta != nil && *meta == old.meta
}

type modPublication struct {
	root      *os.Root
	name      string
	exclusive bool
	previous  *installedContent
	// Tests can model a filesystem that rejects rename flags per publication.
	renameat2 func(int, string, int, string, uint) error
}

// Create and keep the temporary file on the selected volume. The named
// entry can be replaced by a concurrent writer. Do not reopen it by name.
type modTemp struct {
	root *os.Root
	name string
	file *os.File
	info fs.FileInfo
}

func newModTemp(root *os.Root, prefix string) (*modTemp, error) {
	name := prefix + rand.Text()
	file, err := root.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	info, err := file.Stat()
	if err != nil {
		_ = file.Close()
		_ = root.Remove(name)
		return nil, err
	}
	return &modTemp{root: root, name: name, file: file, info: info}, nil
}

func sameEntry(root *os.Root, name string, info fs.FileInfo) bool {
	actual, err := root.Lstat(name)
	return err == nil && os.SameFile(info, actual)
}

func discardEntry(root *os.Root, name string, info fs.FileInfo) {
	if sameEntry(root, name, info) {
		_ = root.RemoveAll(name)
	}
}

func (tmp *modTemp) discard() {
	if tmp.file != nil {
		_ = tmp.file.Close()
	}
	discardEntry(tmp.root, tmp.name, tmp.info)
}

func (p modPublication) publish(ctx context.Context, src string, info fs.FileInfo) error {
	if err := validateComponent(p.name); err != nil {
		return err
	}
	if !sameEntry(p.root, src, info) || !p.previous.matches(p.root) {
		return errContentChanged
	}
	return p.publishFiles(ctx, src, info)
}
