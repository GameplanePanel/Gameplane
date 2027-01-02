// battleye.go implements the BattlEye RCon protocol (v2) used by DayZ,
// Arma, and other BattlEye-protected servers.
//
// Protocol reference: https://www.battleye.com/downloads/BERConProtocol.txt
//
// Wire format (UDP — the game server's own UDP port, default RCon port
// 2305, configured separately via RConPort in beserver_x64.cfg):
//
//	'B'(0x42) | 'E'(0x45) | 4-byte CRC32 (little-endian) | 0xFF | type | payload...
//
// Per the spec, the CRC32 covers "the subsequent bytes" — everything from
// the 0xFF terminator onward (0xFF + type + payload), NOT the whole packet
// and NOT just the payload. Standard IEEE polynomial
// (hash/crc32.ChecksumIEEE, same table Go uses for crc32.IEEE).
//
// Packet types:
//
//   - 0x00 login: payload is the plaintext password (no sequence byte).
//     Reply: 0x00 + (0x01 accepted | 0x00 rejected). No reply at all means
//     RCon isn't enabled on the server.
//
//   - 0x01 command: payload is a 1-byte sequence number (starts at 0,
//     wraps 0xFF -> 0x00) then the ASCII command. The reply echoes the
//     type and sequence, then either nothing, the response text, or — when
//     the response doesn't fit in one packet — a fragmentation header
//     (0x00 + total-packet-count + 0-based packet-index) followed by that
//     page's chunk of the response. Pages can arrive out of order and are
//     reassembled by index, never by arrival order.
//
//   - 0x02 server message: the server pushes async console lines (chat,
//     connects, kills) unprompted, each carrying its own sequence number.
//     The client MUST ack each one (0x02 + that sequence byte) — BE
//     retries an unacked message for ~10 seconds (5 attempts) and then
//     drops the client from its authenticated list.
//
// Keepalive: BE also drops a client that sends no command packets for more
// than 45 seconds. An empty command packet (0x01 + sequence, no command
// text) counts, so this client ticks one from a background goroutine on a
// fixed ~30s timer, unconditionally — the ticker is never reset by Exec,
// so a keepalive can fire shortly after a real command too. Harmless on
// the wire; BE only cares that the 45s silence window is never exceeded.
//
// # Architecture
//
// UDP has no delivery guarantees and no built-in request/response
// correlation, so — unlike the TCP-based clients in this package — a
// single background goroutine owns all reads off the socket: it
// classifies every inbound packet by type, immediately acks server
// messages, reassembles (possibly out-of-order) fragmented command
// replies, and routes completed replies to whichever Exec call is
// waiting on that sequence number via a channel. Exec itself only writes
// the request and blocks on that channel with a deadline.
//
// Because a single dropped request or reply is indistinguishable from
// server silence, Exec retransmits the exact same command packet (same
// sequence number, so a merely-delayed original reply still satisfies
// the same waiter) once after a short ack window before giving up.

package rcon

import (
	"fmt"
	"net"
	"sync"
	"time"
)

const (
	beTypeLogin   byte = 0x00
	beTypeCommand byte = 0x01
	beTypeMessage byte = 0x02

	beLoginOK byte = 0x01

	defaultBattlEyePort = 2305

	// defaultBattlEyeDialTimeout bounds resolving the address and waiting
	// for the login reply. UDP "dialing" itself never blocks (there's no
	// handshake), so in practice this only bounds the login round trip.
	defaultBattlEyeDialTimeout = 5 * time.Second

	// defaultBattlEyeAckTimeout bounds the first wait for a command
	// reply before Exec retransmits once (see the package doc comment).
	defaultBattlEyeAckTimeout = 2 * time.Second

	// defaultBattlEyeExecDeadline bounds the WHOLE command exchange,
	// including the retransmit. Must be comfortably larger than
	// defaultBattlEyeAckTimeout or the post-retransmit wait collapses to
	// nothing.
	defaultBattlEyeExecDeadline = 10 * time.Second

	// defaultBattlEyeKeepalive ticks an empty command packet well inside
	// the spec's 45-second drop window.
	defaultBattlEyeKeepalive = 30 * time.Second

	// defaultBattlEyeAuthFailureCooldown bounds how long ensureLocked
	// refuses to re-dial after an explicit 0x00 login rejection. Mirrors
	// websocket.go's defaultWebSocketAuthFailureCooldown — same value,
	// same rationale (see ensureLocked).
	defaultBattlEyeAuthFailureCooldown = 15 * time.Second

	// beReadBufSize bounds one UDP read. BE payloads are small ASCII
	// text, but a datagram can legally be up to ~65KB.
	beReadBufSize = 65535
)

