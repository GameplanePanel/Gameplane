package issuer

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/GameplanePanel/gameplane/pki"
)

const (
	// defaultInterval is how often the issuer looks. It is what brings a
	// deleted Secret back within seconds; a pass reads about a dozen objects.
	defaultInterval = 15 * time.Second
	// publishInterval refreshes the public objects even when nothing changed.
	publishInterval = time.Hour
	passTimeout     = time.Minute
	// defaultSettleTime is what a changed Secret gets to reach the running
	// Pods. The kubelet needs up to two minutes.
	defaultSettleTime = 5 * time.Minute
	// minRenewBefore leaves time for a pass, for the kubelet to update the
	// files of the Pods, which takes up to two minutes, and for some failures.
	minRenewBefore = 10 * time.Minute
)

// Config says what to issue and for whom.
type Config struct {
	Store Store
	// Namespace is the release namespace.
	Namespace string
	// SuppliedCA names a Secret with the user's own CA, in SuppliedCANamespace
	// or the release namespace. Empty: the issuer creates its own.
	SuppliedCA          string
	SuppliedCANamespace string
	Lifetime            time.Duration
	RenewBefore         time.Duration
	Interval            time.Duration
	// SettleTime is how long every certificate must have followed a change of
	// the CA before the next step of a replacement.
	SettleTime time.Duration
	Log        *slog.Logger
	// Now replaces the clock in tests.
	Now func() time.Time
}

// Issuer keeps the certificates of one install current.
type Issuer struct {
	cfg Config

	// lastCA lets the issuer put a deleted CA Secret back instead of making
	// a new CA that no running part trusts.
	lastCA *Secret

	lastError     string
	lastPublished map[string]map[string]string
	publishedAt   time.Time

	// followed is the CA generation all certificates follow, since when.
	followed      string
	followedSince time.Time

	// progress is what the last pass that read the CA said about a
	// replacement, or the pass of an issuer before this one.
	progress   replacement
	remembered bool
	// unpublished is the CA that progress belongs to until its bundle and
	// that progress are published.
	unpublished *pki.CA

	mu       sync.Mutex
	snapshot Snapshot
}

// Snapshot is what the last pass saw, for metrics.
type Snapshot struct {
	CAFingerprint string
	CANotAfter    time.Time
	// Certificates holds the end of each part's certificate by Secret name.
	Certificates map[string]Certificate
}

// Certificate is one issued certificate in a Snapshot.
type Certificate struct {
	Role     pki.Role  `json:"role"`
	NotAfter time.Time `json:"notAfter"`
}

