package files

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/GameplanePanel/gameplane/agent/internal/httpjson"
	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
)

// An edit session lets a client change a file in any order: write at any
// offset, read back what it wrote, truncate and sync, the way SFTP clients
// such as sshfs and editors do. The changes go to a temporary copy next to
// the file, which replaces it only at the commit, through the same access-
// preserving rename as every other write. An abort or an idle session leaves
// the file untouched.
//
//	POST   /files/editopen?path=&keep=&excl=      -> {"id","size"}
//	PUT    /files/editwrite?path=&id=&offset=     body = bytes
//	GET    /files/editread?path=&id=&offset=&length=
//	GET    /files/editstat?path=&id=              -> {"size"}
//	POST   /files/edittruncate?path=&id=&size=
//	POST   /files/editsync?path=&id=
//	POST   /files/editcommit?path=&id=
//	DELETE /files/editabort?path=&id=
//
// keep=true starts from the current content of the file (a file that does
// not exist yet starts empty); excl=true refuses an existing file at the
// commit as at the open. Every call names the path the session was opened
// for, so the API checks the caller's access to it as for any other write.
// Scoped callers can require existing=true when they already found the
// destination. A missing entry then fails even for callers allowed to create.

const (
	// editIdleTimeout aborts a session nobody used for this long.
	editIdleTimeout = 15 * time.Minute
	// maxEditSessions caps the open sessions of one agent.
	maxEditSessions = 256
	// maxEditRead caps one editread answer.
	maxEditRead = 1 << 20
	// editStallTimeout ends an editwrite whose body stops arriving, so a
	// stalled client can't hold the session open past its idle timeout.
	editStallTimeout = 2 * time.Minute
)

var (
	errNoSession     = errors.New("no such edit session")
	errTooManyEdits  = errors.New("too many open edit sessions")
	errSessionClosed = errors.New("edit session closed")
	errEditAborted   = errors.New("edit session aborted")
	// errEditFailed refuses the commit of a session that had a failed
	// write or truncate: the copy may hold part of it, so it is aborted.
	errEditFailed = errors.New("an earlier write in this edit session failed")
)

type editDecision struct {
	commit bool
	ctx    context.Context
}

// editSession is one open session. ops hold rw for reading while they use
// tmp, so the commit and the abort (which take it for writing) wait for
// writes in progress.
type editSession struct {
	id    string
	path  string
	rw    sync.RWMutex
	tmp   *os.File
	done  bool
	cmd   chan editDecision
	res   chan error // the result of the commit or abort
	timer *time.Timer
	// failed is set by a write or truncate that returned an error.
	failed atomic.Bool
}

// editSessions holds the open sessions of a handler.
type editSessions struct {
	mu   sync.Mutex
	byID map[string]*editSession
	// opening counts sessions being opened, so concurrent opens can't
	// pass the limit together.
	opening int
}

func (s *editSessions) get(id, path string) (*editSession, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	e, ok := s.byID[id]
	if !ok || e.path != path {
		return nil, errNoSession
	}
	e.timer.Reset(editIdleTimeout)
	return e, nil
}

func (s *editSessions) drop(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if e, ok := s.byID[id]; ok {
		e.timer.Stop()
		delete(s.byID, id)
	}
}

// editPath returns the session path key and components of a request.
func (h *handler) editPath(req *http.Request) (string, []string, error) {
	raw := req.URL.Query().Get("path")
	comps, err := h.followed(raw, true)
	if err != nil {
		return "", nil, err
	}
	if len(comps) == 0 {
		return "", nil, errNotFile
	}
	key := strings.Join(comps, "/")
	if h.policy != nil {
		// Pin both spellings, the UID, the authenticated credential and the
		// exact grants and Blocks checked at open. Legacy sessions have no
		// prefix and cannot name a scoped session even with the same ID.
		policy := sha256.Sum256([]byte(req.Header.Get(sa.FilePolicyHeader)))
		key = fmt.Sprintf("%x\x00%s\x00%s", policy, strings.TrimPrefix(raw, "/"), key)
	}
	return key, comps, nil
}

// editFail answers a session error.
func (h *handler) editFail(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, errNoSession), errors.Is(err, errSessionClosed):
		http.Error(w, errNoSession.Error(), http.StatusNotFound)
	case errors.Is(err, errTooManyEdits):
		http.Error(w, errTooManyEdits.Error(), http.StatusServiceUnavailable)
	case errors.Is(err, errBadAttr):
		http.Error(w, "invalid attribute", http.StatusBadRequest)
	case errors.Is(err, errTooLarge):
		http.Error(w, errTooLarge.Error(), http.StatusRequestEntityTooLarge)
	case errors.Is(err, errEditFailed):
		http.Error(w, errEditFailed.Error(), http.StatusConflict)
	default:
		h.fail(w, err)
	}
}

