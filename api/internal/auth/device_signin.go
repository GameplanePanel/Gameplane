package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/GameplanePanel/gameplane/api/internal/httperr"
	"github.com/GameplanePanel/gameplane/api/internal/messages"
)

const (
	// oidcDeviceCookie carries the device parameters of a single sign-on started by the app from
	// /auth/oidc/{provider}/start to the callback (the IdP redirect brings back only code and state).
	oidcDeviceCookie = "gameplane_oidc_device"

	// deviceSigninURL is the app's redirect target; the app registers the gameplane scheme.
	deviceSigninURL = "gameplane://signin"

	// signinCodeTTL is how long a single sign-on code can be exchanged.
	signinCodeTTL = 60 * time.Second

	signinCodeRandomBytes = 32
)

// DeviceExchangeLimiter caps POST /auth/device/exchange per client IP, like the login bucket.
var DeviceExchangeLimiter = namedBucket("device_exchange_ip", 5.0/60.0, 10)

var (
	// pkceChallengeRe is an unpadded base64url SHA-256 (43 characters), the S256 challenge.
	pkceChallengeRe = regexp.MustCompile(`^[A-Za-z0-9_-]{43}$`)
	// pkceVerifierRe is RFC 7636's code_verifier: 43 to 128 unreserved characters.
	pkceVerifierRe = regexp.MustCompile(`^[A-Za-z0-9._~-]{43,128}$`)
)

// errSigninCode is returned for a code that is unknown, expired, already used, or whose
// verifier does not match. Callers answer all of them the same way.
var errSigninCode = errors.New("device sign-in code invalid")

// pkceS256 returns the S256 challenge of a verifier.
func pkceS256(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

type deviceLoginReq struct {
	Username   string `json:"username"`
	Password   string `json:"password"`
	DeviceName string `json:"deviceName"`
	Platform   string `json:"platform"`
}

type deviceExchangeReq struct {
	Code     string `json:"code"`
	Verifier string `json:"verifier"`
}

type deviceSigninResp struct {
	Token  string `json:"token"`
	Device Device `json:"device"`
}

func writeDeviceSignin(w http.ResponseWriter, d Device, token string) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusCreated)
	_ = json.NewEncoder(w).Encode(deviceSigninResp{Token: token, Device: d})
}

// writeDeviceCreateErr answers a CreateDevice failure after the credentials were accepted.
func writeDeviceCreateErr(w http.ResponseWriter, req *http.Request, err error) {
	switch {
	case errors.Is(err, ErrDeviceLimit):
		httperr.WriteMessage(w, req, messages.New("server.devices.limit_reached", nil))
	case errors.Is(err, ErrDeviceName):
		httperr.WriteMessage(w, req, messages.New("server.devices.invalid_name", nil))
	case errors.Is(err, ErrDevicePlatform):
		httperr.WriteMessage(w, req, messages.New("server.bad_request", nil))
	default:
		httperr.Write(w, req, err)
	}
}

// HandleDeviceLogin serves POST /auth/device/login: the password sign-in of the app. It makes
// the same checks as HandleLogin, answers every credential failure with the same generic
// "invalid credentials" and spends the same argon2 cost, and counts against the same
// per-username bucket (the route is mounted behind LoginLimiter, the per-IP bucket). The
// login-device cookie never applies: an app holds no cookie. On success it creates the device
// and returns 201 {token, device}; the token is shown once.
func (l *Local) HandleDeviceLogin(sessions *SessionStore, reg *Registry) http.HandlerFunc {
	return func(w http.ResponseWriter, req *http.Request) {
		if reg != nil {
			enabled, err := reg.localEnabled(req.Context())
			if err != nil {
				httperr.WriteCode(w, req, http.StatusServiceUnavailable, err)
				return
			}
			if !enabled {
				httperr.WriteCode(w, req, http.StatusForbidden, errors.New("login method disabled"))
				return
			}
		}
		if !strings.HasPrefix(req.Header.Get("Content-Type"), "application/json") {
			httperr.WriteCode(w, req, http.StatusUnsupportedMediaType, errors.New("expected application/json"))
			return
		}
		var body deviceLoginReq
		if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
			httperr.WriteCode(w, req, http.StatusBadRequest, errors.New("bad request"))
			return
		}
		// The device fields say nothing about accounts, so they are checked before any credential work.
		name, err := validDeviceName(body.DeviceName)
		if err != nil {
			httperr.WriteMessage(w, req, messages.New("server.devices.invalid_name", nil))
			return
		}
		if !validDevicePlatform(body.Platform) {
			httperr.WriteMessage(w, req, messages.New("server.bad_request", nil))
			return
		}
		if body.Username != "" && !LoginUserLimiter.requestBudget(w, req, body.Username) {
			return
		}
		u, hash, err := l.fetchUser(req.Context(), body.Username)
		if err != nil || hash == "" {
			if derr := VerifyDummy(req.Context(), body.Password); errors.Is(derr, ErrPasswordBusy) {
				writePasswordBusy(w, req)
				return
			}
			httperr.WriteMessage(w, req, messages.New("server.auth.invalid_credentials", nil))
			return
		}
		ok, err := VerifyPassword(req.Context(), body.Password, hash)
		if errors.Is(err, ErrPasswordBusy) {
			writePasswordBusy(w, req)
			return
		}
		if err != nil || !ok {
			httperr.WriteMessage(w, req, messages.New("server.auth.invalid_credentials", nil))
			return
		}
		device, token, err := sessions.CreateDevice(req.Context(), u.ID, name, body.Platform, u.sessionEpoch)
		if err != nil {
			writeDeviceCreateErr(w, req, err)
			return
		}
		sessions.auditDeviceSignin(req, u, device)
		writeDeviceSignin(w, device, token)
	}
}

