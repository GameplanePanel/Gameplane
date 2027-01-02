package controller

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/event"

	gameplanev1alpha1 "github.com/GameplanePanel/gameplane/operator/api/v1alpha1"
	"github.com/GameplanePanel/gameplane/pki"
	"github.com/GameplanePanel/gameplane/pki/issuer"
)

const (
	serverCertificateInterval = 15 * time.Second
	// maxBehindServers bounds the list. The total counts all of them.
	maxBehindServers = 200
)

// serverCertificateWatcher wakes the reconcile of every game server whose
// certificates end soon or do not follow the install CA. Nothing else does: a
// quiet server is not reconciled for hours. It also tells the issuer when all
// servers follow, which a replacement of the CA waits for.
type serverCertificateWatcher struct {
	certificates *InstallCertificates
	// reader must serve GameServers and their Secrets from a cache.
	reader client.Reader
	stale  chan<- event.GenericEvent

	lastError string
	written   map[string]string
	writtenAt time.Time
}

func (w *serverCertificateWatcher) run(ctx context.Context) error {
	log := ctrl.Log.WithName("pki")
	ticker := time.NewTicker(serverCertificateInterval)
	defer ticker.Stop()
	for {
		text := ""
		if err := w.pass(ctx); err != nil {
			text = err.Error()
			if text != w.lastError && ctx.Err() == nil {
				log.Error(err, "cannot follow the certificates of game servers")
			}
		}
		w.lastError = text
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
	}
}

func (w *serverCertificateWatcher) pass(ctx context.Context) error {
	ca, err := w.certificates.authority(ctx)
	if err != nil {
		return err
	}
	var servers gameplanev1alpha1.GameServerList
	if err := w.reader.List(ctx, &servers); err != nil {
		return fmt.Errorf("list game servers: %w", err)
	}
	var (
		behind   []string
		problems []error
	)
	for i := range servers.Items {
		gs := &servers.Items[i]
		if gs.DeletionTimestamp != nil || !manages(w.certificates.Namespaces, gs.Namespace) {
			continue
		}
		current, err := w.follows(ctx, ca, gs)
		if current {
			continue
		}
		// One that cannot be read counts as behind, and the others go on.
		problems = append(problems, err)
		behind = append(behind, gs.Namespace+"/"+gs.Name)
		select {
		case <-ctx.Done():
			return nil
		case w.stale <- event.GenericEvent{Object: gs}:
		}
	}
	return errors.Join(append(problems, w.publish(ctx, ca, behind))...)
}

// follows reports whether every certificate the server has is of ca and
// fresh. A missing one is not its business, and neither is an agent that
// still runs on the agent CA of an older release.
func (w *serverCertificateWatcher) follows(ctx context.Context, ca *pki.CA, gs *gameplanev1alpha1.GameServer) (bool, error) {
	for _, name := range []string{agentTLSSecretName(gs), captureTLSSecretName(gs), tunnelTLSSecretName(gs)} {
		var sec corev1.Secret
		err := w.reader.Get(ctx, client.ObjectKey{Namespace: gs.Namespace, Name: name}, &sec)
		if apierrors.IsNotFound(err) {
			continue
		}
		if err != nil {
			return false, fmt.Errorf("get certificate Secret %s/%s: %w", gs.Namespace, name, err)
		}
		if w.certificates.behind(ca, gs, &sec) {
			return false, nil
		}
	}
	return true, nil
}

// behind reports whether sec is a certificate of gs from the install CA that
// does not follow ca or ends soon.
func (c *InstallCertificates) behind(ca *pki.CA, gs *gameplanev1alpha1.GameServer, sec *corev1.Secret) bool {
	if !metav1.IsControlledBy(sec, gs) || unidentifiedCertificate(sec.Data[corev1.TLSCertKey]) {
		return false
	}
	m := pki.Material{Cert: sec.Data[corev1.TLSCertKey], Key: sec.Data[corev1.TLSPrivateKeyKey], CA: sec.Data["ca.crt"]}
	return !ca.Fresh(m, c.Lifetime, c.RenewBefore, time.Now())
}

// followInstallCA renews the certificates that the server already has. It runs
// before anything that can refuse the server, such as an invalid
// configuration: its Pod runs on, and a replacement of the CA waits for it.
func (r *GameServerReconciler) followInstallCA(ctx context.Context, gs *gameplanev1alpha1.GameServer) error {
	if r.InstallCertificates == nil || gs.DeletionTimestamp != nil {
		return nil
	}
	ca, err := r.InstallCertificates.authority(ctx)
	if err != nil {
		return err
	}
	var problems []error
	for _, part := range []struct {
		name     string
		role     pki.Role
		dnsNames []string
	}{
		{agentTLSSecretName(gs), pki.RoleAgent, agentCertificateNames(gs)},
		{captureTLSSecretName(gs), pki.RoleCapture, agentDNSNames(gs)},
		{tunnelTLSSecretName(gs), pki.RoleTunnel, []string{metricsDNSName(pki.RoleTunnel)}},
	} {
		var sec corev1.Secret
		err := r.Get(ctx, client.ObjectKey{Namespace: gs.Namespace, Name: part.name}, &sec)
		if err == nil && r.InstallCertificates.behind(ca, gs, &sec) {
			err = r.reconcileServerCertificate(ctx, gs, ca, part.name, part.role, part.dnsNames)
		}
		problems = append(problems, client.IgnoreNotFound(err))
	}
	return errors.Join(problems...)
}

func (w *serverCertificateWatcher) publish(ctx context.Context, ca *pki.CA, behind []string) error {
	slices.Sort(behind)
	status := map[string]string{
		issuer.ServerGenerationKey: "",
		"behind":                   strings.Join(behind[:min(len(behind), maxBehindServers)], "\n"),
		"behindTotal":              strconv.Itoa(len(behind)),
	}
	if len(behind) == 0 {
		status[issuer.ServerGenerationKey] = ca.Generation()
	}
	// Once an hour it is written anyway, in case somebody edited it.
	if maps.Equal(status, w.written) && time.Since(w.writtenAt) < time.Hour {
		return nil
	}
	if err := w.certificates.Publisher.Publish(ctx, issuer.ServerStatus, status); err != nil {
		return fmt.Errorf("publish %s: %w", issuer.ServerStatus, err)
	}
	w.written, w.writtenAt = status, time.Now()
	return nil
}
