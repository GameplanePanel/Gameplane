package files

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"time"

	"github.com/GameplanePanel/gameplane/agent/internal/httpjson"
)

// editWrite writes the body at offset, in chunks that each claim their space
// on the volume first.
func (h *handler) editWrite(w http.ResponseWriter, req *http.Request) {
	defer func() { _ = req.Body.Close() }()
	h.editUse(w, req, func(e *editSession) error {
		off, err := queryInt(req, "offset")
		if err != nil {
			return err
		}
		return h.editWriteBody(w, req, e, off)
	})
}

// editRead answers up to length bytes at offset; a read at or past the end
// answers an empty body.
func (h *handler) editRead(w http.ResponseWriter, req *http.Request) {
	key, _, err := h.editPath(req)
	if err != nil {
		h.fail(w, err)
		return
	}
	off, err := queryInt(req, "offset")
	if err != nil {
		h.editFail(w, err)
		return
	}
	length, err := queryInt(req, "length")
	if err != nil {
		h.editFail(w, err)
		return
	}
	length = min(length, maxEditRead)
	e, err := h.volume().edits.get(req.URL.Query().Get("id"), key)
	if err != nil {
		h.editFail(w, err)
		return
	}
	e.rw.RLock()
	if e.done {
		e.rw.RUnlock()
		h.editFail(w, errSessionClosed)
		return
	}
	buf := make([]byte, length)
	n, rerr := e.tmp.ReadAt(buf, off)
	e.rw.RUnlock()
	if rerr != nil && !errors.Is(rerr, io.EOF) {
		h.editFail(w, fmt.Errorf("read: %w", rerr))
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Length", strconv.Itoa(n))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(buf[:n])
}

// editStat answers the current size of the session's copy.
func (h *handler) editStat(w http.ResponseWriter, req *http.Request) {
	key, _, err := h.editPath(req)
	if err != nil {
		h.fail(w, err)
		return
	}
	e, err := h.volume().edits.get(req.URL.Query().Get("id"), key)
	if err != nil {
		h.editFail(w, err)
		return
	}
	e.rw.RLock()
	if e.done {
		e.rw.RUnlock()
		h.editFail(w, errSessionClosed)
		return
	}
	fi, err := e.tmp.Stat()
	e.rw.RUnlock()
	if err != nil {
		h.editFail(w, fmt.Errorf("stat: %w", err))
		return
	}
	httpjson.Write(w, http.StatusOK, map[string]int64{"size": fi.Size()})
}

func (h *handler) editTruncate(w http.ResponseWriter, req *http.Request) {
	h.editUse(w, req, func(e *editSession) error {
		size, err := queryInt(req, "size")
		if err != nil {
			return err
		}
		if size > h.maxUploadBytes {
			return errTooLarge
		}
		return h.truncateCopy(e, size)
	})
}

func (h *handler) editSync(w http.ResponseWriter, req *http.Request) {
	h.editUse(w, req, func(e *editSession) error {
		if err := e.tmp.Sync(); err != nil {
			return fmt.Errorf("sync: %w", err)
		}
		return nil
	})
}

// editWriteBody copies the request body into e's copy at off. Only a clean
// end of the body counts as success: a body cut short (the client went away
// mid-request) is an error. Each chunk claims its space first, and moves the
// session's idle timeout, so a long upload that keeps making progress is
// never aborted as idle; a body that stops arriving for editStallTimeout
// fails the request.
func (h *handler) editWriteBody(w http.ResponseWriter, req *http.Request, e *editSession, off int64) error {
	if off > h.maxUploadBytes || req.ContentLength > h.maxUploadBytes-off {
		return errTooLarge
	}
	start := off
	rc := http.NewResponseController(w)
	buf := make([]byte, 256<<10)
	for {
		// Not every ResponseWriter supports deadlines (tests use a
		// recorder); without one the request runs as before.
		_ = rc.SetReadDeadline(time.Now().Add(editStallTimeout))
		n, rerr := req.Body.Read(buf)
		if err := req.Context().Err(); err != nil {
			return err
		}
		if n > 0 {
			if off > h.maxUploadBytes-int64(n) {
				return errTooLarge
			}
			res, err := h.volume().reserve(int(e.tmp.Fd()), uint64(n))
			if err != nil {
				return err
			}
			_, err = e.tmp.WriteAt(buf[:n], off)
			res.release()
			if err != nil {
				return fmt.Errorf("write: %w", err)
			}
			off += int64(n)
			e.timer.Reset(editIdleTimeout)
		}
		switch {
		case rerr == nil:
		case errors.Is(rerr, io.EOF):
			if req.ContentLength >= 0 && off-start != req.ContentLength {
				return io.ErrUnexpectedEOF
			}
			return nil
		default:
			return fmt.Errorf("read body: %w", rerr)
		}
	}
}

// truncateCopy sets the size of e's copy; growing it claims the added space
// first, like an upload.
func (h *handler) truncateCopy(e *editSession, size int64) error {
	fi, err := e.tmp.Stat()
	if err != nil {
		return fmt.Errorf("stat copy: %w", err)
	}
	if size > fi.Size() {
		res, err := h.volume().reserve(int(e.tmp.Fd()), nonNegative(size-fi.Size()))
		if err != nil {
			return err
		}
		defer res.release()
	}
	if err := e.tmp.Truncate(size); err != nil {
		return fmt.Errorf("truncate: %w", err)
	}
	return nil
}