// battlEyeLoginResult is delivered to ensureLocked once the login reply
// arrives, or once the connection fails before it does.
type battlEyeLoginResult struct {
	ok  bool
	err error
}

// BattlEye is a lazy, auto-reconnecting client for the BattlEye RCon
// protocol (DayZ, Arma). It's safe for use from multiple goroutines;
// Exec calls are serialized on a single UDP socket via mu, mirroring the
// other clients in this package.
type BattlEye struct {
	addr   string
	passFn PassFn

	// dialTimeout/ackTimeout/execDeadline/keepaliveInterval are struct
	// fields (not package consts) so tests can shrink them — mirrors
	// telnet.go's connectTimeout/responseDeadline and websocket.go's
	// dialTimeout/execDeadline.
	dialTimeout       time.Duration
	ackTimeout        time.Duration
	execDeadline      time.Duration
	keepaliveInterval time.Duration

	// authFailureCooldown/lastAuthFailure implement the same auth-failure
	// backoff as websocket.go's identically-named fields: without it, a
	// GameServer configured with a wrong RCon password would have every
	// poller tick (heartbeat, players, ...) open a new UDP socket and
	// resend the same known-bad password forever. Both are only touched
	// from ensureLocked and the auth-reject branch of the login-reply
	// handling in ensureLocked, which always run with mu held — so, like
	// conn, they're guarded by mu rather than ioMu.
	authFailureCooldown time.Duration
	lastAuthFailure     time.Time

	// mu serializes Exec/ensureLocked/Close — the same "one operation at
	// a time" contract every client in this package makes. It is held
	// for the full duration of an Exec call, including the blocking wait
	// for a reply.
	mu   sync.Mutex
	conn *net.UDPConn

	// ioMu guards seq/waiters/partial/loginCh — the state the background
	// readLoop and keepaliveLoop goroutines touch concurrently with a
	// caller that's blocked inside Exec/ensureLocked holding mu. It is
	// deliberately a SEPARATE lock from mu: mu is held across a blocking
	// channel receive, and if readLoop needed mu too to deliver into that
	// channel, the two would deadlock (the reader waiting on a lock the
	// writer won't release until the reader delivers).
	ioMu    sync.Mutex
	seq     byte
	waiters map[byte]chan battlEyeReply
	partial map[byte]*battlEyeFragments
	loginCh chan battlEyeLoginResult

	stopKeepalive chan struct{}
	keepaliveDone chan struct{}
	readDone      chan struct{}
}

// NewBattlEye builds a BattlEye RCon client. The UDP socket is opened and
// logged in lazily on the first Exec.
func NewBattlEye(host string, port int, pass PassFn) *BattlEye {
	if port == 0 {
		port = defaultBattlEyePort
	}
	return &BattlEye{
		addr:                net.JoinHostPort(host, fmt.Sprint(port)),
		passFn:              pass,
		dialTimeout:         defaultBattlEyeDialTimeout,
		ackTimeout:          defaultBattlEyeAckTimeout,
		execDeadline:        defaultBattlEyeExecDeadline,
		keepaliveInterval:   defaultBattlEyeKeepalive,
		authFailureCooldown: defaultBattlEyeAuthFailureCooldown,
	}
}

