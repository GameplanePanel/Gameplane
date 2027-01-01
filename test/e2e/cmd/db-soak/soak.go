package main

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"k8s.io/client-go/kubernetes"
)

const (
	// checkAfterKill is how long after a loss the confirmed writes are read back.
	checkAfterKill = 5 * time.Minute
	// quietEnd is the time before the end of the run in which no loss starts,
	// so that the last one is over and checked when the run ends.
	quietEnd = 10 * time.Minute
	// checkAttempts is how often one check of the confirmed writes is tried.
	checkAttempts = 3
)

type soak struct {
	cfg        config
	kube       kubernetes.Interface
	db         database
	panel      *panel
	metrics    *http.Client
	apiMetrics *http.Client
	res        *result

	runID      string
	confirmed  []string
	lost       map[string]bool
	checkAt    time.Time
	checkTries int
	restarts   *restartCounter
	// want is what the Cluster asked for when the run started.
	want    settings
	changed map[string]bool
}

func newSoak(cfg config, kube kubernetes.Interface) *soak {
	return &soak{
		cfg:        cfg,
		kube:       kube,
		db:         database{kube: kube, namespace: cfg.namespace, cluster: cfg.cluster},
		panel:      newPanel(cfg.api),
		metrics:    &http.Client{Timeout: 5 * time.Second},
		apiMetrics: apiMetrics(cfg.metricsPKI, cfg.namespace),
		res:        &result{Planned: cfg.duration.String(), PlannedWrites: int(cfg.duration / cfg.writeEvery)},
		lost:       map[string]bool{},
		changed:    map[string]bool{},
	}
}

// settled reports why the install is not yet what the run expects: every
// copy the Cluster asks for ready, a copy confirming each change where one
// must, and the API Pods on the expected image. It returns what it saw.
func (s *soak) settled(ctx context.Context) (api apiState, confirming int, problem error) {
	confirming = -1
	copies, hasMain, err := s.db.ready(ctx)
	if err != nil {
		return api, confirming, err
	}
	if copies != s.want.copies || !hasMain {
		return api, confirming, fmt.Errorf("%d of %d database copies are ready, main copy ready: %t", copies, s.want.copies, hasMain)
	}
	if want := s.want.following(); want > 0 {
		confirming, err = s.db.confirming(ctx, s.metrics)
		if err != nil {
			return api, confirming, fmt.Errorf("the copies that confirm each change cannot be counted (is the NetworkPolicy of job.yaml applied?): %w", err)
		}
		if confirming != want {
			return api, confirming, fmt.Errorf("%d copies confirm each change, %d do while every copy follows the main copy", confirming, want)
		}
	}
	api, err = apiPods(ctx, s.kube, s.cfg.namespace)
	if err != nil {
		return api, confirming, err
	}
	if err := api.checkImage(s.cfg.panelImage); err != nil {
		return api, confirming, err
	}
	return api, confirming, nil
}

// start establishes what is tested, waits until all of it is there, signs in
// and records what the run starts from. The time of the run starts only
// then. Anything that cannot be established is an error: a result that does
// not say what it measured is worth nothing.
func (s *soak) start(ctx context.Context) error {
	want, err := s.db.settings(ctx)
	if err != nil {
		return err
	}
	if s.cfg.copies != 0 && s.cfg.copies != want.copies {
		return fmt.Errorf("the Cluster asks for %d database copies, --copies says %d", want.copies, s.cfg.copies)
	}
	s.want = want
	var (
		api        apiState
		confirming int
		problem    error
	)
	for deadline := time.Now().Add(s.cfg.settle); ; {
		if api, confirming, problem = s.settled(ctx); problem == nil {
			break
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("the install is not what the run expects after %s: %w", s.cfg.settle, problem)
		}
		progress("waiting: %v", problem)
		if !sleep(ctx, 10*time.Second) {
			return fmt.Errorf("stopped while waiting: %w", problem)
		}
	}
	operator, images, err := s.db.versions(ctx)
	if err != nil {
		return err
	}
	if err := s.panel.login(ctx, s.cfg.username, s.cfg.password); err != nil {
		return fmt.Errorf("first sign-in: %w", err)
	}
	s.restarts = newRestartCounter(api.restarts)
	s.res.Build = build{
		ToolCommit: s.cfg.toolCommit, PanelImage: s.cfg.panelImage, PanelImageIDs: api.images,
		Exploratory: !commitTag(s.cfg.panelImage, s.cfg.toolCommit),
		Chart:       want.chart, PostgresImage: want.image, PostgresImageIDs: images, PostgresMajor: want.major,
		CloudNativePG: operator, Synchronous: want.synchronous, Storage: want.storage,
	}
	s.res.Started = time.Now()
	s.res.Ended = s.res.Started
	s.res.Copies = want.copies
	s.res.CopiesReady = want.copies
	s.res.Confirming = confirming
	s.res.APIPods = len(api.restarts)
	s.res.Logins = 1
	s.runID = strconv.FormatInt(s.res.Started.Unix(), 36)
	progress("started: %d database copies, %d confirming, %s planned, a loss every %s", want.copies, confirming, s.cfg.duration, s.cfg.killEvery)
	return nil
}