// New checks the configuration and returns an Issuer.
func New(cfg Config) (*Issuer, error) {
	if cfg.Store == nil || cfg.Namespace == "" {
		return nil, errors.New("issuer: store and namespace are required")
	}
	if cfg.Lifetime == 0 {
		cfg.Lifetime = pki.DefaultLifetime
	}
	if cfg.RenewBefore == 0 {
		cfg.RenewBefore = pki.DefaultRenewBefore
	}
	if err := CheckLifetimes(cfg.Lifetime, cfg.RenewBefore); err != nil {
		return nil, err
	}
	if cfg.Interval == 0 {
		cfg.Interval = defaultInterval
	}
	if cfg.SettleTime == 0 {
		cfg.SettleTime = defaultSettleTime
	}
	if cfg.SuppliedCANamespace == "" {
		cfg.SuppliedCANamespace = cfg.Namespace
	}
	if cfg.Log == nil {
		cfg.Log = slog.Default()
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	return &Issuer{cfg: cfg, progress: replacement{unknown: true}}, nil
}

// CheckLifetimes reports whether a lifetime and a renewal time fit together.
func CheckLifetimes(lifetime, renewBefore time.Duration) error {
	if lifetime < time.Hour {
		return fmt.Errorf("certificate lifetime %s is shorter than 1h", lifetime)
	}
	if renewBefore < minRenewBefore || renewBefore > lifetime/2 {
		return fmt.Errorf("renewal time %s must be at least %s and at most half the lifetime %s", renewBefore, minRenewBefore, lifetime)
	}
	return nil
}

// Snapshot returns what the last pass saw.
func (i *Issuer) Snapshot() Snapshot {
	i.mu.Lock()
	defer i.mu.Unlock()
	s := i.snapshot
	s.Certificates = maps.Clone(s.Certificates)
	return s
}

// Run issues until ctx ends. A failed pass is logged and tried again.
func (i *Issuer) Run(ctx context.Context) error {
	ticker := time.NewTicker(i.cfg.Interval)
	defer ticker.Stop()
	for {
		i.report(i.Pass(ctx))
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
	}
}

// report logs a problem once, and once more when it is gone.
func (i *Issuer) report(err error) {
	text := ""
	if err != nil {
		text = err.Error()
	}
	if text == i.lastError {
		return
	}
	i.lastError = text
	if err != nil {
		i.cfg.Log.Error("certificates are not all current", "error", err)
		return
	}
	i.cfg.Log.Info("certificates are current")
}

// Pass brings every certificate up to date once.
func (i *Issuer) Pass(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, passTimeout)
	defer cancel()

	i.remember(ctx)
	ca, err := i.authority(ctx)
	if err != nil && !i.remembered {
		// Neither the CA nor the last status can be read. What is published may
		// be the step of a replacement, so it stays until one of them can.
		return err
	}
	if err != nil {
		// What an earlier pass saw but could not publish goes out now, the
		// bundle before the step.
		return errors.Join(err, i.publish(ctx, i.unpublished, i.progress, err))
	}
	lists, err := i.cfg.Store.PartLists(ctx)
	if err != nil {
		return fmt.Errorf("read part lists: %w", err)
	}
	parts, listErr := parseParts(lists)
	problems := []error{listErr}
	certificates, before := map[string]Certificate{}, i.Snapshot().Certificates
	for _, part := range parts {
		notAfter, err := i.reconcile(ctx, ca, part)
		if err != nil {
			problems = append(problems, fmt.Errorf("%s: %w", part.SecretName(), err))
		}
		// The certificate still ends when its renewal fails: that is when the
		// alert on its end matters.
		seen := Certificate{Role: part.Role, NotAfter: notAfter}
		if notAfter.IsZero() {
			seen = before[part.SecretName()]
		}
		if !seen.NotAfter.IsZero() {
			certificates[part.SecretName()] = seen
		}
	}
	// A list that could not be read may name a part that then looks removed.
	if listErr == nil {
		problems = append(problems, i.removeUnlisted(ctx, parts))
	}

	i.mu.Lock()
	i.snapshot = Snapshot{CAFingerprint: ca.Fingerprint(), CANotAfter: ca.NotAfter(), Certificates: certificates}
	i.mu.Unlock()

	err = errors.Join(problems...)
	operator := slices.ContainsFunc(parts, func(p Part) bool { return p.Role == pki.RoleOperator })
	progress, replaceErr := i.replace(ctx, ca, err == nil, operator)
	if progress.changed != nil {
		// Whoever copies the bundle in the step that the status names must find
		// what belongs to that step.
		ca = progress.changed
		i.mu.Lock()
		i.snapshot.CAFingerprint, i.snapshot.CANotAfter = ca.Fingerprint(), ca.NotAfter()
		i.mu.Unlock()
	}
	// What this pass saw is newer than any status.
	i.progress, i.remembered, i.unpublished = progress, true, ca
	err = errors.Join(err, replaceErr)
	return errors.Join(err, i.publish(ctx, ca, progress, err))
}

// remember takes over what the issuer before this one published. A restart
// while the CA cannot be read must neither end a replacement in the status nor
// drop the ends of the certificates.
func (i *Issuer) remember(ctx context.Context) {
	if i.remembered {
		return
	}
	status, err := i.cfg.Store.Published(ctx, Status)
	if err != nil && !errors.Is(err, ErrNotFound) {
		return // The next pass asks again.
	}
	i.remembered = true
	if phase := status["phase"]; phase == PhaseCurrent || phase == PhaseRotating {
		i.progress = replacement{step: status["replacementStep"]}
	}
	seen, ok, err := ParseStatus(status)
	if err != nil {
		i.cfg.Log.Warn("cannot read the last status", "error", err)
	}
	if ok {
		i.mu.Lock()
		i.snapshot = seen
		i.mu.Unlock()
	}
}

