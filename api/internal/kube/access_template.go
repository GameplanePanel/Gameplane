package kube

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/GameplanePanel/gameplane/bundlefetch/provenance"
	"github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
	"github.com/GameplanePanel/gameplane/gp-module/pkg/validator"
)

// AccessTemplate is the identity and permission semantics of one effective
// installation. A candidate never authorizes its own contributions.
type AccessTemplate struct {
	serveraccess.Candidate
	Definitions   map[string]string
	TemplateRoles map[string]bool
	Reviewable    bool
}

// ResolveAccessTemplate checks the worker's immutable operator evidence. A
// manual or unsigned installation may be separately reviewed under its own UID.
func ResolveAccessTemplate(ctx context.Context, client *Client, operatorNamespace, registrationUID string, tmpl *unstructured.Unstructured, image, dataRoot string) (AccessTemplate, error) {
	result := AccessTemplate{Definitions: map[string]string{}, TemplateRoles: map[string]bool{}}
	if tmpl == nil || tmpl.GetUID() == "" || tmpl.GetDeletionTimestamp() != nil || registrationUID == "" {
		return result, nil
	}
	spec, ok, err := unstructured.NestedMap(tmpl.Object, "spec")
	if err != nil || !ok {
		return result, fmt.Errorf("missing or invalid effective template spec")
	}
	proofName, declared, err := unstructured.NestedString(tmpl.Object, "metadata", "annotations", provenance.ProofAnnotation)
	if err != nil {
		return result, fmt.Errorf("invalid access proof annotation: %w", err)
	}
	if !declared {
		result.Identity = "installation:" + registrationUID + "/" + string(tmpl.GetUID())
	} else {
		identity, err := verifiedAccessIdentity(ctx, client, operatorNamespace, proofName, tmpl, spec)
		if err != nil {
			return result, err
		}
		result.Identity = identity
	}
	result.Candidate, result.Reviewable = validator.EffectiveAccess(result.Identity, spec, image, dataRoot)
	for _, p := range result.Permissions {
		result.Definitions[p.ID] = p.Definition
	}
	for _, role := range result.Roles {
		result.TemplateRoles[serveraccess.TemplateRoleID(result.Identity, role.ID)] = true
	}
	return result, nil
}

// A declared proof cannot downgrade to a former unsigned approval merely
// because a replica cannot currently verify its publisher or module.
func verifiedAccessIdentity(ctx context.Context, client *Client, namespace, name string, tmpl *unstructured.Unstructured, spec map[string]any) (string, error) {
	owner := metav1.GetControllerOf(tmpl)
	if name == "" || name == provenance.PendingProof {
		return "", fmt.Errorf("verified module origin missing or pending")
	}
	if owner == nil || len(tmpl.GetOwnerReferences()) != 1 || owner.Kind != "Module" || owner.APIVersion != "gameplane.local/v1alpha1" || owner.UID == "" || owner.Name == "" {
		return "", fmt.Errorf("invalid verified module owner")
	}
	if namespace == "" || client == nil || client.Typed == nil {
		return "", fmt.Errorf("verified origin store unavailable")
	}
	cm, err := client.Typed.CoreV1().ConfigMaps(namespace).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return "", fmt.Errorf("read verified module origin: %w", err)
	}
	if cm == nil || cm.Namespace != namespace || cm.Name != name || cm.Immutable == nil || !*cm.Immutable || cm.DeletionTimestamp != nil || len(cm.OwnerReferences) != 1 {
		return "", fmt.Errorf("unavailable verified module origin")
	}
	recordOwner := metav1.GetControllerOf(cm)
	if recordOwner == nil || recordOwner.Kind != owner.Kind || recordOwner.APIVersion != owner.APIVersion || recordOwner.Name != owner.Name || recordOwner.UID != owner.UID {
		return "", fmt.Errorf("verified module origin has a different owner")
	}
	digest, err := provenance.SpecDigest(spec)
	if err != nil {
		return "", fmt.Errorf("digest effective template: %w", err)
	}
	var proof provenance.TemplateProof
	raw := cm.Data["proof.json"]
	if json.Unmarshal([]byte(raw), &proof) != nil || proof.Name() != name || proof.SpecDigest != digest || proof.TemplateUID != string(tmpl.GetUID()) ||
		proof.ModuleUID != string(owner.UID) || proof.Bundle == "" || !strings.HasPrefix(proof.Identity, "oci:") || proof.Identity == "oci:" {
		return "", fmt.Errorf("verified module origin does not match the effective template")
	}
	// The operator records canonical JSON bytes. Reject duplicate or unknown
	// fields, even if decoding to the struct would mask the difference.
	canonical, _ := json.Marshal(proof)
	if raw != string(canonical) {
		return "", fmt.Errorf("invalid verified module record")
	}
	return proof.Identity, nil
}
