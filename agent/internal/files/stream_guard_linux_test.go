package files

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// errStatfsProbe is returned by the free-space seam once a probe fails.
var errStatfsProbe = errors.New("statfs probe failed")

// A free-space probe that fails during the copy of an unknown-length body
// aborts the upload with the probe's error, and no temp file or target remains.
// The first probe (the initial check) succeeds; the re-check after 8 MiB fails.
// Covers: stream_linux.go 214-215 (spaceGuard.Read returns the probe error).
func TestSpaceGuard_ProbeErrorMidCopyAbortsAndRemovesTemp(t *testing.T) {
	h, root, _ := raceHandler(t)
	calls := 0
	h.freeBytes = func(int) (uint64, error) {
		calls++
		if calls == 1 {
			return 1 << 30, nil
		}
		return 0, errStatfsProbe
	}
	body := io.MultiReader(bytes.NewReader(make([]byte, 9<<20)))
	err := h.storeStream([]string{"big.bin"}, 0, -1, body)
	if !errors.Is(err, errStatfsProbe) {
		t.Fatalf("error = %v, want the probe error", err)
	}
	if calls != 2 {
		t.Fatalf("probe calls = %d, want 2 (initial check, then the re-check past 8 MiB)", calls)
	}
	if _, err := os.Lstat(filepath.Join(root, "big.bin")); !os.IsNotExist(err) {
		t.Fatalf("file committed after a failed probe: err=%v", err)
	}
	assertNoStreamTemp(t, root)
}

// When the re-check after 8 MiB passes, the body continues and commits in full.
// The probe runs exactly twice: the initial check and that one re-check.
// Covers: stream_linux.go 219 (next re-check threshold is advanced after a pass).
func TestSpaceGuard_RecheckPassesAndBodyCommits(t *testing.T) {
	h, root, _ := raceHandler(t)
	calls := 0
	h.freeBytes = func(int) (uint64, error) {
		calls++
		return 1 << 30, nil
	}
	const size = 9 << 20
	body := io.MultiReader(bytes.NewReader(make([]byte, size)))
	if err := h.storeStream([]string{"big.bin"}, 0, -1, body); err != nil {
		t.Fatalf("storeStream: %v", err)
	}
	if calls != 2 {
		t.Fatalf("probe calls = %d, want 2 (initial check, then the re-check past 8 MiB)", calls)
	}
	fi, err := os.Stat(filepath.Join(root, "big.bin"))
	if err != nil {
		t.Fatalf("target missing after commit: %v", err)
	}
	if fi.Size() != size {
		t.Fatalf("size = %d, want %d", fi.Size(), size)
	}
	assertNoStreamTemp(t, root)
}

// A known-length body longer than its claim drains the reservation to zero
// rather than underflowing: consume is clamped to what the claim still holds.
// Covers: stream_linux.go 153-154 (consume clamps n to r.left).
func TestStoreStream_KnownBodyLongerThanClaimDrainsReservation(t *testing.T) {
	h, root, _ := raceHandler(t)
	h.freeBytes = func(int) (uint64, error) { return streamHeadroomBytes + 1<<20, nil }
	if err := h.storeStream([]string{"a.txt"}, 0, 4, strings.NewReader("0123456789")); err != nil {
		t.Fatalf("storeStream: %v", err)
	}
	h.reserveMu.Lock()
	reserved := h.reserved
	h.reserveMu.Unlock()
	if reserved != 0 {
		t.Fatalf("reserved = %d after the upload, want 0", reserved)
	}
	assertNoStreamTemp(t, root)
}

// Consuming past a claim takes only what the claim holds, so another upload's
// reservation is not touched. Covers: stream_linux.go 153-154 directly.
func TestReservation_ConsumeBeyondClaimLeavesOthersAlone(t *testing.T) {
	h := &handler{freeBytes: func(int) (uint64, error) { return streamHeadroomBytes + 100, nil }}
	other, err := h.reserve(-1, 3)
	if err != nil {
		t.Fatalf("reserve other: %v", err)
	}
	defer other.release()
	res, err := h.reserve(-1, 5)
	if err != nil {
		t.Fatalf("reserve: %v", err)
	}
	res.consume(10)
	if res.left != 0 {
		t.Fatalf("left = %d after consuming past the claim, want 0", res.left)
	}
	h.reserveMu.Lock()
	reserved := h.reserved
	h.reserveMu.Unlock()
	if reserved != 3 {
		t.Fatalf("reserved = %d, want 3 (the other upload's claim only)", reserved)
	}
	res.release()
	h.reserveMu.Lock()
	reserved = h.reserved
	h.reserveMu.Unlock()
	if reserved != 3 {
		t.Fatalf("reserved = %d after release of a drained claim, want 3", reserved)
	}
}

// availableBytes never goes below zero: when reservations meet or exceed the
// free space, nothing is available. Covers: stream_linux.go 194-195.
func TestAvailableBytes_ReservedAtOrAboveFreeIsZero(t *testing.T) {
	cases := []struct {
		name                 string
		free, reserved, want uint64
	}{
		{name: "reserved equals free", free: 10, reserved: 10, want: 0},
		{name: "reserved exceeds free", free: 10, reserved: 25, want: 0},
		{name: "reserved below free", free: 25, reserved: 10, want: 15},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := availableBytes(tc.free, tc.reserved); got != tc.want {
				t.Fatalf("availableBytes(%d, %d) = %d, want %d", tc.free, tc.reserved, got, tc.want)
			}
		})
	}
}

// When reservations already fill the volume above the headroom floor, a
// known-length claim is refused with errNoSpace and leaves no file behind.
// Covers: stream_linux.go availableBytes through reserve.
func TestReserve_RefusesWhenReservedFillsFree(t *testing.T) {
	h := &handler{freeBytes: func(int) (uint64, error) { return streamHeadroomBytes + 100, nil }}
	first, err := h.reserve(-1, 100)
	if err != nil {
		t.Fatalf("reserve first: %v", err)
	}
	defer first.release()
	if _, err := h.reserve(-1, 1); !errors.Is(err, errNoSpace) {
		t.Fatalf("reserve error = %v, want errNoSpace", err)
	}
}

// When reservations already fill the volume above the headroom floor, an
// unknown-length upload is refused before any byte is written. Covers:
// stream_linux.go availableBytes through reserve.
func TestStoreStream_UnknownLengthRefusedWhenReservedFillsFree(t *testing.T) {
	h, root, _ := raceHandler(t)
	h.freeBytes = func(int) (uint64, error) { return streamHeadroomBytes + 100, nil }
	held, err := h.reserve(-1, 100)
	if err != nil {
		t.Fatalf("reserve: %v", err)
	}
	defer held.release()
	err = h.storeStream([]string{"new.txt"}, 0, -1, strings.NewReader("x"))
	if !errors.Is(err, errNoSpace) {
		t.Fatalf("error = %v, want errNoSpace", err)
	}
	if _, err := os.Lstat(filepath.Join(root, "new.txt")); !os.IsNotExist(err) {
		t.Fatalf("file created despite refusal: err=%v", err)
	}
	assertNoStreamTemp(t, root)
}
