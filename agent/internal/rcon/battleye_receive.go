package rcon

import (
	"encoding/binary"
	"fmt"
	"hash/crc32"
	"net"
	"strings"
	"time"
)

// battlEyeReply is delivered to a waiting Exec call once its command's
// reply (single-packet or fully reassembled) has arrived, or once the
// connection has failed out from under it.
type battlEyeReply struct {
	body string
	err  error
}

// battlEyeFragments accumulates a multi-packet command reply, keyed by
// page index so pages landing out of order still reassemble correctly.
type battlEyeFragments struct {
	total  int
	chunks map[int]string
}

// readLoop owns every read off conn for the lifetime of one connection.
// It exits (and closes done) the moment Read fails, which happens when
// dropLocked closes conn.
func (c *BattlEye) readLoop(conn *net.UDPConn, done chan struct{}) {
	defer close(done)
	buf := make([]byte, beReadBufSize)
	for {
		n, err := conn.Read(buf)
		if err != nil {
			c.failAll(err)
			return
		}
		pkt := make([]byte, n)
		copy(pkt, buf[:n])
		c.handlePacket(conn, pkt)
	}
}

// handlePacket classifies one inbound packet and routes it. Malformed
// packets (bad magic, bad CRC, truncated) are dropped silently: BE
// speaks UDP with no authentication on the wire other than the login
// password, so tolerating garbage is the correct response to both
// corruption and to unrelated traffic that might land on this socket.
func (c *BattlEye) handlePacket(conn *net.UDPConn, pkt []byte) {
	kind, payload, err := parsePacket(pkt)
	if err != nil {
		return
	}

	switch kind {
	case beTypeLogin:
		c.ioMu.Lock()
		ch := c.loginCh
		c.loginCh = nil
		c.ioMu.Unlock()
		if ch == nil {
			return
		}
		ok := len(payload) > 0 && payload[0] == beLoginOK
		select {
		case ch <- battlEyeLoginResult{ok: ok}:
		default:
		}

	case beTypeMessage:
		if len(payload) == 0 {
			return
		}
		// Ack immediately, per the package doc comment: BE retries an
		// unacked server message for ~10s and then drops us.
		seq := payload[0]
		_, _ = conn.Write(buildPacket(beTypeMessage, []byte{seq}))

	case beTypeCommand:
		c.handleCommandReply(payload)
	}
}

// handleCommandReply parses a command reply's payload — seq, then either
// nothing/plain text, or a fragmentation header (0x00 + total + index)
// followed by one page of a multi-packet response — and, once the full
// response is available, delivers it to the waiting Exec call (if any;
// keepalive replies have no waiter and are silently discarded).
func (c *BattlEye) handleCommandReply(payload []byte) {
	if len(payload) == 0 {
		return
	}
	seq := payload[0]
	rest := payload[1:]

	// The fragmentation header only exists on multi-packet responses; a
	// single-packet reply's body is plain ASCII text, which never starts
	// with the 0x00 the header requires as its first byte. A header is
	// only trusted when total/idx are self-consistent (total >= 2 — a
	// "fragmented" reply of one page makes no sense — and idx < total);
	// anything else, including a plain body that happens to start with a
	// literal 0x00 byte, is treated as a plain non-fragmented body rather
	// than wedging Exec on an accumulator that can never complete (see
	// DEFECT 3 in the adversarial review that added this check).
	if len(rest) >= 3 && rest[0] == 0x00 {
		total := int(rest[1])
		idx := int(rest[2])
		if total >= 2 && idx < total {
			c.deliverFragment(seq, total, idx, string(rest[3:]))
			return
		}
	}

	body := string(rest)
	c.ioMu.Lock()
	ch := c.waiters[seq]
	c.ioMu.Unlock()
	if ch != nil {
		select {
		case ch <- battlEyeReply{body: body}:
		default:
		}
	}
}

// deliverFragment accumulates one page of a multi-packet command reply
// and, once every page 0..total-1 has arrived, delivers the reassembled
// body to the Exec call waiting on seq.
//
// Pages are only accumulated while a waiter is registered for seq.
// Otherwise — a keepalive's sequence, or a fragment that outlives its
// Exec call (e.g. after execDeadline already returned to the caller) —
// the packet is dropped instead of being left in c.partial, where
// nothing but the next failAll would ever clear it, letting it poison a
// later Exec call that reuses the same sequence number.
//
// If an arriving page's total disagrees with the in-progress
// accumulator's total, the accumulator is reset and restarts with this
// page. A mismatched total means this page belongs to a retransmit whose
// reply has a different page count than the original attempt's reply
// (e.g. the player list changed length between attempts); without this
// reset, pages from both attempts land in the same accumulator and a
// "complete" reassembly can silently splice a stale page from the first
// attempt onto the end of the second attempt's reply.
func (c *BattlEye) deliverFragment(seq byte, total, idx int, chunk string) {
	c.ioMu.Lock()
	if _, hasWaiter := c.waiters[seq]; !hasWaiter {
		c.ioMu.Unlock()
		return
	}

	frag := c.partial[seq]
	if frag == nil || frag.total != total {
		frag = &battlEyeFragments{total: total, chunks: make(map[int]string)}
		c.partial[seq] = frag
	}
	frag.chunks[idx] = chunk

	complete := len(frag.chunks) >= frag.total
	if complete {
		for i := 0; i < frag.total; i++ {
			if _, ok := frag.chunks[i]; !ok {
				complete = false
				break
			}
		}
	}
	var full string
	if complete {
		var b strings.Builder
		for i := 0; i < frag.total; i++ {
			b.WriteString(frag.chunks[i])
		}
		full = b.String()
		delete(c.partial, seq)
	}
	ch := c.waiters[seq]
	c.ioMu.Unlock()

	if !complete {
		return
	}
	if ch != nil {
		select {
		case ch <- battlEyeReply{body: full}:
		default:
		}
	}
}