// auditDeviceSignin attributes the request to the user, marks it as coming from the app and
// writes the device sign-in row with the device name in the reason.
func (s *SessionStore) auditDeviceSignin(req *http.Request, u *User, d Device) {
	SetActor(req.Context(), u.Username)
	SetSource(req.Context(), DeviceAuditSource)
	ctx := WithDevice(WithUser(req.Context(), u), DeviceCaller{ID: d.ID, UserID: u.ID, Name: d.Name})
	s.AuditDevice(ctx, req, "", "device-signin: "+d.Name, http.StatusCreated)
}

// CreateSigninCode stores a single-use code for a single sign-on that the app started, bound to
// its PKCE challenge, and returns the code. Only the code's SHA-256 digest is stored. The code
// can be exchanged for 60 seconds.
func (s *SessionStore) CreateSigninCode(ctx context.Context, userID int64, challenge, deviceName, platform string) (string, error) {
	name, err := validDeviceName(deviceName)
	if err != nil {
		return "", err
	}
	if !validDevicePlatform(platform) {
		return "", ErrDevicePlatform
	}
	raw := make([]byte, signinCodeRandomBytes)
	if _, err := rand.Read(raw); err != nil {
		panic("crypto/rand: " + err.Error())
	}
	code := base64.RawURLEncoding.EncodeToString(raw)
	if _, err := s.db.DB.ExecContext(ctx,
		`INSERT INTO mobile_signin_codes(code_digest, user_id, challenge, device_name, platform, expires_at)
		 VALUES (?, ?, ?, ?, ?, ?)`,
		sessionDigest(code), userID, challenge, name, platform,
		time.Now().UTC().Add(signinCodeTTL).Format(time.RFC3339),
	); err != nil {
		return "", fmt.Errorf("insert sign-in code: %w", err)
	}
	return code, nil
}

type signinCode struct {
	UserID     int64
	Challenge  string
	DeviceName string
	Platform   string
}