// authority returns the install CA, creating it on a new install.
func (i *Issuer) authority(ctx context.Context) (*pki.CA, error) {
	if i.cfg.SuppliedCA != "" {
		secret, err := i.cfg.Store.GetSecret(ctx, i.cfg.SuppliedCANamespace, i.cfg.SuppliedCA)
		if err != nil {
			return nil, fmt.Errorf("read the supplied CA Secret %s/%s: %w", i.cfg.SuppliedCANamespace, i.cfg.SuppliedCA, err)
		}
		ca, err := pki.ParseCA(secret.Data[pki.CAFile], secret.Data[CAKeyFile])
		if err != nil {
			return nil, fmt.Errorf("supplied CA Secret %s/%s: %w", i.cfg.SuppliedCANamespace, i.cfg.SuppliedCA, err)
		}
		return ca, nil
	}

	secret, err := i.cfg.Store.GetSecret(ctx, i.cfg.Namespace, CASecret)
	switch {
	case errors.Is(err, ErrNotFound):
		return i.createAuthority(ctx)
	case err != nil:
		return nil, fmt.Errorf("read %s: %w", CASecret, err)
	}
	ca, err := pki.ParseCA(secret.Data[pki.CAFile], secret.Data[CAKeyFile])
	if err != nil {
		// Never replaced on its own: the running parts trust it.
		return nil, fmt.Errorf("%s cannot be used, restore it from a backup or delete it to get a new CA: %w", CASecret, err)
	}
	i.lastCA = secret
	return ca, nil
}

func (i *Issuer) createAuthority(ctx context.Context) (*pki.CA, error) {
	secret := &Secret{
		Namespace: i.cfg.Namespace, Name: CASecret,
		Annotations: map[string]string{ManagedByKey: ManagedByValue},
	}
	if i.lastCA != nil {
		// With the step of a replacement that was running.
		secret.Data = i.lastCA.Data
		maps.Copy(secret.Annotations, i.lastCA.Annotations)
	} else {
		_, certPEM, keyPEM, err := pki.NewCA(CASecret, i.cfg.Now())
		if err != nil {
			return nil, err
		}
		secret.Data = map[string][]byte{pki.CAFile: certPEM, CAKeyFile: keyPEM}
	}
	if err := i.cfg.Store.CreateSecret(ctx, secret); err != nil {
		return nil, fmt.Errorf("create %s: %w", CASecret, err)
	}
	ca, err := pki.ParseCA(secret.Data[pki.CAFile], secret.Data[CAKeyFile])
	if err != nil {
		return nil, fmt.Errorf("%s: %w", CASecret, err)
	}
	i.cfg.Log.Info("created the install CA", "secret", CASecret, "restored", i.lastCA != nil, "fingerprint", ca.Fingerprint())
	i.lastCA = secret
	return ca, nil
}