// failAll delivers err to every in-flight waiter (login and command) so
// a dead connection surfaces immediately instead of making callers wait
// out their full deadlines. Called from readLoop when Read fails.
func (c *BattlEye) failAll(err error) {
	c.ioMu.Lock()
	defer c.ioMu.Unlock()

	if ch := c.loginCh; ch != nil {
		select {
		case ch <- battlEyeLoginResult{err: err}:
		default:
		}
		c.loginCh = nil
	}
	for seq, ch := range c.waiters {
		select {
		case ch <- battlEyeReply{err: err}:
		default:
		}
		delete(c.waiters, seq)
	}
	c.partial = make(map[byte]*battlEyeFragments)
}

// keepaliveLoop sends an empty command packet on a fixed interval so BE
// doesn't drop this client for exceeding the spec's 45-second silence
// window. It shares the connection's sequence counter with Exec (both go
// through nextSeq) so a keepalive can never collide with an in-flight
// command's sequence number. Any reply the server sends to a keepalive
// has no registered waiter and is discarded by handleCommandReply.
func (c *BattlEye) keepaliveLoop(conn *net.UDPConn, stop <-chan struct{}, done chan struct{}) {
	defer close(done)

	interval := c.keepaliveInterval
	if interval <= 0 {
		interval = defaultBattlEyeKeepalive
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case <-stop:
			return
		case <-ticker.C:
			seq := c.nextSeq()
			_, _ = conn.Write(buildCommandPacket(seq, ""))
		}
	}
}

// buildCommandPacket builds a type-0x01 packet: sequence byte followed
// by the (possibly empty, for a keepalive) ASCII command.
func buildCommandPacket(seq byte, cmd string) []byte {
	body := make([]byte, 0, 1+len(cmd))
	body = append(body, seq)
	body = append(body, cmd...)
	return buildPacket(beTypeCommand, body)
}

// buildPacket assembles one full BE packet: 'B' 'E' + little-endian
// CRC32 + 0xFF + type + payload. The CRC is computed over "the
// subsequent bytes" per the spec — 0xFF + type + payload — NOT the whole
// packet and NOT just payload. See the package doc comment; this byte
// range is pinned by TestBattlEyeCRCByteRange against a hand-computed,
// independently-derived expected value, not by round-tripping this
// function.
func buildPacket(kind byte, payload []byte) []byte {
	inner := make([]byte, 0, 2+len(payload))
	inner = append(inner, 0xFF, kind)
	inner = append(inner, payload...)

	crc := crc32.ChecksumIEEE(inner)

	pkt := make([]byte, 0, 6+len(inner))
	pkt = append(pkt, 'B', 'E')
	var crcBuf [4]byte
	binary.LittleEndian.PutUint32(crcBuf[:], crc)
	pkt = append(pkt, crcBuf[:]...)
	pkt = append(pkt, inner...)
	return pkt
}

// parsePacket validates and unwraps one inbound BE packet, returning its
// type and payload. Errors cover every way a packet can be malformed:
// too short to contain a header and type byte, wrong magic, a missing
// 0xFF terminator, or a CRC that doesn't match the bytes it's supposed
// to cover.
func parsePacket(pkt []byte) (kind byte, payload []byte, err error) {
	// 'B' 'E' + 4-byte CRC + 0xFF + type = 8 bytes minimum.
	const minLen = 8
	if len(pkt) < minLen {
		return 0, nil, fmt.Errorf("battleye rcon: short packet (%d bytes, need at least %d)", len(pkt), minLen)
	}
	if pkt[0] != 'B' || pkt[1] != 'E' {
		return 0, nil, fmt.Errorf("battleye rcon: bad magic %q", pkt[:2])
	}

	gotCRC := binary.LittleEndian.Uint32(pkt[2:6])
	inner := pkt[6:] // 0xFF + type + payload — the CRC's byte range per spec.

	if inner[0] != 0xFF {
		return 0, nil, fmt.Errorf("battleye rcon: missing 0xFF terminator (got 0x%02x)", inner[0])
	}
	if wantCRC := crc32.ChecksumIEEE(inner); gotCRC != wantCRC {
		return 0, nil, fmt.Errorf("battleye rcon: crc32 mismatch (got %08x, want %08x)", gotCRC, wantCRC)
	}

	kind = inner[1]
	payload = inner[2:]
	return kind, payload, nil
}
