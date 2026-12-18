package files

import (
	"bytes"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// esOpen opens an edit session on path (extra are more query pairs) and
// returns its id.
func esOpen(t *testing.T, srv, path string, extra ...string) string {
	t.Helper()
	kv := append([]string{"path", path}, extra...)
	code, body := saDo(t, http.MethodPost, saURL(srv, "/files/editopen", kv...), nil)
	if code != http.StatusOK {
		t.Fatalf("editopen %s: status %d body %q", path, code, body)
	}
	var out struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(body, &out); err != nil || out.ID == "" {
		t.Fatalf("editopen answer %q: %v", body, err)
	}
	return out.ID
}

// esWrite writes data at offset in session id and returns the status.
func esWrite(t *testing.T, srv, path, id, offset string, data []byte) int {
	t.Helper()
	code, _ := saDo(t, http.MethodPut,
		saURL(srv, "/files/editwrite", "path", path, "id", id, "offset", offset), bytes.NewReader(data))
	return code
}

// esRead reads length bytes at offset from session id.
func esRead(t *testing.T, srv, path, id, offset, length string) (int, []byte) {
	t.Helper()
	return saDo(t, http.MethodGet,
		saURL(srv, "/files/editread", "path", path, "id", id, "offset", offset, "length", length), nil)
}

// esEnd commits (POST editcommit) or aborts (DELETE editabort) session id.
func esEnd(t *testing.T, srv, path, id string, commit bool) int {
	t.Helper()
	method, route := http.MethodDelete, "/files/editabort"
	if commit {
		method, route = http.MethodPost, "/files/editcommit"
	}
	code, _ := saDo(t, method, saURL(srv, route, "path", path, "id", id), nil)
	return code
}

// esTempFiles lists the edit temporary files left in dir.
func esTempFiles(t *testing.T, dir string) []string {
	t.Helper()
	ents, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range ents {
		if strings.HasPrefix(e.Name(), ".edit-") {
			out = append(out, e.Name())
		}
	}
	return out
}

func TestEditSessionWriteOutOfOrderCommit(t *testing.T) {
	srv, root := saServer(t)
	p := filepath.Join(root, "doc.txt")
	id := esOpen(t, srv, "/doc.txt")
	if _, err := os.Stat(p); !os.IsNotExist(err) {
		t.Fatalf("target exists before commit: %v", err)
	}
	if code := esWrite(t, srv, "/doc.txt", id, "6", []byte("world")); code != http.StatusNoContent {
		t.Fatalf("write at 6: status %d, want 204", code)
	}
	if code := esWrite(t, srv, "/doc.txt", id, "0", []byte("hello ")); code != http.StatusNoContent {
		t.Fatalf("write at 0: status %d, want 204", code)
	}
	code, body := saDo(t, http.MethodGet, saURL(srv, "/files/editstat", "path", "/doc.txt", "id", id), nil)
	if code != http.StatusOK || strings.TrimSpace(string(body)) != `{"size":11}` {
		t.Fatalf("editstat: status %d body %q, want size 11", code, body)
	}
	code, got := esRead(t, srv, "/doc.txt", id, "0", "64")
	if code != http.StatusOK || string(got) != "hello world" {
		t.Fatalf("read all: status %d %q, want hello world", code, got)
	}
	code, got = esRead(t, srv, "/doc.txt", id, "6", "5")
	if code != http.StatusOK || string(got) != "world" {
		t.Fatalf("read at 6: status %d %q, want world", code, got)
	}
	if _, err := os.Stat(p); !os.IsNotExist(err) {
		t.Fatalf("target changed before commit: %v", err)
	}
	if code := esEnd(t, srv, "/doc.txt", id, true); code != http.StatusNoContent {
		t.Fatalf("commit: status %d, want 204", code)
	}
	if got, err := os.ReadFile(p); err != nil || string(got) != "hello world" {
		t.Fatalf("committed content %q, %v; want hello world", got, err)
	}
}

func TestEditSessionKeepStartsFromCurrent(t *testing.T) {
	srv, root := saServer(t)
	p := filepath.Join(root, "level.dat")
	saWrite(t, p, []byte("abcdef"), 0o640)
	id := esOpen(t, srv, "/level.dat", "keep", "true")
	code, body := saDo(t, http.MethodGet, saURL(srv, "/files/editstat", "path", "/level.dat", "id", id), nil)
	if code != http.StatusOK || strings.TrimSpace(string(body)) != `{"size":6}` {
		t.Fatalf("keep editstat: status %d body %q, want size 6", code, body)
	}
	if code := esWrite(t, srv, "/level.dat", id, "2", []byte("XY")); code != http.StatusNoContent {
		t.Fatalf("write: status %d", code)
	}
	if code := esEnd(t, srv, "/level.dat", id, true); code != http.StatusNoContent {
		t.Fatalf("commit: status %d", code)
	}
	if got, _ := os.ReadFile(p); string(got) != "abXYef" {
		t.Fatalf("content %q, want abXYef", got)
	}
	if fi, err := os.Stat(p); err != nil || fi.Mode().Perm() != 0o640 {
		t.Fatalf("commit lost the file access: %v, %v", fi, err)
	}
}

func TestEditSessionWithoutKeepStartsEmpty(t *testing.T) {
	srv, root := saServer(t)
	p := filepath.Join(root, "level.dat")
	saWrite(t, p, []byte("abcdef"), 0o644)
	id := esOpen(t, srv, "/level.dat")
	code, body := saDo(t, http.MethodGet, saURL(srv, "/files/editstat", "path", "/level.dat", "id", id), nil)
	if code != http.StatusOK || strings.TrimSpace(string(body)) != `{"size":0}` {
		t.Fatalf("editstat: status %d body %q, want size 0", code, body)
	}
	if code := esEnd(t, srv, "/level.dat", id, false); code != http.StatusNoContent {
		t.Fatalf("abort: status %d", code)
	}
}

func TestEditSessionKeepMissingFileStartsEmpty(t *testing.T) {
	srv, root := saServer(t)
	id := esOpen(t, srv, "/new.txt", "keep", "true")
	code, body := saDo(t, http.MethodGet, saURL(srv, "/files/editstat", "path", "/new.txt", "id", id), nil)
	if code != http.StatusOK || strings.TrimSpace(string(body)) != `{"size":0}` {
		t.Fatalf("editstat: status %d body %q, want size 0", code, body)
	}
	if code := esEnd(t, srv, "/new.txt", id, true); code != http.StatusNoContent {
		t.Fatalf("commit: status %d", code)
	}
	if fi, err := os.Stat(filepath.Join(root, "new.txt")); err != nil || fi.Size() != 0 {
		t.Fatalf("committed missing file: %v, %v", fi, err)
	}
}

func TestEditSessionExclRefusesExisting(t *testing.T) {
	srv, root := saServer(t)
	p := filepath.Join(root, "level.dat")
	saWrite(t, p, []byte("keep me"), 0o644)
	code, _ := saDo(t, http.MethodPost, saURL(srv, "/files/editopen", "path", "/level.dat", "excl", "true"), nil)
	if code != http.StatusConflict {
		t.Fatalf("excl on existing file: status %d, want 409", code)
	}
	if got, _ := os.ReadFile(p); string(got) != "keep me" {
		t.Fatalf("refused open changed the file: %q", got)
	}
}

func TestEditSessionExclRefusesFileCreatedAfterOpen(t *testing.T) {
	srv, root := saServer(t)
	p := filepath.Join(root, "new.txt")
	id := esOpen(t, srv, "/new.txt", "excl", "true")
	// Another writer creates the file while the session is open: the commit
	// must refuse rather than replace it.
	saWrite(t, p, []byte("other"), 0o644)
	if code := esWrite(t, srv, "/new.txt", id, "0", []byte("mine")); code != http.StatusNoContent {
		t.Fatalf("write: status %d", code)
	}
	if code := esEnd(t, srv, "/new.txt", id, true); code != http.StatusConflict {
		t.Fatalf("commit over a file created later: status %d, want 409", code)
	}
	if got, _ := os.ReadFile(p); string(got) != "other" {
		t.Fatalf("refused commit replaced the file: %q", got)
	}
	if left := esTempFiles(t, root); len(left) != 0 {
		t.Fatalf("temp files left after refused commit: %v", left)
	}
}

func TestEditSessionExclCreatesMissingFile(t *testing.T) {
	srv, root := saServer(t)
	id := esOpen(t, srv, "/new.txt", "excl", "true")
	if code := esWrite(t, srv, "/new.txt", id, "0", []byte("fresh")); code != http.StatusNoContent {
		t.Fatalf("write: status %d", code)
	}
	if code := esEnd(t, srv, "/new.txt", id, true); code != http.StatusNoContent {
		t.Fatalf("commit: status %d, want 204", code)
	}
	if got, _ := os.ReadFile(filepath.Join(root, "new.txt")); string(got) != "fresh" {
		t.Fatalf("content %q, want fresh", got)
	}
}

func TestEditSessionAbortLeavesFileUntouched(t *testing.T) {
	srv, root := saServer(t)
	p := filepath.Join(root, "level.dat")
	saWrite(t, p, []byte("original"), 0o644)
	id := esOpen(t, srv, "/level.dat")
	if code := esWrite(t, srv, "/level.dat", id, "0", []byte("changed!!")); code != http.StatusNoContent {
		t.Fatalf("write: status %d", code)
	}
	if code := esEnd(t, srv, "/level.dat", id, false); code != http.StatusNoContent {
		t.Fatalf("abort: status %d, want 204", code)
	}
	if got, _ := os.ReadFile(p); string(got) != "original" {
		t.Fatalf("abort changed the file: %q", got)
	}
	if left := esTempFiles(t, root); len(left) != 0 {
		t.Fatalf("abort left temp files: %v", left)
	}
	if code, _ := esRead(t, srv, "/level.dat", id, "0", "8"); code != http.StatusNotFound {
		t.Fatalf("read after abort: status %d, want 404", code)
	}
}

func TestEditSessionCommitRemovesTemp(t *testing.T) {
	srv, root := saServer(t)
	id := esOpen(t, srv, "/level.dat")
	if code := esWrite(t, srv, "/level.dat", id, "0", []byte("data")); code != http.StatusNoContent {
		t.Fatalf("write: status %d", code)
	}
	if code := esEnd(t, srv, "/level.dat", id, true); code != http.StatusNoContent {
		t.Fatalf("commit: status %d", code)
	}
	if left := esTempFiles(t, root); len(left) != 0 {
		t.Fatalf("commit left temp files: %v", left)
	}
	// The session is gone once committed.
	if code := esEnd(t, srv, "/level.dat", id, true); code != http.StatusNotFound {
		t.Fatalf("second commit: status %d, want 404", code)
	}
}

func TestEditSessionWrongIDOrPathIs404(t *testing.T) {
	srv, root := saServer(t)
	id := esOpen(t, srv, "/a.txt")
	if code := esWrite(t, srv, "/a.txt", "nope", "0", []byte("x")); code != http.StatusNotFound {
		t.Fatalf("unknown id: status %d, want 404", code)
	}
	if code := esWrite(t, srv, "/b.txt", id, "0", []byte("x")); code != http.StatusNotFound {
		t.Fatalf("other path: status %d, want 404", code)
	}
	if code, _ := esRead(t, srv, "/b.txt", id, "0", "1"); code != http.StatusNotFound {
		t.Fatalf("read other path: status %d, want 404", code)
	}
	if code := esEnd(t, srv, "/b.txt", id, false); code != http.StatusNotFound {
		t.Fatalf("abort other path: status %d, want 404", code)
	}
	// The wrong requests did not end the session.
	if code := esWrite(t, srv, "/a.txt", id, "0", []byte("ok")); code != http.StatusNoContent {
		t.Fatalf("right path after wrong ones: status %d, want 204", code)
	}
	if code := esEnd(t, srv, "/a.txt", id, false); code != http.StatusNoContent {
		t.Fatalf("abort: status %d", code)
	}
	if _, err := os.Stat(filepath.Join(root, "a.txt")); !os.IsNotExist(err) {
		t.Fatalf("aborted session created the file: %v", err)
	}
}

func TestEditSessionTruncateAndSync(t *testing.T) {
	srv, root := saServer(t)
	id := esOpen(t, srv, "/level.dat")
	if code := esWrite(t, srv, "/level.dat", id, "0", []byte("hello world")); code != http.StatusNoContent {
		t.Fatalf("write: status %d", code)
	}
	if code, _ := saDo(t, http.MethodPost, saURL(srv, "/files/edittruncate", "path", "/level.dat", "id", id, "size", "5"), nil); code != http.StatusNoContent {
		t.Fatalf("truncate: status %d, want 204", code)
	}
	code, body := saDo(t, http.MethodGet, saURL(srv, "/files/editstat", "path", "/level.dat", "id", id), nil)
	if code != http.StatusOK || strings.TrimSpace(string(body)) != `{"size":5}` {
		t.Fatalf("editstat after truncate: status %d body %q", code, body)
	}
	if code, _ := saDo(t, http.MethodPost, saURL(srv, "/files/editsync", "path", "/level.dat", "id", id), nil); code != http.StatusNoContent {
		t.Fatalf("sync: status %d, want 204", code)
	}
	if code := esEnd(t, srv, "/level.dat", id, true); code != http.StatusNoContent {
		t.Fatalf("commit: status %d", code)
	}
	if got, _ := os.ReadFile(filepath.Join(root, "level.dat")); string(got) != "hello" {
		t.Fatalf("content %q, want hello", got)
	}
}

func TestEditTruncateLimitsSize(t *testing.T) {
	srv, _ := saServer(t, WithMaxUploadBytes(16))
	id := esOpen(t, srv, "/level.dat")
	if code, _ := saDo(t, http.MethodPost, saURL(srv, "/files/edittruncate", "path", "/level.dat", "id", id, "size", "17"), nil); code != http.StatusRequestEntityTooLarge {
		t.Fatalf("size 17: status %d, want 413", code)
	}
	if code, _ := saDo(t, http.MethodPost, saURL(srv, "/files/edittruncate", "path", "/level.dat", "id", id, "size", "-1"), nil); code != http.StatusBadRequest {
		t.Fatalf("size -1: status %d, want 400", code)
	}
	if code := esEnd(t, srv, "/level.dat", id, false); code != http.StatusNoContent {
		t.Fatalf("abort: status %d", code)
	}
}

func TestEditReadPastEndIsEmpty(t *testing.T) {
	srv, _ := saServer(t)
	id := esOpen(t, srv, "/level.dat")
	if code := esWrite(t, srv, "/level.dat", id, "0", []byte("abc")); code != http.StatusNoContent {
		t.Fatalf("write: status %d", code)
	}
	code, got := esRead(t, srv, "/level.dat", id, "100", "10")
	if code != http.StatusOK || len(got) != 0 {
		t.Fatalf("read past end: status %d body %q, want 200 and empty", code, got)
	}
	code, got = esRead(t, srv, "/level.dat", id, "1", "10")
	if code != http.StatusOK || string(got) != "bc" {
		t.Fatalf("read across end: status %d body %q, want bc", code, got)
	}
	if code := esEnd(t, srv, "/level.dat", id, false); code != http.StatusNoContent {
		t.Fatalf("abort: status %d", code)
	}
}

func TestEditReadLengthIsCapped(t *testing.T) {
	srv, _ := saServer(t)
	id := esOpen(t, srv, "/level.dat")
	data := bytes.Repeat([]byte("a"), maxEditRead+10)
	if code := esWrite(t, srv, "/level.dat", id, "0", data); code != http.StatusNoContent {
		t.Fatalf("write: status %d", code)
	}
	code, got := esRead(t, srv, "/level.dat", id, "0", strconv.Itoa(maxEditRead+10))
	if code != http.StatusOK || len(got) != maxEditRead {
		t.Fatalf("read: status %d, %d bytes; want 200 and %d bytes", code, len(got), maxEditRead)
	}
	if code := esEnd(t, srv, "/level.dat", id, false); code != http.StatusNoContent {
		t.Fatalf("abort: status %d", code)
	}
}

func TestEditSessionLimitIs503(t *testing.T) {
	// Fill the table directly: opening one more session must be refused
	// before any temporary file is created.
	root := resolvedTempDir(t)
	h := &handler{root: root, maxUploadBytes: DefaultMaxUploadBytes}
	h.edits.byID = make(map[string]*editSession, maxEditSessions)
	for i := range maxEditSessions {
		h.edits.byID[strconv.Itoa(i)] = &editSession{}
	}
	rr := serve(t, h.editOpen, http.MethodPost, "/files/editopen?path=/level.dat", nil)
	if rr.Code != http.StatusServiceUnavailable {
		t.Fatalf("status %d, want 503", rr.Code)
	}
	if len(h.edits.byID) != maxEditSessions {
		t.Fatalf("table size %d, want %d", len(h.edits.byID), maxEditSessions)
	}
	if left := esTempFiles(t, root); len(left) != 0 {
		t.Fatalf("refused open created temp files: %v", left)
	}
}

// The data root is a folder, so no edit route takes it as a file.
func TestEditRoutesRefuseRootAsConflict(t *testing.T) {
	srv, _ := saServer(t)
	for _, c := range []struct{ method, route string }{
		{http.MethodPost, "/files/editopen"},
		{http.MethodGet, "/files/editread"},
		{http.MethodGet, "/files/editstat"},
		{http.MethodPut, "/files/editwrite"},
		{http.MethodPost, "/files/editcommit"},
		{http.MethodDelete, "/files/editabort"},
	} {
		code, body := saDo(t, c.method, saURL(srv, c.route, "path", "/", "id", "x", "offset", "0", "length", "1"), nil)
		if code != http.StatusConflict || !strings.Contains(string(body), "is a directory") {
			t.Errorf("%s %s on the root: status %d body %q, want 409 is a directory", c.method, c.route, code, body)
		}
	}
}

func TestEditSessionRefusesReservedNames(t *testing.T) {
	srv, root := saServer(t)
	for _, p := range []string{"/.gameplane-x", "/.edit-1", "/sub/.upload-2"} {
		code, _ := saDo(t, http.MethodPost, saURL(srv, "/files/editopen", "path", p), nil)
		if code != http.StatusBadRequest {
			t.Errorf("editopen %s: status %d, want 400", p, code)
		}
	}
	if left := esTempFiles(t, root); len(left) != 0 {
		t.Fatalf("temp files left: %v", left)
	}
}

func TestEditSessionAllowsPlainDotfile(t *testing.T) {
	srv, root := saServer(t)
	id := esOpen(t, srv, "/.env")
	if code := esWrite(t, srv, "/.env", id, "0", []byte("KEY=1")); code != http.StatusNoContent {
		t.Fatalf("editwrite status %d, want 204", code)
	}
	if code := esEnd(t, srv, "/.env", id, true); code != http.StatusNoContent {
		t.Fatalf("editcommit status %d, want 204", code)
	}
	got, err := os.ReadFile(filepath.Join(root, ".env"))
	if err != nil || string(got) != "KEY=1" {
		t.Fatalf("committed dotfile %q err=%v", got, err)
	}
}

// An edit session that keeps the current content copies the whole file, so it
// reserves that space first under the upload free-space rule: a file larger
// than the free space minus the headroom is 507 and leaves no temp file.
func TestEditOpenKeepReservesFreeSpace(t *testing.T) {
	root := resolvedTempDir(t)
	h := &handler{root: root, maxUploadBytes: DefaultMaxUploadBytes}
	p := filepath.Join(root, "big.dat")
	saWrite(t, p, bytes.Repeat([]byte("x"), 100), 0o644)

	h.freeBytes = func(int) (uint64, error) { return streamHeadroomBytes + 99, nil }
	rr := serve(t, h.editOpen, http.MethodPost, "/files/editopen?path=/big.dat&keep=true", nil)
	if rr.Code != http.StatusInsufficientStorage {
		t.Fatalf("editopen keep over the free space: status %d body %q, want 507", rr.Code, rr.Body.String())
	}
	if tmp := esTempFiles(t, root); len(tmp) != 0 {
		t.Fatalf("temp files left after the refusal: %v", tmp)
	}
	if got, err := os.ReadFile(p); err != nil || len(got) != 100 {
		t.Fatalf("file changed by the refused open: %d bytes err=%v", len(got), err)
	}
	if h.reserved != 0 {
		t.Fatalf("reserved %d bytes after the refusal, want 0", h.reserved)
	}

	// Without keep nothing is copied, so nothing is reserved.
	rr = serve(t, h.editOpen, http.MethodPost, "/files/editopen?path=/big.dat", nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("editopen without keep: status %d body %q, want 200", rr.Code, rr.Body.String())
	}
	var out struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &out); err != nil || out.ID == "" {
		t.Fatalf("editopen answer %q: %v", rr.Body.String(), err)
	}
	if end := serve(t, h.editEnd(false), http.MethodDelete, "/files/editabort?path=/big.dat&id="+out.ID, nil); end.Code != http.StatusNoContent {
		t.Fatalf("editabort: status %d body %q, want 204", end.Code, end.Body.String())
	}

	// With exactly enough room the open succeeds.
	h.freeBytes = func(int) (uint64, error) { return streamHeadroomBytes + 100, nil }
	rr = serve(t, h.editOpen, http.MethodPost, "/files/editopen?path=/big.dat&keep=true", nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("editopen keep with room: status %d body %q, want 200", rr.Code, rr.Body.String())
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &out); err != nil || out.ID == "" {
		t.Fatalf("editopen answer %q: %v", rr.Body.String(), err)
	}
	if end := serve(t, h.editEnd(false), http.MethodDelete, "/files/editabort?path=/big.dat&id="+out.ID, nil); end.Code != http.StatusNoContent {
		t.Fatalf("editabort: status %d body %q, want 204", end.Code, end.Body.String())
	}
}