// reconcile brings one part's Secret up to date and returns the end of its
// certificate. With an error that is the end of the one it could not replace,
// or zero when there is none.
func (i *Issuer) reconcile(ctx context.Context, ca *pki.CA, part Part) (time.Time, error) {
	request := pki.Request{
		Identity: pki.Identity{Role: part.Role, Namespace: i.cfg.Namespace},
		DNSNames: part.DNSNames, Serves: part.Serves, Calls: part.Calls, Lifetime: i.cfg.Lifetime,
	}
	secret, err := i.cfg.Store.GetSecret(ctx, i.cfg.Namespace, part.SecretName())
	missing := errors.Is(err, ErrNotFound)
	if err != nil && !missing {
		return time.Time{}, fmt.Errorf("read: %w", err)
	}
	now := i.cfg.Now()
	why := "missing"
	var ends time.Time
	if !missing {
		if !secret.managed() {
			return time.Time{}, errors.New("a Secret with this name exists and was not made by Gameplane, delete or rename it")
		}
		material := pki.Material{Cert: secret.Data[pki.CertFile], Key: secret.Data[pki.KeyFile], CA: secret.Data[pki.CAFile]}
		reason, current := ca.Current(material, request, i.cfg.RenewBefore, now)
		if current {
			return pki.NotAfter(material.Cert)
		}
		why = string(reason)
		if ends, err = pki.NotAfter(material.Cert); err != nil {
			ends = time.Time{} // Unreadable, and replaced below.
		}
	} else {
		secret = &Secret{Namespace: i.cfg.Namespace, Name: part.SecretName()}
	}

	material, err := ca.Issue(request, now)
	if err != nil {
		return ends, err
	}
	if secret.Annotations == nil {
		secret.Annotations = map[string]string{}
	}
	secret.Annotations[ManagedByKey] = ManagedByValue
	secret.Annotations[FingerprintKey] = ca.Fingerprint()
	secret.Data = map[string][]byte{pki.CertFile: material.Cert, pki.KeyFile: material.Key, pki.CAFile: material.CA}
	write := i.cfg.Store.UpdateSecret
	if missing {
		write = i.cfg.Store.CreateSecret
	}
	if err := write(ctx, secret); err != nil {
		return ends, fmt.Errorf("write: %w", err)
	}
	notAfter, err := pki.NotAfter(material.Cert)
	if err != nil {
		return time.Time{}, err
	}
	i.cfg.Log.Info("issued a certificate", "secret", part.SecretName(), "reason", why, "notAfter", notAfter)
	return notAfter, nil
}

// removeUnlisted deletes the certificates of parts that were uninstalled.
func (i *Issuer) removeUnlisted(ctx context.Context, parts []Part) error {
	var problems []error
	for _, name := range AllSecretNames() {
		if slices.ContainsFunc(parts, func(p Part) bool { return p.SecretName() == name }) {
			continue
		}
		secret, err := i.cfg.Store.GetSecret(ctx, i.cfg.Namespace, name)
		if errors.Is(err, ErrNotFound) {
			continue
		}
		if err == nil && !secret.managed() {
			continue
		}
		if err == nil {
			err = i.cfg.Store.DeleteSecret(ctx, secret)
		}
		if err != nil && !errors.Is(err, ErrNotFound) {
			problems = append(problems, fmt.Errorf("remove %s: %w", name, err))
			continue
		}
		i.cfg.Log.Info("removed the certificate of a part that is no longer installed", "secret", name)
	}
	return errors.Join(problems...)
}

// publish writes the public CA and the status, when they changed or an hour
// passed. ca is nil when there is none to use.
func (i *Issuer) publish(ctx context.Context, ca *pki.CA, progress replacement, problem error) error {
	status := map[string]string{"installCAFingerprint": "", "problem": ""}
	maps.Copy(status, progress.status())
	maps.Copy(status, i.Snapshot().status())
	if problem != nil {
		status["problem"] = strings.ReplaceAll(problem.Error(), "\n", "; ")
	}
	objects := map[string]map[string]string{Status: status}
	if ca != nil {
		status["installCAFingerprint"] = ca.Fingerprint()
		objects[CABundle] = map[string]string{pki.CAFile: string(ca.Bundle())}
	}
	now := i.cfg.Now()
	due := now.Sub(i.publishedAt) >= publishInterval
	if !due && maps.EqualFunc(objects, i.lastPublished, maps.Equal[map[string]string, map[string]string]) {
		i.unpublished = nil
		return nil
	}
	// The bundle goes first: the status says when it can be copied.
	for _, name := range []string{CABundle, Status} {
		data, ok := objects[name]
		if !ok {
			continue
		}
		written := maps.Clone(data)
		if name == Status {
			written["observedAt"] = now.UTC().Format(time.RFC3339)
		}
		if err := i.cfg.Store.Publish(ctx, name, written); err != nil {
			return fmt.Errorf("publish %s: %w", name, err)
		}
	}
	i.lastPublished, i.publishedAt, i.unpublished = objects, now, nil
	return nil
}
