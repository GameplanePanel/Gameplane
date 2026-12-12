package files

import (
	"errors"
	"io"
	"mime"
	"mime/multipart"
	"os"
	"slices"
	"strings"

	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
	"golang.org/x/sys/unix"
)

// scopedUpload validates every multipart destination before committing the
// first part. Unlinked staging files preserve bounded memory and cannot be
// opened from the game volume by name.
func (h *handler) scopedUpload(reader *multipart.Reader, parents []string) error {
	type stagedPart struct {
		name string
		f    *os.File
	}
	var staged []stagedPart
	defer func() {
		for _, part := range staged {
			_ = part.f.Close()
		}
	}()
	seen := map[string]bool{}
	for {
		part, err := reader.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return errBadPath
		}
		name := part.FileName()
		if name == "" {
			_ = part.Close()
			continue
		}
		_, params, err := mime.ParseMediaType(part.Header.Get("Content-Disposition"))
		if err != nil || name != params["filename"] || !sa.ValidPath(name) || strings.HasPrefix(name, ".") || seen[name] || len(staged) >= maxUploadFiles {
			return errBadPath
		}
		seen[name] = true
		loc := append(slices.Clone(parents), name)
		if !h.allowed(relative(loc), "upload") {
			return os.ErrPermission
		}
		entry, err := h.statEntry(loc)
		switch {
		case errors.Is(err, unix.ENOENT):
			if !h.allowed(relative(loc), "create", "list") {
				return os.ErrPermission
			}
		case err != nil:
			return err
		case entry.Dir || !h.allowed(relative(loc), "write", "read"):
			return os.ErrPermission
		}
		file, err := os.CreateTemp(h.root, ".upload-stage-")
		if err != nil {
			return err
		}
		staged = append(staged, stagedPart{name, file})
		if err = os.Remove(file.Name()); err != nil {
			return err
		}
		n, err := io.Copy(file, io.LimitReader(part, maxUploadFileBytes+1))
		_ = part.Close()
		if err != nil || n > maxUploadFileBytes {
			return errBadPath
		}
		if _, err = file.Seek(0, io.SeekStart); err != nil {
			return err
		}
	}
	if len(staged) == 0 {
		return errBadPath
	}
	if err := h.makeDirs(parents); err != nil {
		return err
	}
	for _, part := range staged {
		if err := h.storePart(parents, part.name, part.f, maxUploadFileBytes); err != nil {
			return err
		}
	}
	return nil
}
