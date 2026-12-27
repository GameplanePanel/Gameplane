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

	kubejson "sigs.k8s.io/json"
)

// manifestName is the per-volume install ledger. The leading dot keeps it
// out of mod listings and out of reach of client-supplied names (safeName
// rejects dotfiles). Filesystem confinement still applies to ledger reads and
// replacements. Each per-(version+loader)
// mod volume carries its own manifest, so metadata follows the files across
// game-version switches.
const manifestName = ".gameplane-mods.json"

// Bound memory independently of the volume size and cap serialized ledgers
// at the same limit as the panel's projected listing.
const manifestByteLimit = 2 << 20

var errInvalidManifest = errors.New("invalid or oversized mod manifest")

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
	Version  int                 `json:"version"`
	Mods     map[string]*ModMeta `json:"mods"`
	observed fs.FileInfo
	readOnly bool
}

// A missing or corrupt file degrades to unmanaged listings. Never
// follow a ledger alias, block on a pipe or trust a replaced entry.
func manifestAt(root *os.Root) *manifest {
	info, err := root.Lstat(manifestName)
	if err != nil {
		return decodeManifest(nil, err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		// Never follow a ledger alias. An atomic rename may replace only
		// this same directory entry with an independent local manifest.
		m := decodeManifest(nil, fs.ErrNotExist)
		m.observed = info
		return m
	}
	if !info.Mode().IsRegular() || info.Size() > manifestByteLimit {
		return decodeManifest(nil, errInvalidManifest)
	}
	f, err := root.OpenFile(manifestName, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return decodeManifest(nil, err)
	}
	defer func() { _ = f.Close() }()
	opened, err := f.Stat()
	if err != nil || !os.SameFile(info, opened) || opened.Size() > manifestByteLimit {
		return decodeManifest(nil, ErrEscapesRoot)
	}
	m := decodeManifest(io.ReadAll(io.LimitReader(f, manifestByteLimit+1)))
	m.observed = opened
	if !m.unchanged(root) {
		return decodeManifest(nil, errContentChanged)
	}
	return m
}

func decodeManifest(data []byte, err error) *manifest {
	empty := &manifest{Version: 1, Mods: map[string]*ModMeta{}}
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			slog.Warn("mod manifest read", "err", err)
			empty.readOnly = true
		}
		return empty
	}
	empty.readOnly = true
	if len(data) > manifestByteLimit {
		return empty
	}
	var parsed manifest
	violations, err := kubejson.UnmarshalStrict(data, &parsed)
	if err != nil || len(violations) > 0 || parsed.Version != 1 || parsed.Mods == nil {
		slog.Warn("unrecognized mod manifest, treating content as unmanaged")
		return empty
	}
	for name, meta := range parsed.Mods {
		if safe, err := safeName(name); err != nil || safe != name || meta == nil {
			return empty
		}
	}
	return &parsed
}

func (m *manifest) unchanged(root *os.Root) bool {
	current, err := root.Lstat(manifestName)
	if m.observed == nil {
		return errors.Is(err, fs.ErrNotExist)
	}
	return err == nil && os.SameFile(m.observed, current) &&
		current.Size() == m.observed.Size() && current.ModTime().Equal(m.observed.ModTime())
}

// Use the same directory handle as the file operation. Metadata is
// best-effort and a failed ledger write cannot undo an installed mod.
func (h *handler) updateManifestInRoot(root *os.Root, fn func(map[string]*ModMeta)) {
	h.mu.Lock()
	defer h.mu.Unlock()
	m := manifestAt(root)
	if m.readOnly {
		return
	}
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
	if m.readOnly || m.Version != 1 || m.Mods == nil {
		return errInvalidManifest
	}
	data, err := json.Marshal(m)
	if err != nil {
		return err
	}
	if len(data) > manifestByteLimit {
		return errInvalidManifest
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
	if !m.unchanged(root) {
		return errContentChanged
	}
	return root.Rename(tmpName, manifestName)
}