// editOpen starts a session. Its goroutine runs storeFile, whose fill hands
// the temp file to the session and then waits for the commit or the abort.
func (h *handler) editOpen(w http.ResponseWriter, req *http.Request) {
	key, comps, err := h.editPath(req)
	if err != nil {
		h.fail(w, err)
		return
	}
	q := req.URL.Query()
	keep, excl := q.Get("keep") == "true", q.Get("excl") == "true"
	edits := &h.volume().edits
	edits.mu.Lock()
	if edits.byID == nil {
		edits.byID = map[string]*editSession{}
	}
	full := len(edits.byID)+edits.opening >= maxEditSessions
	if !full {
		edits.opening++
	}
	edits.mu.Unlock()
	if full {
		h.editFail(w, errTooManyEdits)
		return
	}
	defer func() {
		edits.mu.Lock()
		edits.opening--
		edits.mu.Unlock()
	}()
	e := &editSession{id: rand.Text(), path: key, cmd: make(chan editDecision, 1), res: make(chan error, 1)}
	ready := make(chan error, 1)
	mode := storeReplace
	if excl {
		mode = storeCreate
	} else if h.policy != nil && q.Get("existing") == "true" {
		mode = storeExisting
	}
	var copied int64
	parents, name := parentsOf(comps), comps[len(comps)-1]
	go func() {
		started := false
		err := h.storeIn(parents, name, ".edit-", false, mode, func(dst io.Writer) error {
			tmp, ok := dst.(*os.File)
			if !ok {
				return errors.New("edit session needs a file")
			}
			// A create-only opener cannot copy a file that appeared after
			// the absence check. Publication still atomically refuses a collision.
			if keep && !excl && h.allowed(relative(comps), "read", "write") {
				n, copyErr := h.copyCurrent(tmp, comps, mode == storeExisting)
				if copyErr != nil {
					return copyErr
				}
				copied = n
			}
			e.tmp = tmp
			started = true
			ready <- nil
			decision := <-e.cmd
			if !decision.commit {
				return errEditAborted
			}
			// The original HTTP request ended when we returned the ID.
			// Only the private scoped handler may adopt the newly authorized
			// commit's cancellation signal for the publication check.
			if h.policy != nil {
				h.ctx = decision.ctx
			}
			return nil
		})
		if !started {
			ready <- err
			return
		}
		e.res <- err
	}()
	if err := <-ready; err != nil {
		h.editFail(w, err)
		return
	}
	e.timer = time.AfterFunc(editIdleTimeout, func() { _ = h.editFinish(e, false) })
	edits.mu.Lock()
	edits.byID[e.id] = e
	edits.mu.Unlock()
	httpjson.Write(w, http.StatusOK, map[string]any{"id": e.id, "size": copied})
}

// copyCurrent copies the current content of the regular file comps into dst.
// Report the number copied so an appending client starts at that exact byte.
func (h *handler) copyCurrent(dst *os.File, comps []string, required bool) (int64, error) {
	f, err := h.openFile(comps)
	if !required && errors.Is(err, os.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	defer func() { _ = f.Close() }()
	fi, err := f.Stat()
	if err != nil {
		return 0, fmt.Errorf("stat: %w", err)
	}
	if !fi.Mode().IsRegular() {
		return 0, errNotFile
	}
	if fi.Size() > h.maxUploadBytes {
		return 0, errTooLarge
	}
	// The copy takes as much space as the file: claim it under the same
	// free-space rule as uploads before writing anything.
	res, err := h.volume().reserve(int(dst.Fd()), nonNegative(fi.Size()))
	if err != nil {
		return 0, err
	}
	defer res.release()
	// Growth cannot consume space beyond the reservation. The publication
	// check also refuses a source that changed during the edit.
	var src io.Reader = f
	if h.policy != nil {
		src = archiveReader{h.ctx, f}
	}
	n, err := io.CopyN(dst, src, fi.Size())
	if err != nil {
		return 0, fmt.Errorf("copy current content: %w", err)
	}
	return n, nil
}

// editFinish commits or aborts e once and returns the result.
func (h *handler) editFinish(e *editSession, commit bool) error {
	e.rw.Lock()
	if e.done {
		e.rw.Unlock()
		return errSessionClosed
	}
	e.done = true
	e.rw.Unlock()
	h.volume().edits.drop(e.id)
	failed := commit && e.failed.Load()
	e.cmd <- editDecision{commit: commit && !failed, ctx: h.ctx}
	err := <-e.res
	if failed {
		return errEditFailed
	}
	if !commit && errors.Is(err, errEditAborted) {
		return nil
	}
	return err
}

// editUse runs fn on the session named by the request, with the session
// held open for the duration.
func (h *handler) editUse(w http.ResponseWriter, req *http.Request, fn func(e *editSession) error) {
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
	err = fn(e)
	if err != nil {
		// A failed write, truncate or sync invalidates the entire edit,
		// including failures parsing offsets or checking the size limit.
		e.failed.Store(true)
	}
	e.rw.RUnlock()
	if err != nil {
		h.editFail(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func queryInt(req *http.Request, key string) (int64, error) {
	v, err := strconv.ParseInt(req.URL.Query().Get(key), 10, 64)
	if err != nil || v < 0 {
		return 0, fmt.Errorf("%w: %s", errBadAttr, key)
	}
	return v, nil
}

// editEnd commits or aborts the session named by the request.
func (h *handler) editEnd(commit bool) http.HandlerFunc {
	return func(w http.ResponseWriter, req *http.Request) {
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
		if err := h.editFinish(e, commit); err != nil {
			h.editFail(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}
}