// Exec sends one command and returns the (possibly reassembled) reply.
func (c *BattlEye) Exec(cmd string) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if err := c.ensureLocked(); err != nil {
		return "", err
	}

	conn := c.conn
	seq := c.nextSeq()
	ch := make(chan battlEyeReply, 1)
	c.ioMu.Lock()
	c.waiters[seq] = ch
	c.ioMu.Unlock()
	defer func() {
		c.ioMu.Lock()
		delete(c.waiters, seq)
		delete(c.partial, seq)
		c.ioMu.Unlock()
	}()

	pkt := buildCommandPacket(seq, cmd)
	if _, err := conn.Write(pkt); err != nil {
		_ = c.dropLocked()
		return "", fmt.Errorf("battleye rcon exec %q: %w", cmd, err)
	}

	ackTimeout := c.ackTimeout
	if ackTimeout <= 0 {
		ackTimeout = defaultBattlEyeAckTimeout
	}
	execDeadline := c.execDeadline
	if execDeadline <= 0 {
		execDeadline = defaultBattlEyeExecDeadline
	}

	select {
	case r := <-ch:
		if r.err != nil {
			// r.err only ever comes from failAll, which only ever runs
			// from readLoop right before it returns because conn.Read
			// failed — so this socket has no reader left. Drop it now
			// rather than leaving c.conn set: the next Exec would
			// otherwise write successfully into a socket nobody reads
			// from and stall for the full execDeadline before finally
			// redialing (see DEFECT 1 in the review that added this).
			_ = c.dropLocked()
			return "", fmt.Errorf("battleye rcon exec %q: %w", cmd, r.err)
		}
		return r.body, nil
	case <-time.After(ackTimeout):
		// UDP gives no delivery guarantee in either direction, so a
		// dropped request and a dropped reply both look like silence
		// from here. Retransmit the identical packet (same sequence
		// number) once: if the original reply was merely delayed rather
		// than lost, it still satisfies this same waiter when it shows
		// up (handleCommandReply delivers at most once per seq per
		// Exec call — see the non-blocking send there). We do not keep
		// retrying beyond this single retransmit; a server that's still
		// silent after that is treated as unreachable.
		if _, err := conn.Write(pkt); err != nil {
			_ = c.dropLocked()
			return "", fmt.Errorf("battleye rcon exec %q (retransmit): %w", cmd, err)
		}
		remaining := execDeadline - ackTimeout
		if remaining <= 0 {
			remaining = ackTimeout
		}
		select {
		case r := <-ch:
			if r.err != nil {
				// Same reasoning as the r.err branch above: failAll
				// firing means readLoop is gone and this conn is dead.
				_ = c.dropLocked()
				return "", fmt.Errorf("battleye rcon exec %q: %w", cmd, r.err)
			}
			return r.body, nil
		case <-time.After(remaining):
			// A command that never gets a reply even after a retransmit
			// suggests this UDP session is wedged (or the server died),
			// not just one lost packet. Drop the connection so the next
			// Exec re-logs-in from a clean state rather than piling more
			// unanswered commands onto a socket that may never recover.
			_ = c.dropLocked()
			return "", fmt.Errorf("battleye rcon exec %q: timed out waiting for reply", cmd)
		}
	}
}

// Close shuts down the underlying connection and background goroutines.
func (c *BattlEye) Close() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.dropLocked()
}

