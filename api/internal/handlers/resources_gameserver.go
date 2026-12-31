package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
)

// errTemplateRefImmutable is returned by validateAndProtectGameServer when
// an update attempts to change spec.templateRef on an existing GameServer.
// It mirrors the CRD's CEL rule (self == oldSelf on
// GameServerSpec.TemplateRef, see operator/api/v1alpha1/gameserver_types.go)
// so the handler can reject the change with a clear 409 before it ever
// reaches the API server, instead of surfacing the apiserver's 422 CEL
// validation error to the caller (F-047).
var errTemplateRefImmutable = errors.New(
	"spec.templateRef is immutable; delete and recreate the GameServer to switch templates",
)

// validateAndProtectGameServer enforces RBAC and security boundaries on
// GameServer spec fields during create and update mutations:
//   - spec.templateRef: Immutable once the GameServer exists. Changing it is
//     rejected with errTemplateRefImmutable regardless of role.
//   - spec.capture: Retention requires capture management on the verified
//     backend. Both opt-ins are changed only by dedicated actions.
//   - spec.serviceAccountName: Requires admin privileges. Non-admins cannot set or override
//     the ServiceAccount.
//   - spec.image: Requires admin privileges. Non-admins choose versions from GameTemplate
//     catalog versions instead of supplying arbitrary container images.
//   - spec.networking.dns.publicMappings: Requires admin privileges on a new server. A
//     mapping points the server's DNS records at an address the user types. On an existing
//     server checkServerFieldDiff and the typed settings route require
//     settings.networking.edit on that field, which broad write access does not include.
//   - spec.networking.hostname and spec.networking.dns.publish: Publishing a new name in a
//     connected DNS zone requires dns:publish for that zone (see dns_publish_access.go).
//   - spec.networking.serviceAnnotations: Requires admin privileges. The
//     annotations reach the server's Service unchanged, and external-dns reads the DNS name
//     and the address to publish from them.
//   - spec.probes: A probe that runs a command requires admin privileges, because the command
//     runs in the game container without console access. The template's own command and the
//     other probe settings do not.
//   - spec.env: Non-admins cannot reference arbitrary Secrets (such as backup destination
//     credentials or auth secrets) via valueFrom.secretKeyRef. Even an
//     administrator must prove the live UID owns the referenced input.
func validateAndProtectGameServer(
	ctx context.Context,
	k *kube.Client,
	cl, ns, name string,
	desired *unstructured.Unstructured,
	live *unstructured.Unstructured,
) error {
	return validateGameServer(ctx, k, cl, ns, name, desired, live, live)
}