// drift notes what changed in the Cluster's settings since the start.
func (s *soak) drift(ctx context.Context, last bool) {
	now, err := s.db.settings(ctx)
	if err != nil {
		progress("settings of the database not read: %v", err)
		if last {
			s.res.Changes = append(s.res.Changes, "could not be read at the end of the run")
		}
		return
	}
	for _, change := range s.want.changes(now) {
		if !s.changed[change] {
			s.changed[change] = true
			s.res.Changes = append(s.res.Changes, change)
			progress("the database's configuration changed: %s", change)
		}
	}
}

func (s *soak) run(ctx context.Context) (*result, error) {
	if err := s.start(ctx); err != nil {
		return nil, err
	}
	end := s.res.Started.Add(s.cfg.duration)
	write := time.NewTicker(s.cfg.writeEvery)
	login := time.NewTicker(s.cfg.loginEvery)
	sample := time.NewTicker(s.cfg.sampleEvery)
	lose := time.NewTicker(s.cfg.killEvery)
	save := time.NewTicker(time.Hour)
	done := time.NewTimer(s.cfg.duration)
	defer func() {
		for _, t := range []*time.Ticker{write, login, sample, lose, save} {
			t.Stop()
		}
		done.Stop()
	}()

	for running := true; running; {
		select {
		case <-ctx.Done():
			progress("stopped early")
			running = false
		case <-done.C:
			s.res.Finished = true
			running = false
		case <-write.C:
			s.write(ctx)
		case <-login.C:
			s.login(ctx)
		case <-sample.C:
			s.sample(ctx)
		case <-lose.C:
			if time.Until(end) > quietEnd {
				s.lose(ctx)
			}
		case <-save.C:
			_ = s.save(ctx)
		}
		if running && !s.checkAt.IsZero() && time.Now().After(s.checkAt) {
			s.check(ctx)
		}
	}
	// The caller's context may be cancelled; the last steps get their own time.
	closing, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Minute)
	defer cancel()
	if err := s.finish(closing); err != nil {
		return s.res, err
	}
	return s.res, nil
}

// record counts one request of the load that began at started. A failed one
// is laid to the last loss of the main copy when it came soon after it, or
// while writes had not worked again since.
func (s *soak) record(err error, started time.Time, write bool) {
	now := time.Now()
	index := int(now.Sub(s.res.Started) / time.Hour)
	for len(s.res.Hours) <= index {
		s.res.Hours = append(s.res.Hours, hour{})
	}
	h := &s.res.Hours[index]
	h.Requests++
	if write {
		// Whatever the reason and whenever: the run must not end on this.
		s.res.WritesFailing = err != nil
	}
	last := s.lastKill()
	if err == nil {
		if write && last != nil {
			last.succeeded(now)
		}
		return
	}
	h.Failed++
	if last == nil || (now.Sub(last.At) > afterKill && !last.failing) {
		h.FailedInSteady++
		progress("request failed in steady use: %v", err)
		return
	}
	if write {
		last.failed(started, now)
	}
}

func (s *soak) lastKill() *kill {
	if len(s.res.Kills) == 0 {
		return nil
	}
	return s.res.Kills[len(s.res.Kills)-1]
}

// write creates one account. The panel's answer confirms the write, and every
// confirmed name must still be there after each loss.
func (s *soak) write(ctx context.Context) {
	s.res.Writes++
	name := fmt.Sprintf("soak-%s-%06d", s.runID, s.res.Writes)
	started := time.Now()
	err := s.panel.createUser(ctx, name)
	if err == nil {
		s.confirmed = append(s.confirmed, name)
		s.res.ConfirmedWrites = len(s.confirmed)
	}
	s.record(err, started, true)
}

func (s *soak) login(ctx context.Context) {
	started := time.Now()
	err := s.panel.login(ctx, s.cfg.username, s.cfg.password)
	s.record(err, started, false)
	s.res.Logins++
	if err != nil {
		s.res.FailedLogins++
	}
}

