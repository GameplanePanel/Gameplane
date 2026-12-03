package kube

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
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
}

// ResolveAccessTemplate checks the worker's immutable operator evidence. A
// manual or unsigned installation may be separately reviewed under its own UID.
func ResolveAccessTemplate(ctx context.Context, client *Client, operatorNamespace, registrationUID string, tmpl *unstructured.Unstructured, image, dataRoot string) (AccessTemplate, error) {
	result := AccessTemplate{Definitions: map[string]string{}, TemplateRoles: map[string]bool{}}
	if tmpl == nil || tmpl.GetUID() == "" || tmpl.GetDeletionTimestamp() != nil || registrationUID == "" {
		return result, nil
	}
	result.Identity = "installation:" + registrationUID + "/" + string(tmpl.GetUID())
	spec, ok, err := unstructured.NestedMap(tmpl.Object, "spec")
	if err != nil || !ok {
		return result, fmt.Errorf("missing or invalid effective template spec")
	}
	proofName := tmpl.GetAnnotations()[provenance.ProofAnnotation]
	owner := metav1.GetControllerOf(tmpl)
	if owner != nil && owner.Kind == "Module" && owner.APIVersion == "gameplane.local/v1alpha1" && proofName != "" {
		if operatorNamespace == "" || client == nil || client.Typed == nil {
			return result, fmt.Errorf("verified origin store unavailable")
		}
		cm, err := client.Typed.CoreV1().ConfigMaps(operatorNamespace).Get(ctx, proofName, metav1.GetOptions{})
		if err != nil && !apierrors.IsNotFound(err) {
			return result, fmt.Errorf("read verified module origin: %w", err)
		}
		if err == nil {
			var proof provenance.TemplateProof
			digest, err := provenance.SpecDigest(spec)
			if err != nil {
				return result, err
			}
			proofOwner := metav1.GetControllerOf(cm)
			if json.Unmarshal([]byte(cm.Data["proof.json"]), &proof) == nil && cm.Immutable != nil && *cm.Immutable && cm.DeletionTimestamp == nil &&
				proofOwner != nil && proofOwner.Kind == owner.Kind && proofOwner.APIVersion == owner.APIVersion && proofOwner.UID == owner.UID && proofOwner.Name == owner.Name &&
				proof.Name() == cm.Name && cm.Name == proofName && proof.SpecDigest == digest && proof.Bundle != "" && proof.TemplateUID == string(tmpl.GetUID()) &&
				proof.ModuleUID != "" && proof.ModuleUID == string(owner.UID) && strings.HasPrefix(proof.Identity, "oci:") {
				result.Identity = proof.Identity
			}
		}
	}
	findings, err := validator.ValidateAccessSpec(spec)
	if err != nil {
		return result, err
	}
	if len(findings) > 0 {
		return result, fmt.Errorf("invalid template permission declaration: %s", findings[0].Message)
	}
	result.Candidate, err = serveraccess.TemplateCandidate(result.Identity, spec, image, dataRoot)
	if err != nil {
		return result, err
	}
	for _, p := range result.Permissions {
		result.Definitions[p.ID] = p.Definition
	}
	for _, role := range result.Roles {
		result.TemplateRoles[serveraccess.TemplateRoleID(result.Identity, role.ID)] = true
	}
	return result, nil
}