// A CSI restore has no current target, but copies validated inputs owned by
// its source. Keep that identity separate from all target admission checks.
func validateGameServer(ctx context.Context, k *kube.Client, cl, ns, name string, desired, live, inputOwner *unstructured.Unstructured) error {
	u := auth.UserFromContext(ctx)
	isAdmin := false
	if u != nil {
		isAdmin = u.Can("*", true, cl, ns)
	}

	// 0. Validate spec.templateRef is unchanged (immutable once created).
	if live != nil {
		desiredRef, _, _ := unstructured.NestedString(desired.Object, "spec", "templateRef", "name")
		liveRef, _, _ := unstructured.NestedString(live.Object, "spec", "templateRef", "name")
		if desiredRef != liveRef {
			return errTemplateRefImmutable
		}
	}
	if live == nil && !validInitialOverrides(desired) {
		return errors.New("invalid server shutdown, template rollout or networking override")
	}
	if err := validateSnapshotDataSource(ctx, k, cl, ns, desired, live); err != nil {
		return err
	}
	if err := validateCustomVersion(ctx, k, desired, live); err != nil {
		return err
	}
	if !admitInlinePolicy(ctx, k, cl, ns, name, desired, live) {
		return errors.New("backup policy is unavailable at this placement")
	}

	// 1. Validate spec.capture
	if err := protectCaptureSettings(ctx, k, cl, ns, desired, live); err != nil {
		return err
	}

	// 1b. Validate spec.security field by field (see security_overrides.go).
	if err := validateSecurityOverride(ctx, cl, ns, desired, live); err != nil {
		return err
	}

	// 2. Validate spec.serviceAccountName
	sa, hasSA, _ := unstructured.NestedString(desired.Object, "spec", "serviceAccountName")
	if !isAdmin {
		if live == nil {
			if hasSA && sa != "" {
				return errors.New("spec.serviceAccountName override requires admin privileges")
			}
		} else {
			liveSA, liveHasSA, _ := unstructured.NestedString(live.Object, "spec", "serviceAccountName")
			if hasSA && sa != "" {
				if !liveHasSA || sa != liveSA {
					return errors.New("spec.serviceAccountName override requires admin privileges")
				}
			} else if liveHasSA && liveSA != "" {
				_ = unstructured.SetNestedField(desired.Object, liveSA, "spec", "serviceAccountName")
			}
		}
	}

	// 3. Validate spec.image
	img, hasImg, _ := unstructured.NestedString(desired.Object, "spec", "image")
	if !isAdmin {
		if live == nil {
			if hasImg && img != "" {
				return errors.New("spec.image override requires admin privileges")
			}
		} else {
			liveImg, liveHasImg, _ := unstructured.NestedString(live.Object, "spec", "image")
			if hasImg && img != "" {
				if !liveHasImg || img != liveImg {
					return errors.New("spec.image override requires admin privileges")
				}
			} else if liveHasImg && liveImg != "" {
				_ = unstructured.SetNestedField(desired.Object, liveImg, "spec", "image")
			}
		}
	}

	// 3b. Validate spec.networking.dns.publicMappings of a new server. No
	// field grant can exist before the server does, so only an admin may set
	// them. A CSI restore keeps the mappings of its source.
	if live == nil && !isAdmin {
		if err := checkNewPublicMappings(desired, inputOwner); err != nil {
			return err
		}
	}

	// 3c. Validate the name the server publishes in a connected DNS zone. A
	// CSI restore keeps the name of its source.
	if err := validateDNSName(ctx, k, cl, ns, desired, inputOwner); err != nil {
		return err
	}

	// 3d. Validate spec.networking.serviceAnnotations and the commands of
	// spec.probes. No settings permission covers them, so broad write access
	// must not either. A CSI restore keeps those of its source.
	if !isAdmin {
		if err := protectServiceAnnotations(desired, inputOwner); err != nil {
			return err
		}
		if err := protectProbeCommands(ctx, k, desired, inputOwner); err != nil {
			return err
		}
	}

	if err := validateServerReferences(ctx, k, cl, ns, desired, inputOwner); err != nil {
		return err
	}

	// Validate tunnel config fields: serverAddr/name are escaped at render time, but pattern validation
	// ensures they parse as valid before reaching the pod (defense in depth).
	if tunnelFrp, ok, _ := unstructured.NestedMap(desired.Object, "spec", "networking", "tunnel", "frp"); ok && tunnelFrp != nil {
		// CRD Pattern already enforces these; defensive double-check.
		if serverAddr, ok := tunnelFrp["serverAddr"].(string); ok && serverAddr == "" {
			return fmt.Errorf("spec.networking.tunnel.frp.serverAddr must not be empty")
		}
		if remotePorts, ok := tunnelFrp["remotePorts"].([]interface{}); ok {
			for i, port := range remotePorts {
				if portMap, ok := port.(map[string]interface{}); ok {
					if portName, ok := portMap["name"].(string); ok && portName == "" {
						return fmt.Errorf("spec.networking.tunnel.frp.remotePorts[%d].name must not be empty", i)
					}
				}
			}
		}
	}

	return nil
}

// gameServerAPIVersion is the apiVersion an owner reference must carry to
// count as a Gameplane GameServer: a same-named kind of another API group
// does not make an object server-owned.
const gameServerAPIVersion = "gameplane.local/v1alpha1"

// protectOwnership never takes metadata.ownerReferences or metadata.finalizers
// from the client: it keeps the live object's values, or clears them when
// there is no live object (create, or a PUT that creates).
func protectOwnership(obj, live *unstructured.Unstructured) {
	if live == nil {
		obj.SetOwnerReferences(nil)
		obj.SetFinalizers(nil)
		return
	}
	obj.SetOwnerReferences(live.GetOwnerReferences())
	obj.SetFinalizers(live.GetFinalizers())
}

// errPublicMappingsAdminOnly is returned when a non-admin creates a server
// with a public address for its DNS records.
var errPublicMappingsAdminOnly = errors.New("spec.networking.dns.publicMappings requires admin privileges")

// checkNewPublicMappings refuses DNS public mappings on a server that does not
// exist yet, unless they are the unchanged mappings of the source it restores.
func checkNewPublicMappings(desired, source *unstructured.Unstructured) error {
	fields := []string{"spec", "networking", "dns", "publicMappings"}
	want, _, err := unstructured.NestedSlice(desired.Object, fields...)
	if err != nil {
		return errors.New("spec.networking.dns.publicMappings must be a list")
	}
	if len(want) == 0 {
		return nil
	}
	if source != nil {
		have, _, err := unstructured.NestedSlice(source.Object, fields...)
		if err == nil && sameJSON(want, have) {
			return nil
		}
	}
	return errPublicMappingsAdminOnly
}

// errServiceAnnotationsAdminOnly is returned when a non-admin tries to change
// the annotations of a server's Service.
var errServiceAnnotationsAdminOnly = errors.New("spec.networking.serviceAnnotations requires admin privileges")

