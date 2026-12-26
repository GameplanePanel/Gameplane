// Package probecli is the command-line shell shared by per-game probes that
// report through a joindepth verdict: it parses the standard flags, runs the
// probe once, prints the VERDICT line and exits with the matching code.
package probecli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"os"
	"strings"
	"time"

	a2s "github.com/GameplanePanel/gameplane/test/e2e/internal/protocol/a2sproto"
	"github.com/GameplanePanel/gameplane/test/e2e/internal/protocol/joindepth"
)

// unknownDepth is reported when the server was never reached.
const unknownDepth = joindepth.JoinDepth(-1)

// retryInterval is the pause between attempts.
const retryInterval = 3 * time.Second

// Func measures one server. It returns the depth it reached and evidence that
// came from the server. An error with a known depth means that the server
// answered but did not let the player in. It owns no retry loop: Main calls it until it
// succeeds or the deadline passes, because a server answers its first packets
// before it accepts players.
type Func func(ctx context.Context, addr string) (joindepth.JoinDepth, string, error)

// Main runs probe against -addr and never returns.
func Main(attempt time.Duration, probe Func) {
	log.SetFlags(log.Ltime)
	addr := flag.String("addr", "", "game server host:port (in-cluster Service DNS)")
	deadline := flag.Duration("deadline", 4*time.Minute, "overall deadline")
	expect := flag.String("expect-depth", "JOINED", "expected join depth: QUERY | PARTIAL | JOINED")
	expectFail := flag.Bool("expect-fail", false, "succeed only when -expect-depth is NOT reached")
	flag.Parse()

	want, err := joindepth.Parse(*expect)
	if err == nil && *addr == "" {
		err = errors.New("-addr is required")
	}
	if err != nil {
		fmt.Printf("VERDICT\tFAIL_INTERNAL_ERROR\tUNKNOWN\tbad flag: %v\n", err)
		os.Exit(1)
	}

	ctx, cancel := context.WithTimeout(context.Background(), *deadline)
	verdict := run(ctx, *addr, attempt, probe)
	cancel()

	line, err := verdict.Encode()
	if err != nil {
		fmt.Printf("VERDICT\tFAIL_INTERNAL_ERROR\tUNKNOWN\t%v\n", err)
		os.Exit(1)
	}
	fmt.Println(line)
	os.Exit(joindepth.ExitCodeFromVerdict(verdict, want, *expectFail))
}

// run calls probe until it succeeds or ctx ends, and returns the verdict.
func run(ctx context.Context, addr string, attempt time.Duration, probe Func) *joindepth.ProbeVerdict {
	verdict := &joindepth.ProbeVerdict{ReachedDepth: unknownDepth, Detail: "server never answered"}
	for {
		actx, cancel := context.WithTimeout(ctx, attempt)
		depth, evidence, err := probe(actx, addr)
		cancel()
		if err == nil {
			return &joindepth.ProbeVerdict{ReachedDepth: depth, Detail: evidence}
		}
		log.Printf("%s not ready yet: %v", addr, err)
		if depth != unknownDepth {
			// Keep the server's last answer: the last attempt may be cut short.
			verdict.ReachedDepth = depth
			verdict.Detail = "server answered, but: " + strings.Join(strings.Fields(err.Error()), " ")
		}
		select {
		case <-ctx.Done():
			if verdict.ReachedDepth == unknownDepth {
				verdict.Err = fmt.Errorf("timeout waiting for %s: %w", addr, err)
			}
			return verdict
		case <-time.After(retryInterval):
		}
	}
}

// QueryA2S is a Func that asks for A2S_INFO, Valve's Steam server query. An
// answer proves QUERY depth.
func QueryA2S(ctx context.Context, addr string) (joindepth.JoinDepth, string, error) {
	info, err := a2s.QueryInfo(ctx, addr)
	if err != nil {
		return unknownDepth, "", fmt.Errorf("a2s query: %w", err)
	}
	return joindepth.QUERY, fmt.Sprintf("A2S answer: server=%q map=%q players=%d/%d",
		info.Name, info.Map, info.Players, info.MaxPlayers), nil
}
