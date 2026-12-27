package files

import (
	"errors"
	"io"
	"mime"
	"mime/multipart"
	"os"
	"slices"

	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
	"golang.org/x/sys/unix"
)

// scopedUpload validates every multipart destination before committing the
// first part. Unlinked staging files preserve bounded memory and cannot be
// opened from the game volume by name.
func (h *handler) scopedUpload(reader *multipart.Reader, parents []string) error {
	if len(parents) >= maxFileDepth {
		return errArchiveLimit
	}
	type stagedPart struct {
		name string
		f    *os.File
		size uint64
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
		if err != nil || name != params["filename"] || !sa.ValidFilePath(name) || name == "." || reservedName(name) || seen[name] || len(staged) >= maxUploadFiles {
			return errBadPath
		}
		seen[name] = true
		if err := h.checkUploadTarget(parents, name); err != nil {
			return err
		}
		file, err := os.CreateTemp(h.root, ".upload-stage-")
		if err != nil {
			return err
		}
		staged = append(staged, stagedPart{name: name, f: file})
		if err = os.Remove(file.Name()); err != nil {
			return err
		}
		n, err := h.stagePart(file, part)
		if errors.Is(err, errNoSpace) || errors.Is(err, unix.ENOSPC) {
			return errNoSpace
		}
		if err != nil || n < 0 || n > maxUploadFileBytes {
			return errBadPath
		}
		_ = part.Close()
		staged[len(staged)-1].size = uint64(n)
		if _, err = file.Seek(0, io.SeekStart); err != nil {
			return err
		}
	}
	if len(staged) == 0 {
		return errBadPath
	}
	// Recheck as one selection after the last byte arrives. A destination
	// may have changed while the client was sending another part.
	for _, part := range staged {
		if err := h.checkUploadTarget(parents, part.name); err != nil {
			return err
		}
	}
	if err := h.makeDirs(parents); err != nil {
		return err
	}
	for _, part := range staged {
		// The atomic destination copy temporarily coexists with the staged file.
		res, err := h.volume().reserve(int(part.f.Fd()), part.size)
		if err != nil {
			return err
		}
		err = h.storePart(parents, part.name, part.f, maxUploadFileBytes)
		res.release()
		if err != nil {
			return err
		}
	}
	return nil
}

func (h *handler) checkUploadTarget(parents []string, name string) error {
	loc := append(slices.Clone(parents), name)
	target := relative(loc)
	if !h.allowed(target, "upload") {
		return os.ErrPermission
	}
	st, err := h.statInfo(loc)
	switch {
	case errors.Is(err, unix.ENOENT):
		if !h.allowed(target, "create", "list") {
			return os.ErrPermission
		}
	case err != nil:
		return err
	case st.Mode&unix.S_IFMT != unix.S_IFREG || !h.allowsInode(&st) || !h.allowed(target, "write", "read"):
		return os.ErrPermission
	}
	return nil
}

func (h *handler) stagePart(file *os.File, src io.Reader) (int64, error) {
	fd := int(file.Fd())
	res, err := h.volume().reserve(fd, streamRecheckBytes)
	if err != nil {
		return 0, err
	}
	defer res.release()
	guard := &spaceGuard{res: res, dirFD: fd, r: src, next: streamRecheckBytes}
	return io.Copy(&consumingWriter{dst: file, res: res}, io.LimitReader(guard, maxUploadFileBytes+1))
}