// consumeSigninCode deletes the code (right or wrong, so a code gets one attempt and a lost
// race is a failure) and then checks its expiry and the PKCE verifier. Every refusal is
// errSigninCode; a database failure is returned wrapped.
func (s *SessionStore) consumeSigninCode(ctx context.Context, code, verifier string) (signinCode, error) {
	var (
		c       signinCode
		expires string
	)
	digest := sessionDigest(code)
	tx, err := s.db.DB.BeginTx(ctx, nil)
	if err != nil {
		return c, fmt.Errorf("begin sign-in code tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	err = tx.QueryRowContext(ctx,
		`SELECT user_id, challenge, device_name, platform, expires_at FROM mobile_signin_codes WHERE code_digest = ?`, digest,
	).Scan(&c.UserID, &c.Challenge, &c.DeviceName, &c.Platform, &expires)
	if errors.Is(err, sql.ErrNoRows) {
		return signinCode{}, errSigninCode
	}
	if err != nil {
		return signinCode{}, fmt.Errorf("read sign-in code: %w", err)
	}
	res, err := tx.ExecContext(ctx, `DELETE FROM mobile_signin_codes WHERE code_digest = ?`, digest)
	if err != nil {
		return signinCode{}, fmt.Errorf("consume sign-in code: %w", err)
	}
	if n, err := res.RowsAffected(); err != nil {
		return signinCode{}, fmt.Errorf("consume sign-in code rows: %w", err)
	} else if n != 1 {
		return signinCode{}, errSigninCode
	}
	if err := tx.Commit(); err != nil {
		return signinCode{}, fmt.Errorf("commit sign-in code: %w", err)
	}
	exp, err := time.Parse(time.RFC3339, expires)
	if err != nil || time.Now().After(exp) {
		return signinCode{}, errSigninCode
	}
	if !pkceVerifierRe.MatchString(verifier) ||
		subtle.ConstantTimeCompare([]byte(pkceS256(verifier)), []byte(c.Challenge)) != 1 {
		return signinCode{}, errSigninCode
	}
	return c, nil
}

// HandleDeviceExchange serves POST /auth/device/exchange: the app trades the single sign-on code
// and its PKCE verifier for its device token. The route is mounted behind DeviceExchangeLimiter.
// Every failure is the generic 401 "invalid credentials", and the code is consumed on any attempt.
func (s *SessionStore) HandleDeviceExchange() http.HandlerFunc {
	return func(w http.ResponseWriter, req *http.Request) {
		invalid := func() {
			httperr.WriteMessage(w, req, messages.New("server.auth.invalid_credentials", nil))
		}
		if !strings.HasPrefix(req.Header.Get("Content-Type"), "application/json") {
			httperr.WriteCode(w, req, http.StatusUnsupportedMediaType, errors.New("expected application/json"))
			return
		}
		var body deviceExchangeReq
		if err := json.NewDecoder(req.Body).Decode(&body); err != nil || body.Code == "" {
			invalid()
			return
		}
		c, err := s.consumeSigninCode(req.Context(), body.Code, body.Verifier)
		if errors.Is(err, errSigninCode) {
			invalid()
			return
		}
		if err != nil {
			slog.Error("device exchange", "err", err)
			httperr.WriteMessage(w, req, messages.New("server.generic.503", nil))
			return
		}
		var u User
		var epoch int64
		err = s.db.DB.QueryRowContext(req.Context(),
			`SELECT id, username, display_name, email, role, session_epoch FROM users WHERE id = ?`, c.UserID,
		).Scan(&u.ID, &u.Username, &u.DisplayName, &u.Email, &u.Role, &epoch)
		if errors.Is(err, sql.ErrNoRows) {
			invalid() // the account was deleted after the code was issued
			return
		}
		if err != nil {
			slog.Error("device exchange user", "err", err)
			httperr.WriteMessage(w, req, messages.New("server.generic.503", nil))
			return
		}
		device, token, err := s.CreateDevice(req.Context(), u.ID, c.DeviceName, c.Platform, epoch)
		if err != nil {
			writeDeviceCreateErr(w, req, err)
			return
		}
		s.auditDeviceSignin(req, &u, device)
		writeDeviceSignin(w, device, token)
	}
}

// oidcDeviceFlow is what the app's single sign-on start request asks for.
type oidcDeviceFlow struct {
	Challenge string `json:"c"`
	Name      string `json:"n"`
	Platform  string `json:"p"`
}

// parseOIDCDeviceStart reads the device parameters of /auth/oidc/{provider}/start. It returns
// nil, nil when the request is an ordinary dashboard sign-in (no device=1), and an error when
// device=1 comes with a missing or malformed challenge, device name or platform.
func parseOIDCDeviceStart(q url.Values) (*oidcDeviceFlow, error) {
	if q.Get("device") != "1" {
		return nil, nil
	}
	name, err := validDeviceName(q.Get("deviceName"))
	if err != nil {
		return nil, err
	}
	if !validDevicePlatform(q.Get("platform")) {
		return nil, ErrDevicePlatform
	}
	challenge := q.Get("challenge")
	if !pkceChallengeRe.MatchString(challenge) {
		return nil, errors.New("device sign-in: bad challenge")
	}
	return &oidcDeviceFlow{Challenge: challenge, Name: name, Platform: q.Get("platform")}, nil
}

// cookieValue is the device cookie's value: the flow as base64url JSON.
func (f oidcDeviceFlow) cookieValue() string {
	b, err := json.Marshal(f)
	if err != nil {
		panic("device flow marshal: " + err.Error())
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

// readOIDCDeviceCookie returns the device flow stored by the start route. present reports
// whether the request carried the cookie at all (so the caller clears it); flow is nil when the
// cookie is absent or does not hold a valid flow, which makes the sign-in an ordinary one.
func readOIDCDeviceCookie(req *http.Request) (flow *oidcDeviceFlow, present bool) {
	c, err := req.Cookie(oidcDeviceCookie)
	if err != nil {
		return nil, false
	}
	raw, err := base64.RawURLEncoding.DecodeString(c.Value)
	if err != nil {
		return nil, true
	}
	var f oidcDeviceFlow
	if err := json.Unmarshal(raw, &f); err != nil {
		return nil, true
	}
	if _, err := validDeviceName(f.Name); err != nil || !validDevicePlatform(f.Platform) || !pkceChallengeRe.MatchString(f.Challenge) {
		return nil, true
	}
	return &f, true
}

// redirectDeviceSignin sends the sign-in sheet back to the app with code, or with the generic
// invalid_credentials error when code is empty.
func redirectDeviceSignin(w http.ResponseWriter, req *http.Request, code string) {
	target := deviceSigninURL + "?error=invalid_credentials"
	if code != "" {
		target = deviceSigninURL + "?code=" + url.QueryEscape(code)
	}
	w.Header().Set("Cache-Control", "no-store")
	http.Redirect(w, req, target, http.StatusFound)
}
