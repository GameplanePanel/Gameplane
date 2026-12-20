package files

import (
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"

	"golang.org/x/sys/unix"
)

// stream stores a raw request body at path, optionally resuming after the
// first offset bytes of the existing file (spec 040 T007). It is PUT
// /files/stream?path=&offset=N. Like every write it goes through a temp file
// that is renamed over the target only once the body has been copied in full.
func (h *handler) stream(w http.ResponseWriter, req *http.Request) {
	q := req.URL.Query()
	comps, err := h.followed(q.Get("path"), true)
	if err != nil {
		h.fail(w, err)
		return
	}
	if len(comps) == 0 {
		http.Error(w, "is a directory", http.StatusBadRequest)
		return
	}
	var offset int64
	if s := q.Get("offset"); s != "" {
		offset, err = strconv.ParseInt(s, 10, 64)
		if err != nil || offset < 0 {
			http.Error(w, "invalid offset", http.StatusBadRequest)
			return
		}
	}
	if offset > h.maxUploadBytes || req.ContentLength > h.maxUploadBytes-offset {
		http.Error(w, "upload exceeds size limit", http.StatusRequestEntityTooLarge)
		return
	}
	defer func() { _ = req.Body.Close() }()
	limit := h.maxUploadBytes - offset
	if h.policy != nil && req.ContentLength >= 0 {
		limit = req.ContentLength
	}
	body := http.MaxBytesReader(w, req.Body, limit)
	defer func() { _ = body.Close() }()

	err = h.storeStream(comps, offset, req.ContentLength, body)
	if err != nil {
		h.fail(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// streamHeadroomBytes is the free space every upload must leave on the volume,
// beyond what in-flight uploads have reserved. An upload is refused before
// writing when its reservation would cut into the floor, and an unknown-length
// upload is aborted when its next chunk would. The floor is a best-effort
// safeguard, not reserved capacity: the game and other writers on the volume
// are not counted, and quotas are not visible to statfs.
const streamHeadroomBytes = 64 << 20

// streamRecheckBytes is the chunk an unknown-length upload reserves at a time:
// it holds one chunk, and claims the next (re-checking the volume's free space)
// before copying past it.
const streamRecheckBytes = 8 << 20

// storeStream writes the file at comps: the first offset bytes of the existing
// file (when offset > 0), then the body. The offset prefix stays in the file
// until the commit, so the free-space check counts it as well as the body.
//
// A known length (contentLength >= 0) reserves offset+contentLength bytes on the
// volume, so concurrent uploads cannot each claim the same free space. As those
// bytes reach the temp file the reservation shrinks by the same amount (free
// already reflects them), and whatever is left is released when the upload
// finishes. An unknown length reserves the resume offset plus one
// streamRecheckBytes chunk, then claims each further chunk before copying it,
// so concurrent unknown-length uploads cannot each count the same free space
// either. Every claim must leave streamHeadroomBytes free beyond all
// reservations.
func (h *handler) storeStream(comps []string, offset, contentLength int64, body io.Reader) error {
	rootFD, err := openRoot(h.root)
	if err != nil {
		return err
	}
	defer closeFD(rootFD)
	parents := parentsOf(comps)
	name := comps[len(comps)-1]
	if offset > 0 && !h.allowed(relative(comps), "upload", "write", "read") {
		return os.ErrPermission
	}
	dirFD, err := h.writeParent(rootFD, parents, name, offset == 0)
	if err != nil {
		return err
	}
	defer closeFD(dirFD)

	// A length of 0 is a known, empty body; only a negative length is unknown.
	known := contentLength >= 0
	// offset is non-negative (checked by stream).
	var prefix uint64
	if offset > 0 {
		prefix = uint64(offset)
	}
	// offset is non-negative and offset+contentLength at most maxUploadBytes
	// (checked by stream), so a known claim is non-negative. An unknown claim is
	// the prefix plus the first chunk.
	claim := uint64(streamRecheckBytes) + prefix
	if known {
		claim = prefix
		if contentLength > 0 {
			claim += uint64(contentLength)
		}
	}
	res, err := h.volume().reserve(dirFD, claim)
	if err != nil {
		return err
	}
	defer res.release()

	return h.storeFile(dirFD, parents, name, ".stream-", storeReplace, func(dst io.Writer) error {
		dst = &consumingWriter{dst: dst, res: res}
		if offset > 0 {
			if err := h.copyPrefix(dst, dirFD, parents, name, offset); err != nil {
				return err
			}
		}
		src := body
		if !known {
			src = &spaceGuard{res: res, dirFD: dirFD, r: body, next: streamRecheckBytes}
		}
		if h.policy != nil {
			src = archiveReader{h.ctx, src}
		}
		n, err := io.Copy(dst, src)
		if err != nil {
			return fmt.Errorf("copy body %q: %w", name, err)
		}
		if h.policy != nil && known && n != contentLength {
			return errBadPath
		}
		return nil
	})
}

// reservation is the volume space a known-length upload has claimed and not yet
// written. left is the part still held in handler.reserved.
type reservation struct {
	h    *handler
	left uint64
}

// reserve claims n bytes on the volume of dirFD. It refuses with errNoSpace
// when n plus streamHeadroomBytes does not fit beside the bytes other uploads
// have reserved. The free space is read while reserveMu is held, so no other
// upload can consume its claim between the reading and this claim. The claim is
// held until the reservation is released.
func (h *handler) reserve(dirFD int, n uint64) (*reservation, error) {
	h.reserveMu.Lock()
	defer h.reserveMu.Unlock()
	if err := h.fitLocked(dirFD, n); err != nil {
		return nil, err
	}
	h.reserved += n
	return &reservation{h: h, left: n}, nil
}

// fitLocked refuses with errNoSpace when n bytes plus streamHeadroomBytes do
// not fit in the free space of the volume of dirFD beyond h.reserved. The
// caller holds reserveMu.
func (h *handler) fitLocked(dirFD int, n uint64) error {
	free, err := h.free(dirFD)
	if err != nil {
		return err
	}
	if avail := availableBytes(free, h.reserved); avail < streamHeadroomBytes || avail-streamHeadroomBytes < n {
		return errNoSpace
	}
	return nil
}

// renew drops what the reservation still holds and claims n bytes in its place,
// under the same rule as reserve. On a refusal the reservation holds nothing.
func (r *reservation) renew(dirFD int, n uint64) error {
	h := r.h
	h.reserveMu.Lock()
	defer h.reserveMu.Unlock()
	h.reserved -= r.left
	r.left = 0
	if err := h.fitLocked(dirFD, n); err != nil {
		return err
	}
	h.reserved += n
	r.left = n
	return nil
}

// consume moves up to n bytes out of the reservation, because they have been
// written and free now reflects them.
func (r *reservation) consume(n uint64) {
	r.h.reserveMu.Lock()
	defer r.h.reserveMu.Unlock()
	if n > r.left {
		n = r.left
	}
	r.left -= n
	r.h.reserved -= n
}

// release drops whatever the upload has not yet consumed. It is deferred, so it
// runs on every return path.
func (r *reservation) release() { r.consume(r.left) }

// consumingWriter passes writes to dst and consumes the written bytes from res.
type consumingWriter struct {
	dst io.Writer
	res *reservation
}

func (w *consumingWriter) Write(p []byte) (int, error) {
	n, err := w.dst.Write(p)
	if n > 0 {
		w.res.consume(uint64(n))
	}
	return n, err
}

// availableBytes is free minus reserved, never below zero.
func availableBytes(free, reserved uint64) uint64 {
	if reserved >= free {
		return 0
	}
	return free - reserved
}

// spaceGuard reads an unknown-length body one streamRecheckBytes chunk at a
// time. The upload's reservation holds the current chunk; before passing on
// bytes past it, the guard reads one byte ahead and, only when the body goes
// on, renews the reservation for the next chunk. A refusal
// returns errNoSpace, which aborts the copy; storeFile then removes the temp
// file.
type spaceGuard struct {
	res   *reservation
	dirFD int
	r     io.Reader
	read  int64
	next  int64
}

func (g *spaceGuard) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	if g.read >= g.next {
		// Look one byte ahead: a body that ends exactly at the chunk boundary
		// needs no further chunk, so its end must not be refused.
		var b [1]byte
		n, err := g.r.Read(b[:])
		if n == 0 {
			return 0, err
		}
		if err := g.res.renew(g.dirFD, streamRecheckBytes); err != nil {
			return 0, err
		}
		g.next = g.read + streamRecheckBytes
		g.read++
		p[0] = b[0]
		return 1, err
	}
	// Never read past the chunk the reservation covers.
	if rest := g.next - g.read; int64(len(p)) > rest {
		p = p[:rest]
	}
	n, err := g.r.Read(p)
	g.read += int64(n)
	return n, err
}

// copyPrefix copies the first n bytes of the existing regular file name in
// dirFD into dst. The file must be at least n bytes long.
func (h *handler) copyPrefix(dst io.Writer, dirFD int, parents []string, name string, n int64) error {
	fd, err := h.openChild(dirFD, parents, name, fileFlags)
	if err != nil {
		return err
	}
	// openChild succeeded, so fd is a valid descriptor.
	f := os.NewFile(uintptr(fd), name)
	defer func() { _ = f.Close() }()
	fi, err := f.Stat()
	if err != nil {
		return fmt.Errorf("stat %q: %w", name, err)
	}
	if !fi.Mode().IsRegular() {
		return fmt.Errorf("%w: not a regular file", errBadPath)
	}
	if fi.Size() < n {
		return errBadOffset
	}
	var src io.Reader = f
	if h.policy != nil {
		src = archiveReader{h.ctx, f}
	}
	if _, err := io.CopyN(dst, src, n); err != nil {
		return fmt.Errorf("copy prefix %q: %w", name, err)
	}
	return nil
}

// free reports the bytes available to unprivileged writers on the volume that
// holds dirFD. nil h.freeBytes means statfs.
func (h *handler) free(dirFD int) (uint64, error) {
	if h.freeBytes != nil {
		return h.freeBytes(dirFD)
	}
	var s unix.Statfs_t
	if err := unix.Fstatfs(dirFD, &s); err != nil {
		return 0, fmt.Errorf("statfs: %w", err)
	}
	if s.Bsize <= 0 {
		return 0, nil
	}
	return s.Bavail * uint64(s.Bsize), nil
}
