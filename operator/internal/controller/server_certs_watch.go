package controller

import (
	"context"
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
	var behind []string
	for i := range servers.Items {
		gs := &servers.Items[i]
		if gs.DeletionTimestamp != nil {
			continue
		}
		current, err := w.follows(ctx, ca, gs)
		if err != nil {
			return err
		}
		if current {
			continue
		}
		behind = append(behind, gs.Namespace+"/"+gs.Name)
		select {
		case <-ctx.Done():
			return nil
		case w.stale <- event.GenericEvent{Object: gs}:
		}
	}
	return w.publish(ctx, ca, behind)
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
		if !metav1.IsControlledBy(&sec, gs) || unidentifiedCertificate(sec.Data[corev1.TLSCertKey]) {
			continue
		}
		m := pki.Material{Cert: sec.Data[corev1.TLSCertKey], Key: sec.Data[corev1.TLSPrivateKeyKey], CA: sec.Data["ca.crt"]}
		if !ca.Fresh(m, w.certificates.Lifetime, w.certificates.RenewBefore, time.Now()) {
			return false, nil
		}
	}
	return true, nil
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
