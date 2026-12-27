package mods

import (
	"archive/zip"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
)

// Existing lower-level fixtures start with paths to archives and
// temporary files. Open them once, as a real upload or download does,
// and exercise the same descriptor-based publication functions.
func (h *handler) swapInArchive(tmpZip, folder string, maxBytes int64) error {
	// O_NONBLOCK: a FIFO swapped in for the temp file must not hang the open.
	zf, err := os.OpenFile(filepath.Clean(tmpZip), os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return fmt.Errorf("open archive: %w", err)
	}
	defer func() { _ = zf.Close() }()
	root, err := h.openModsRoot()
	if err != nil {
		return err
	}
	defer root.Close()
	p := modPublication{root: root, name: folder}
	return p.installArchive(context.Background(), zf, maxBytes)
}

func (h *handler) publishTemp(tmpPath, name string) error {
	root, err := h.openModsRoot()
	if err != nil {
		return err
	}
	defer root.Close()
	file, err := root.OpenFile(filepath.Base(tmpPath), os.O_RDWR|syscall.O_NONBLOCK|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return err
	}
	tmp := &modTemp{root: root, name: filepath.Base(tmpPath), file: file, info: info}
	p := modPublication{root: root, name: name}
	return p.installTemp(context.Background(), tmp, false, h.maxBytes)
}

func (h *handler) download(ctx context.Context, rawURL, name string) (int64, error) {
	root, err := h.modsRoot(true)
	if err != nil {
		return 0, err
	}
	defer root.Close()
	return h.downloadInto(ctx, modPublication{root: root, name: name}, rawURL)
}

func (h *handler) removeEntry(name string) error {
	root, err := h.openModsRoot()
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	return removeModEntry(root, name, h.extract)
}

func loadManifest(dir string) *manifest {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return decodeManifest(nil, err)
	}
	defer root.Close()
	return manifestAt(root)
}

func (m *manifest) save(dir string) error {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	return m.saveInRoot(root)
}

func (h *handler) updateManifest(fn func(map[string]*ModMeta)) {
	root, err := h.openModsRoot()
	if err != nil {
		panic(err)
	}
	defer root.Close()
	h.updateManifestInRoot(root, fn)
}

func dirSize(dir string) int64 { return contentSize(os.DirFS(dir)) }

func extractZip(zr *zip.Reader, root *os.Root, maxBytes int64) error {
	return extractArchive(context.Background(), zr, root, maxBytes)
}

// unzipInto extracts zipPath into dst, guarding against zip-slip and
// capping the total uncompressed size and entry count.
func unzipInto(zipPath, dst string, maxBytes int64) error {
	zr, err := zip.OpenReader(zipPath)
	if err != nil {
		return fmt.Errorf("%w: %w", errBadArchive, err)
	}
	defer func() { _ = zr.Close() }()
	if err := os.MkdirAll(dst, moduleDirMode); err != nil {
		return fmt.Errorf("create extraction dir: %w", err)
	}
	root, err := os.OpenRoot(dst)
	if err != nil {
		return fmt.Errorf("open extraction dir: %w", err)
	}
	defer func() { _ = root.Close() }()
	return extractZip(&zr.Reader, root, maxBytes)
}
