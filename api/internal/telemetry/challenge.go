package telemetry

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"

	"github.com/GameplanePanel/gameplane/telemetryschema"
)

// challengeReply is the body of the provider's GET /v1/challenge.
type challengeReply struct {
	Challenge string `json:"challenge"`
	Bits      int    `json:"bits"`
	ExpiresAt string `json:"expiresAt"`
}

// challengeURL is the endpoint with its last path segment replaced by
// v1/challenge: https://host/prefix/ingest becomes
// https://host/prefix/v1/challenge. A query or fragment is dropped.
func challengeURL(endpoint string) (string, error) {
	base, err := url.Parse(endpoint)
	if err != nil {
		return "", fmt.Errorf("telemetry challenge url: %w", err)
	}
	return base.ResolveReference(&url.URL{Path: "v1/challenge"}).String(), nil
}

// solveChallenge returns the proof-of-work header value for the next
// request, or "" when the destination does not offer challenges (FR-040).
// It fails, without any POST, when the challenge is harder than
// telemetryschema.MaxPoWBits or cannot be solved before it expires. Solving
// runs on the calling goroutine, which is the reporter's own.
func (r *Reporter) solveChallenge(ctx context.Context) (string, error) {
	ch, ok := r.fetchChallenge(ctx)
	if !ok {
		if err := ctx.Err(); err != nil {
			return "", fmt.Errorf("telemetry challenge: %w", err)
		}
		return "", nil
	}
	if ch.Bits < 0 || ch.Bits > telemetryschema.MaxPoWBits {
		return "", fmt.Errorf("telemetry pow: %w: %d bits, the cap is %d", errPoWDifficulty, ch.Bits, telemetryschema.MaxPoWBits)
	}
	left := challengeTTL
	if exp, perr := time.Parse(time.RFC3339, ch.ExpiresAt); perr == nil {
		left = exp.Sub(r.now())
	}
	budget := left - solveMargin
	if budget <= 0 {
		return "", errors.New("telemetry pow: challenge expires too soon to solve")
	}
	solveCtx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()
	nonce, err := telemetryschema.SolvePoW(solveCtx, ch.Challenge, ch.Bits)
	if err != nil {
		return "", fmt.Errorf("telemetry pow: %w", err)
	}
	return telemetryschema.FormatPoW(ch.Challenge, nonce), nil
}

// fetchChallenge asks the destination for a challenge. ok is false when it
// offers none: any answer other than a readable 200 means the provider does
// not require proof-of-work, and so does a request that fails (the POST that
// follows meets the same failure and reports it). The request is a plain GET
// without the Authorization header, with a 10-second timeout.
func (r *Reporter) fetchChallenge(ctx context.Context) (ch challengeReply, ok bool) {
	target, err := challengeURL(r.dest.URL)
	if err != nil {
		return ch, false
	}
	cctx, cancel := context.WithTimeout(ctx, challengeTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(cctx, http.MethodGet, target, nil)
	if err != nil {
		return ch, false
	}
	resp, err := r.httpClient().Do(req)
	if err != nil {
		return ch, false
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return ch, false
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxChallengeBody)).Decode(&ch); err != nil || ch.Challenge == "" {
		return challengeReply{}, false
	}
	return ch, true
}