func (c *BattlEye) ensureLocked() error {
	if c.conn != nil {
		select {
		case <-c.readDone:
			// readLoop only ever exits (closing readDone) when conn.Read
			// failed, which means this socket has no reader left even
			// though c.conn is still set — e.g. the transport died while
			// idle, with no Exec in flight for failAll to notify (see
			// DEFECT 1 in the review). Tear it down so we redial below
			// instead of handing the caller a socket nobody reads from.
			_ = c.dropLocked()
		default:
			return nil
		}
	}

	// Back off after a recent explicit auth rejection instead of
	// re-dialing (and resending the same known-bad password) on every
	// call. Callers like the heartbeat and players pollers call Exec on
	// a fixed timer — mirrors websocket.go's identical guard for the
	// identical reason. The cooldown expires on its own so a corrected
	// password is picked back up without a process restart.
	if cooldown := c.authFailureCooldown; !c.lastAuthFailure.IsZero() && cooldown > 0 && time.Since(c.lastAuthFailure) < cooldown {
		return fmt.Errorf("battleye rcon: %w (cached, retrying dial after cooldown)", ErrAuth)
	}

	pw, err := c.passFn()
	if err != nil {
		return fmt.Errorf("battleye rcon: resolve password: %w", err)
	}

	raddr, err := net.ResolveUDPAddr("udp", c.addr)
	if err != nil {
		return fmt.Errorf("battleye rcon: resolve %s: %w", c.addr, err)
	}
	conn, err := net.DialUDP("udp", nil, raddr)
	if err != nil {
		return fmt.Errorf("battleye rcon: dial %s: %w", c.addr, err)
	}

	// Reset all per-connection state before anything can observe it
	// concurrently — readLoop/keepaliveLoop aren't started yet, so no
	// locking is needed for this part.
	c.conn = conn
	c.seq = 0
	c.waiters = make(map[byte]chan battlEyeReply)
	c.partial = make(map[byte]*battlEyeFragments)
	loginCh := make(chan battlEyeLoginResult, 1)
	c.loginCh = loginCh

	readDone := make(chan struct{})
	c.readDone = readDone
	go c.readLoop(conn, readDone)

	if _, err := conn.Write(buildPacket(beTypeLogin, []byte(pw))); err != nil {
		_ = c.dropLocked()
		return fmt.Errorf("battleye rcon: send login: %w", err)
	}

	dialTimeout := c.dialTimeout
	if dialTimeout <= 0 {
		dialTimeout = defaultBattlEyeDialTimeout
	}
	select {
	case res := <-loginCh:
		if res.err != nil {
			_ = c.dropLocked()
			return fmt.Errorf("battleye rcon: login: %w", res.err)
		}
		if !res.ok {
			_ = c.dropLocked()
			c.lastAuthFailure = time.Now()
			return fmt.Errorf("battleye rcon: %w", ErrAuth)
		}
	case <-time.After(dialTimeout):
		_ = c.dropLocked()
		return fmt.Errorf("battleye rcon: login timed out after %s (no reply — RCon may not be enabled on the server)", dialTimeout)
	}

	stop := make(chan struct{})
	done := make(chan struct{})
	c.stopKeepalive = stop
	c.keepaliveDone = done
	go c.keepaliveLoop(conn, stop, done)

	return nil
}

// dropLocked tears down the connection and background goroutines, if
// any are running. Safe to call when nothing is connected. Must be
// called with mu held.
func (c *BattlEye) dropLocked() error {
	if c.conn == nil {
		return nil
	}

	if c.stopKeepalive != nil {
		close(c.stopKeepalive)
		<-c.keepaliveDone
		c.stopKeepalive = nil
		c.keepaliveDone = nil
	}

	err := c.conn.Close()
	if c.readDone != nil {
		// conn.Close unblocks readLoop's pending Read; wait for it to
		// notice, fail out any waiters, and exit before we return, so a
		// caller that immediately calls ensureLocked again never races
		// the previous readLoop's cleanup.
		<-c.readDone
		c.readDone = nil
	}
	c.conn = nil
	return err
}

// nextSeq allocates the next 1-byte sequence number, wrapping 0xFF back
// to 0x00 (plain byte overflow). Called by Exec (holding mu) and by
// keepaliveLoop (holding neither mu nor, at call time, ioMu — hence the
// lock here).
func (c *BattlEye) nextSeq() byte {
	c.ioMu.Lock()
	s := c.seq
	c.seq++
	c.ioMu.Unlock()
	return s
}
