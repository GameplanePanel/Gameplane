package files

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A known-length upload must leave the 64 MiB headroom floor free, like a
// chunked one (F11): 10 bytes do not fit with only 5 above the floor, and fit
// with 10.
func TestStream_KnownLengthKeepsHeadroomFloor(t *testing.T) {
	h, root, _ := raceHandler(t)
	h.maxUploadBytes = DefaultMaxUploadBytes
	h.freeBytes = func(int) (uint64, error) { return streamHeadroomBytes + 5, nil }
	resp := streamTo(t, h, "/files/stream?path=/a.txt", strings.NewReader("0123456789"))
	if resp.Code != http.StatusInsufficientStorage {
		t.Fatalf("status=%d, want 507 below the floor", resp.Code)
	}
	if _, err := os.Lstat(filepath.Join(root, "a.txt")); !os.IsNotExist(err) {
		t.Fatalf("file created despite refusal: err=%v", err)
	}
	h.freeBytes = func(int) (uint64, error) { return streamHeadroomBytes + 10, nil }
	resp = streamTo(t, h, "/files/stream?path=/a.txt", strings.NewReader("0123456789"))
	if resp.Code != http.StatusNoContent {
		t.Fatalf("status=%d, want 204 when the floor stays free", resp.Code)
	}
	assertNoStreamTemp(t, root)
}

// A chunked upload holds a reservation for its current 8 MiB chunk, so a second
// chunked upload cannot count the same free space (F11). With room above the
// floor for one chunk, the second is refused while the first is open.
func TestStream_ChunkedUploadsReserveTheirChunk(t *testing.T) {
	h, root, _ := raceHandler(t)
	h.maxUploadBytes = DefaultMaxUploadBytes
	h.freeBytes = func(int) (uint64, error) { return streamHeadroomBytes + streamRecheckBytes + 100, nil }

	pr, pw := io.Pipe()
	started := make(chan struct{})
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPut,
		"/files/stream?path=/a.txt", &startSignal{r: io.MultiReader(pr), started: started})
	firstRR := httptest.NewRecorder()
	done := make(chan struct{})
	go func() {
		defer close(done)
		h.stream(firstRR, req)
	}()
	<-started
	waitReserved(t, h, streamRecheckBytes)

	second := streamTo(t, h, "/files/stream?path=/b.txt", io.MultiReader(strings.NewReader("x")))
	if second.Code != http.StatusInsufficientStorage {
		t.Fatalf("second status=%d, want 507 while the first holds its chunk", second.Code)
	}
	if _, err := pw.Write([]byte("abc")); err != nil {
		t.Fatalf("write first body: %v", err)
	}
	if err := pw.Close(); err != nil {
		t.Fatalf("close first body: %v", err)
	}
	<-done
	if firstRR.Code != http.StatusNoContent {
		t.Fatalf("first status=%d, want 204", firstRR.Code)
	}
	if got, _ := os.ReadFile(filepath.Join(root, "a.txt")); string(got) != "abc" {
		t.Fatalf("a.txt = %q, want abc", got)
	}
	if _, err := os.Lstat(filepath.Join(root, "b.txt")); !os.IsNotExist(err) {
		t.Fatalf("refused upload left a file: err=%v", err)
	}
	waitReserved(t, h, 0)
	assertNoStreamTemp(t, root)
}

// A refused renewal leaves the reservation holding nothing, so a failed chunk
// claim does not keep space from other uploads.
func TestReservation_RenewRefusalHoldsNothing(t *testing.T) {
	h := &handler{freeBytes: func(int) (uint64, error) { return streamHeadroomBytes + 10, nil }}
	res, err := h.reserve(-1, 5)
	if err != nil {
		t.Fatalf("reserve: %v", err)
	}
	if err := res.renew(-1, 11); !errors.Is(err, errNoSpace) {
		t.Fatalf("renew error = %v, want errNoSpace", err)
	}
	if res.left != 0 || h.reserved != 0 {
		t.Fatalf("left=%d reserved=%d after a refused renewal, want 0 and 0", res.left, h.reserved)
	}
	if err := res.renew(-1, 10); err != nil {
		t.Fatalf("renew within the free space: %v", err)
	}
	if h.reserved != 10 {
		t.Fatalf("reserved = %d, want 10", h.reserved)
	}
	res.release()
	if h.reserved != 0 {
		t.Fatalf("reserved = %d after release, want 0", h.reserved)
	}
}

// spaceGuard never passes on bytes past the chunk its reservation covers: a
// read that would cross the boundary is cut at it, and the next read claims the
// next chunk first.
func TestSpaceGuard_StopsReadAtChunkEnd(t *testing.T) {
	h := &handler{freeBytes: func(int) (uint64, error) { return streamHeadroomBytes + 2*streamRecheckBytes, nil }}
	res, err := h.reserve(-1, 5)
	if err != nil {
		t.Fatalf("reserve: %v", err)
	}
	defer res.release()
	g := &spaceGuard{res: res, dirFD: -1, r: strings.NewReader(strings.Repeat("x", 20)), next: 5}
	n, err := g.Read(make([]byte, 8))
	if err != nil || n != 5 {
		t.Fatalf("first read = %d, %v; want 5 bytes, cut at the chunk end", n, err)
	}
	// At the boundary the guard reads one byte ahead, renews, and passes it on.
	if n, err := g.Read(make([]byte, 8)); err != nil || n != 1 {
		t.Fatalf("second read = %d, %v; want the 1 byte read ahead after renewing", n, err)
	}
	if h.reserved != streamRecheckBytes {
		t.Fatalf("reserved = %d, want one chunk (%d) after the renewal", h.reserved, streamRecheckBytes)
	}
	if n, err := g.Read(make([]byte, 8)); err != nil || n != 8 {
		t.Fatalf("third read = %d, %v; want 8 bytes inside the new chunk", n, err)
	}
	if n, err := g.Read(nil); err != nil || n != 0 {
		t.Fatalf("empty read = %d, %v; want 0, nil", n, err)
	}
}

// A chunked body that ends exactly at a chunk boundary commits without a claim
// for a chunk it never sends. The volume has room above the floor for the first
// 8 MiB only: once they are written, every later statfs reports just the floor
// free, so a renewal would be refused.
func TestStream_ChunkedBodyEndingAtChunkBoundaryCommits(t *testing.T) {
	h, root, _ := raceHandler(t)
	calls := 0
	h.freeBytes = func(int) (uint64, error) {
		calls++
		if calls == 1 {
			return streamHeadroomBytes + streamRecheckBytes, nil
		}
		return streamHeadroomBytes, nil
	}
	// bytes.Reader returns its last bytes and io.EOF in separate reads.
	body := io.MultiReader(bytes.NewReader(make([]byte, streamRecheckBytes)))
	if err := h.storeStream([]string{"exact.bin"}, 0, -1, body); err != nil {
		t.Fatalf("storeStream: %v", err)
	}
	fi, err := os.Stat(filepath.Join(root, "exact.bin"))
	if err != nil || fi.Size() != streamRecheckBytes {
		t.Fatalf("exact.bin = %v, %v; want %d bytes committed", fi, err, streamRecheckBytes)
	}
	if calls != 1 {
		t.Fatalf("statfs calls = %d, want 1 (no renewal at the end of the body)", calls)
	}
	assertNoStreamTemp(t, root)
}