// sample reads the open database connections of all API Pods.
func (s *soak) sample(ctx context.Context) {
	api, err := apiPods(ctx, s.kube, s.cfg.namespace)
	if err != nil {
		s.res.FailedReadings++
		progress("reading skipped: %v", err)
		return
	}
	s.res.APIRestarts = s.restarts.add(api.restarts)
	s.res.APIPodsGone, s.res.APIPodsNew = s.restarts.replaced()
	s.drift(ctx, false)
	total := 0
	for _, address := range api.addresses {
		open, err := poolConnections(ctx, s.apiMetrics, address, s.cfg.metricsPort)
		if err != nil {
			s.res.FailedReadings++
			progress("reading skipped: %v", err)
			return
		}
		total += open
	}
	if len(api.addresses) > 0 {
		s.res.Connections = append(s.res.Connections, total)
	}
}

// copiesBack notes on the last loss whether every copy is ready again.
func (s *soak) copiesBack(ctx context.Context) bool {
	copies, hasMain, err := s.db.ready(ctx)
	back := err == nil && hasMain && copies == s.want.copies
	if last := s.lastKill(); last != nil {
		last.CopiesBack = back
	}
	return back
}

// lose stops the main copy, unless the copies of the loss before are not all
// back: a second loss on top would test something else.
func (s *soak) lose(ctx context.Context) {
	if !s.copiesBack(ctx) {
		s.res.FailedKills++
		progress("loss skipped: the database copies are not all ready")
		return
	}
	// A loss while a copy does not follow would test a database that was
	// already degraded, and could lose a write for another reason than the
	// loss.
	confirming := -1
	if want := s.want.following(); want > 0 {
		var err error
		if confirming, err = s.db.confirming(ctx, s.metrics); err != nil || confirming != want {
			s.res.FailedKills++
			progress("loss skipped: %d copies confirm each change, want %d (%v)", confirming, want, err)
			return
		}
	}
	pod, err := s.db.killMain(ctx)
	if err != nil {
		s.res.FailedKills++
		progress("loss failed: %v", err)
		return
	}
	now := time.Now()
	s.res.Kills = append(s.res.Kills, &kill{At: now, Pod: pod, ConfirmedBefore: len(s.confirmed), Confirming: confirming})
	s.checkAt = now.Add(checkAfterKill)
	s.checkTries = 0
	progress("loss %d: main copy %s stopped", len(s.res.Kills), pod)
}

// check reads the accounts back and notes every confirmed one that is gone.
// It reports whether the check is over.
func (s *soak) check(ctx context.Context) bool {
	users, err := s.panel.usernames(ctx)
	if err != nil {
		s.checkTries++
		if s.checkTries < checkAttempts {
			s.checkAt = time.Now().Add(time.Minute)
			return false
		}
		s.res.FailedChecks++
		s.checkAt = time.Time{}
		progress("check of the confirmed writes failed: %v", err)
		return true
	}
	for _, name := range s.confirmed {
		if !users[name] && !s.lost[name] {
			s.lost[name] = true
			s.res.LostWrites = append(s.res.LostWrites, name)
		}
	}
	s.res.Checks++
	s.checkAt = time.Time{}
	progress("check %d: %d confirmed writes, %d lost", s.res.Checks, len(s.confirmed), len(s.res.LostWrites))
	return true
}

// save writes the result so far. The hourly one may fail: the next one, or
// the last, replaces it.
func (s *soak) save(ctx context.Context) error {
	s.res.Ended = time.Now()
	err := saveResult(ctx, s.kube, s.cfg.namespace, s.cfg.result, s.res)
	if err != nil {
		progress("result not saved: %v", err)
	}
	return err
}

// finish waits for the copies of the last loss, reads the confirmed writes
// one last time and saves the result. A result that cannot be saved fails
// the run: the ConfigMap would hold an earlier hour, or nothing.
func (s *soak) finish(ctx context.Context) error {
	deadline := time.Now().Add(quietEnd)
	for !s.copiesBack(ctx) && time.Now().Before(deadline) {
		if !sleep(ctx, 10*time.Second) {
			break
		}
	}
	// One more write, which must work and be there when the accounts are
	// read: the proof that the run did not end on a panel that only reads.
	confirmed, checks := len(s.confirmed), s.res.Checks
	s.write(ctx)
	s.checkTries = 0
	for !s.check(ctx) {
		if !sleep(ctx, 20*time.Second) {
			break
		}
	}
	wrote := len(s.confirmed) > confirmed
	s.res.EndWrite = endWriteState(wrote, s.res.Checks > checks, wrote && !s.lost[s.confirmed[len(s.confirmed)-1]])
	progress("write at the end of the run: %s", s.res.EndWrite)
	s.sample(ctx)
	s.drift(ctx, true)
	if err := s.save(ctx); err != nil {
		return fmt.Errorf("save the final result: %w", err)
	}
	return nil
}

// sleep waits for d and reports false when ctx ended first.
func sleep(ctx context.Context, d time.Duration) bool {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}
