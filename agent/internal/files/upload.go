package files

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"time"
)

// maxWriteBytes caps a single /files/write or /files/create body. The API-side ws proxy
// already enforces 64 MiB, so this is defense-in-depth against direct
// agent access with a valid mTLS cert.
const maxWriteBytes = 64 << 20

// maxUploadFileBytes caps each individual file in a multipart upload.
// The MaxBytesReader on the request body is a *total* budget — without a
// per-file cap, one oversized file is still allowed as long as it fits
// inside that total.
const maxUploadFileBytes = 64 << 20

// maxUploadFiles caps the number of attachments per request. Reasonable
// uploads (config patches, mod files) come in small counts; thousands
// of tiny files are an attempted inode-exhaustion DoS.
const maxUploadFiles = 64

func (h *handler) write(w http.ResponseWriter, req *http.Request) {
	h.storeRequest(w, req, false)
}

// create publishes a new file only if the destination remains absent; an
// existing entry returns 409, and an oversized body returns 413 without publishing.
func (h *handler) create(w http.ResponseWriter, req *http.Request) {
	h.storeRequest(w, req, true)
}

// storeRequest shares the bounded, atomic write path for create and replace.
// Copy failures leave the destination untouched; body-limit failures are 413.
func (h *handler) storeRequest(w http.ResponseWriter, req *http.Request, createOnly bool) {
	if deadline, ok := req.Context().Deadline(); ok {
		rc := http.NewResponseController(w)
		if err := rc.SetReadDeadline(deadline); err == nil {
			defer func() { _ = rc.SetReadDeadline(time.Time{}) }()
		}
	}
	// A write follows a link to its target; a create makes a new entry.
	comps, err := h.followed(req.URL.Query().Get("path"), !createOnly)
	if err != nil {
		h.fail(w, err)
		return
	}
	defer func() { _ = req.Body.Close() }()
	body := http.MaxBytesReader(w, req.Body, maxWriteBytes)
	// The data goes to a temp file next to the target and is renamed over it
	// only on success, so any error after the copy starts (ENOSPC, a body that
	// ends early, an agent restart mid-copy) leaves the previous file intact
	// (F-102). The whole sequence runs through one parent directory descriptor.
	store := h.writeFile
	if createOnly {
		store = h.createFile
	}
	err = store(comps, func(dst io.Writer) error {
		_, copyErr := io.Copy(dst, body)
		if copyErr != nil {
			return copyErr
		}
		return req.Context().Err()
	})
	if err != nil {
		if errors.Is(req.Context().Err(), context.DeadlineExceeded) {
			// chi's timeout middleware writes the gateway timeout on return.
			return
		}
		if errors.Is(err, os.ErrDeadlineExceeded) {
			http.Error(w, "file write timed out", http.StatusGatewayTimeout)
			return
		}
		h.fail(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *handler) upload(w http.ResponseWriter, req *http.Request) {
	const maxFormSize = int64(64 << 20)
	// Bound the whole request body first, then stream the parts one at a
	// time. ParseMultipartForm would buffer the entire form (memory plus
	// a temp-file spill) before any of it could be validated.
	req.Body = http.MaxBytesReader(w, req.Body, maxFormSize)
	mr, err := req.MultipartReader()
	if err != nil {
		h.badRequest(w, err)
		return
	}
	comps, err := h.followed(req.URL.Query().Get("path"), true)
	if err != nil {
		h.fail(w, err)
		return
	}
	if h.policy != nil {
		if err := h.scopedUpload(mr, comps); err != nil {
			h.fail(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if err := h.makeDirs(comps); err != nil {
		h.fail(w, err)
		return
	}
	count := 0
	foundAnyPart := false
	for {
		part, err := mr.NextPart()
		// NextPart returns io.EOF at a genuine closing boundary, but
		// io.ErrUnexpectedEOF when the body is truncated mid-stream without a
		// closing boundary. We check for each explicitly so errorlint can
		// verify error handling without conflating the two cases.
		if errors.Is(err, io.EOF) {
			break
		}
		if errors.Is(err, io.ErrUnexpectedEOF) {
			h.badRequest(w, err)
			return
		}
		if err != nil {
			h.badRequest(w, err)
			return
		}
		foundAnyPart = true
		if part.FileName() == "" {
			// A plain form field, not an attachment: nothing to store.
			_ = part.Close()
			continue
		}
		count++
		if count > maxUploadFiles {
			_ = part.Close()
			h.badRequest(w, fmt.Errorf("too many files (max %d)", maxUploadFiles))
			return
		}
		saveErr := h.storePart(comps, part.FileName(), part, maxUploadFileBytes)
		_ = part.Close()
		if saveErr != nil {
			if errors.Is(saveErr, io.ErrUnexpectedEOF) {
				h.badRequest(w, saveErr)
				return
			}
			h.fail(w, saveErr)
			return
		}
	}
	// If ContentLength > 0 but we didn't find any parts, the multipart body is malformed
	if !foundAnyPart && req.ContentLength > 0 {
		h.badRequest(w, errors.New("malformed multipart body"))
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// savePart streams one multipart part into the directory dir (an absolute
// path below root) under a sanitized name, refusing anything larger than
// limit bytes and any destination that is a symlink. It is a thin wrapper
// over handler.storePart, which does the work through directory descriptors.
func savePart(root, dir, filename string, src io.Reader, limit int64) error {
	h := &handler{root: root}
	comps, err := relComponents(h.root, dir)
	if err != nil {
		return err
	}
	return h.storePart(comps, filename, src, limit)
}

// storePart stores one upload part in the directory comps (below the root)
// under a sanitized name. It writes to a temp file in that directory first
// and renames it over the final name only once the copy succeeds, so a
// failure partway through (a truncated/erroring source, or an over-limit
// part) removes only the temp file — a pre-existing file at that name is left
// untouched instead of being deleted (F-102).
func (h *handler) storePart(comps []string, filename string, src io.Reader, limit int64) error {
	// Sanitize filename — reject anything that would climb out of the directory.
	name := filepath.Base(filename)
	if name == "." || name == ".." || name == string(os.PathSeparator) {
		return errors.New("invalid filename")
	}
	if reservedName(name) {
		return errDotfile
	}
	return h.storeIn(comps, name, ".upload-", false, storeReplace, func(dst io.Writer) error {
		// Read one byte past the cap: if that byte materializes the part is
		// over the limit, whatever its multipart headers claimed.
		n, err := io.Copy(dst, io.LimitReader(src, limit+1))
		if err != nil {
			return fmt.Errorf("save %q: %w", name, err)
		}
		if n > limit {
			return fmt.Errorf("file %q exceeds %d-byte limit", name, limit)
		}
		return nil
	})
}
