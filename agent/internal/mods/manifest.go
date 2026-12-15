package mods

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"syscall"
)

// manifestName is the per-volume install ledger. The leading dot keeps it
// out of mod listings and out of reach of client-supplied names (safeName
// rejects dotfiles). Filesystem confinement still applies to ledger reads and
// replacements. Each per-(version+loader)
// mod volume carries its own manifest, so metadata follows the files across
// game-version switches.
const manifestName = ".gameplane-mods.json"

// ModMeta records where an installed mod came from. The dashboard supplies
// it when installing from a registry (provider "upload" for direct uploads);
// the agent stamps sourceUrl/installedAt itself. Listings echo it back so
// the API can check for updates. A mod with no entry is "unmanaged" — a file
// placed out-of-band or installed before manifests existed.
type ModMeta struct {
	Provider      string `json:"provider"`
	ProjectID     string `json:"projectId,omitempty"`
	ProjectName   string `json:"projectName,omitempty"`
	VersionID     string `json:"versionId,omitempty"`
	VersionNumber string `json:"versionNumber,omitempty"`
	GameVersion   string `json:"gameVersion,omitempty"`
	Loader        string `json:"loader,omitempty"`
	SourceURL     string `json:"sourceUrl,omitempty"`
	InstalledAt   string `json:"installedAt,omitempty"`
}

// manifest is the on-disk schema, keyed by installed name (file name, or
// folder name for extract loaders — the same key space as the listing).
type manifest struct {
	Version int                 `json:"version"`
	Mods    map[string]*ModMeta `json:"mods"`
}

// A missing or corrupt file degrades to unmanaged listings. Never
// follow a ledger alias, block on a pipe or trust a replaced entry.
func manifestAt(root *os.Root) *manifest {
	info, err := root.Lstat(manifestName)
	if err != nil {
		return decodeManifest(nil, err)
	}
	if !info.Mode().IsRegular() {
		return decodeManifest(nil, ErrEscapesRoot)
	}
	f, err := root.OpenFile(manifestName, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return decodeManifest(nil, err)
	}
	defer func() { _ = f.Close() }()
	opened, err := f.Stat()
	if err != nil || !os.SameFile(info, opened) {
		return decodeManifest(nil, ErrEscapesRoot)
	}
	return decodeManifest(io.ReadAll(f))
}

func decodeManifest(data []byte, err error) *manifest {
	empty := &manifest{Version: 1, Mods: map[string]*ModMeta{}}
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			slog.Warn("mod manifest read", "err", err)
		}
		return empty
	}
	var parsed manifest
	if err := json.Unmarshal(data, &parsed); err != nil {
		slog.Warn("mod manifest corrupt; treating as empty", "err", err)
		return empty
	}
	if parsed.Mods == nil {
		parsed.Mods = map[string]*ModMeta{}
	}
	parsed.Version = 1
	return &parsed
}

// Use the same directory handle as the file operation. Metadata is
// best-effort and a failed ledger write cannot undo an installed mod.
func (h *handler) updateManifestInRoot(root *os.Root, fn func(map[string]*ModMeta)) {
	h.mu.Lock()
	defer h.mu.Unlock()
	m := manifestAt(root)
	fn(m.Mods)
	for name := range m.Mods {
		if _, err := root.Lstat(name); errors.Is(err, fs.ErrNotExist) {
			delete(m.Mods, name)
		}
	}
	if err := m.saveInRoot(root); err != nil {
		slog.Warn("mod manifest write", "err", err)
	}
}

func (m *manifest) saveInRoot(root *os.Root) error {
	data, err := json.Marshal(m)
	if err != nil {
		return err
	}
	tmpName := ".manifest-" + rand.Text()
	tmp, err := root.OpenFile(tmpName, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	info, err := tmp.Stat()
	if err != nil {
		_ = tmp.Close()
		return err
	}
	defer discardEntry(root, tmpName, info)
	_, writeErr := tmp.Write(data)
	closeErr := tmp.Close()
	if writeErr != nil {
		return writeErr
	}
	if closeErr != nil {
		return closeErr
	}
	if !sameEntry(root, tmpName, info) {
		return ErrEscapesRoot
	}
	return root.Rename(tmpName, manifestName)
}