// protectServiceAnnotations keeps a non-admin from adding, changing or
// removing the annotations of a server's Service. A request that leaves the
// field out, or sends it empty, keeps the live annotations.
func protectServiceAnnotations(desired, live *unstructured.Unstructured) error {
	fields := []string{"spec", "networking", "serviceAnnotations"}
	want, _, err := unstructured.NestedFieldNoCopy(desired.Object, fields...)
	if err != nil {
		return errors.New("spec.networking must be an object")
	}
	wantMap, isMap := want.(map[string]any)
	if want != nil && !isMap {
		return errors.New("spec.networking.serviceAnnotations must be an object")
	}
	var have map[string]any
	if live != nil {
		if have, _, err = unstructured.NestedMap(live.Object, fields...); err != nil {
			return fmt.Errorf("read the live service annotations: %w", err)
		}
	}
	if len(wantMap) > 0 {
		if !sameJSON(wantMap, have) {
			return errServiceAnnotationsAdminOnly
		}
		return nil
	}
	if len(have) > 0 {
		if err := unstructured.SetNestedMap(desired.Object, have, fields...); err != nil {
			return fmt.Errorf("keep service annotations: %w", err)
		}
	}
	return nil
}

// errProbeCommandAdminOnly is returned when a non-admin tries to change the
// command a server's health probe runs.
var errProbeCommandAdminOnly = errors.New("a spec.probes entry that runs a command requires admin privileges")

// errProbeTemplateUnavailable means the server's template could not be read,
// so a probe command could not be compared with it.
var errProbeTemplateUnavailable = errors.New("the server's game template could not be read to check the probe command")

// protectProbeCommands keeps a non-admin from adding, changing or removing the
// command of a server's health probe: the kubelet runs it in the game
// container. The template's own command is not restricted, because the
// dashboard copies it into the server when a user edits only the timing of
// that probe. A request that leaves out a probe with another command keeps the
// live probe. Probes without a command are not restricted.
func protectProbeCommands(ctx context.Context, k *kube.Client, desired, live *unstructured.Unstructured) error {
	var tmpl *unstructured.Unstructured
	for _, name := range []string{"readiness", "liveness", "startup"} {
		want, _, err := unstructured.NestedFieldNoCopy(desired.Object, "spec", "probes", name, "exec")
		if err != nil {
			return fmt.Errorf("spec.probes.%s must be an object: %w", name, err)
		}
		var have any
		if live != nil {
			if have, _, err = unstructured.NestedFieldNoCopy(live.Object, "spec", "probes", name, "exec"); err != nil {
				return fmt.Errorf("read the live %s probe: %w", name, err)
			}
		}
		if sameJSON(want, have) {
			continue
		}
		if tmpl == nil {
			if tmpl, err = probeTemplate(ctx, k, desired, live); err != nil {
				return err
			}
		}
		inherited, _, err := unstructured.NestedFieldNoCopy(tmpl.Object, "spec", "probes", name, "exec")
		if err != nil {
			return fmt.Errorf("read the template's %s probe: %w", name, err)
		}
		if (want == nil || sameJSON(want, inherited)) && (have == nil || sameJSON(have, inherited)) {
			continue
		}
		if probe, _, _ := unstructured.NestedFieldNoCopy(desired.Object, "spec", "probes", name); probe != nil {
			return errProbeCommandAdminOnly
		}
		if err := keepProbe(desired, live, name); err != nil {
			return err
		}
	}
	return nil
}

// probeTemplate returns the template the server uses, or an empty one when it
// does not exist, so that no command counts as the template's.
func probeTemplate(ctx context.Context, k *kube.Client, desired, live *unstructured.Unstructured) (*unstructured.Unstructured, error) {
	server := desired
	if live != nil {
		server = live
	}
	tmpl, err := k.EffectiveGameTemplate(ctx, server)
	if apierrors.IsNotFound(err) {
		return &unstructured.Unstructured{Object: map[string]any{}}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("%w: %w", errProbeTemplateUnavailable, err)
	}
	return tmpl, nil
}

// keepProbe copies the live server's probe into desired.
func keepProbe(desired, live *unstructured.Unstructured, name string) error {
	probe, _, err := unstructured.NestedMap(live.Object, "spec", "probes", name)
	if err != nil {
		return fmt.Errorf("read the live %s probe: %w", name, err)
	}
	// An explicit null would block writing below it.
	if probes, _, _ := unstructured.NestedFieldNoCopy(desired.Object, "spec", "probes"); probes == nil {
		unstructured.RemoveNestedField(desired.Object, "spec", "probes")
	}
	if err := unstructured.SetNestedMap(desired.Object, probe, "spec", "probes", name); err != nil {
		return fmt.Errorf("keep the %s probe: %w", name, err)
	}
	return nil
}

// sameJSON reports whether two decoded JSON values are equal once written
// back as JSON. A request body carries its numbers as float64 and an object
// read from Kubernetes as int64, so the values are not compared directly.
func sameJSON(a, b any) bool {
	ja, errA := json.Marshal(a)
	jb, errB := json.Marshal(b)
	return errA == nil && errB == nil && bytes.Equal(ja, jb)
}
