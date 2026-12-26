package handlers

import (
	"encoding/json"
	"math"
	"strconv"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/apimachinery/pkg/api/validate/content"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/util/validation"
	kubejson "sigs.k8s.io/json"
)

// Typed and generic writes use the same value checks as the field preview.
// A null value clears the override and restores the template's setting.
func validResourceSetting(field string, value any) bool {
	switch field {
	case "requests.cpu", "requests.memory", "limits.cpu", "limits.memory", "storage.size", "storage.storageClassName":
	default:
		return false
	}
	if value == nil {
		return true
	}
	if field == "storage.storageClassName" {
		name, ok := value.(string)
		return ok && (name == "" || len(validation.IsDNS1123Subdomain(name)) == 0)
	}
	q, ok := settingQuantity(value)
	if !ok || q.Sign() < 0 {
		return false
	}
	switch field {
	case "requests.cpu", "limits.cpu":
		return q.CmpInt64(math.MaxInt64/1000) <= 0 && q.Cmp(*resource.NewMilliQuantity(q.MilliValue(), resource.DecimalSI)) == 0
	case "requests.memory", "limits.memory", "storage.size":
		n, exact := storageQuantityBytes(q)
		return exact && (field != "storage.size" || n > 0)
	}
	return false
}

func settingQuantity(value any) (resource.Quantity, bool) {
	var text string
	switch v := value.(type) {
	case string:
		text = v
	case int64:
		text = strconv.FormatInt(v, 10)
	case float64:
		text = strconv.FormatFloat(v, 'g', -1, 64)
	default:
		return resource.Quantity{}, false
	}
	q, err := resource.ParseQuantity(text)
	return q, err == nil
}

// Compare the merged values so both sides can be increased in one update.
func withinResourceLimits(obj, tmpl *unstructured.Unstructured) bool {
	// The operator merges by resource name. Clearing an override restores
	// the corresponding template value, even when the other side is set.
	effective := func(group, key string) (any, bool) {
		for _, source := range []*unstructured.Unstructured{obj, tmpl} {
			if source == nil {
				continue
			}
			value, found, err := unstructured.NestedFieldNoCopy(source.Object, "spec", "resources", group, key)
			if err != nil {
				return nil, true
			}
			if found && value != nil {
				return value, true
			}
		}
		return nil, false
	}
	for _, key := range []string{"cpu", "memory"} {
		request, hasRequest := effective("requests", key)
		limit, hasLimit := effective("limits", key)
		if hasRequest && hasLimit {
			minimum, reqOK := settingQuantity(request)
			maximum, limOK := settingQuantity(limit)
			if !reqOK || !limOK || minimum.Cmp(maximum) > 0 {
				return false
			}
		}
	}
	return true
}

func validPlacementSetting(field string, value any) bool {
	if field != "nodeSelector" && field != "tolerations" && field != "affinity" {
		return false
	}
	if value == nil {
		return true
	}
	raw, err := json.Marshal(value)
	if err != nil {
		return false
	}
	decode := func(dst any) bool {
		errors, err := kubejson.UnmarshalStrict(raw, dst)
		return err == nil && len(errors) == 0 && !nestedPlacementNull(value)
	}
	switch field {
	case "nodeSelector":
		var labels map[string]*string
		if !decode(&labels) || len(labels) > 32 {
			return false
		}
		for key, val := range labels {
			if val == nil || len(content.IsLabelKey(key)) != 0 || len(content.IsLabelValue(*val)) != 0 {
				return false
			}
		}
	case "tolerations":
		var terms []corev1.Toleration
		if !decode(&terms) {
			return false
		}
		for _, t := range terms {
			if !validToleration(t) {
				return false
			}
		}
	case "affinity":
		var a corev1.Affinity
		return decode(&a) && validAffinity(a)
	default:
		return false
	}
	return true
}

// JSON null inside a list of structs otherwise becomes its Go zero value.
func nestedPlacementNull(value any) bool {
	switch row := value.(type) {
	case nil:
		return true
	case []any:
		for _, v := range row {
			if nestedPlacementNull(v) {
				return true
			}
		}
	case map[string]any:
		for _, v := range row {
			if nestedPlacementNull(v) {
				return true
			}
		}
	}
	return false
}

func validToleration(t corev1.Toleration) bool {
	if t.Key != "" && len(content.IsLabelKey(t.Key)) != 0 || t.TolerationSeconds != nil && t.Effect != corev1.TaintEffectNoExecute {
		return false
	}
	switch t.Effect {
	case "", corev1.TaintEffectNoExecute, corev1.TaintEffectPreferNoSchedule, corev1.TaintEffectNoSchedule:
	default:
		return false
	}
	switch t.Operator {
	case corev1.TolerationOpExists:
		return t.Value == ""
	case "", corev1.TolerationOpEqual:
		return t.Key != "" && len(content.IsLabelValue(t.Value)) == 0
	case corev1.TolerationOpGt, corev1.TolerationOpLt:
		_, err := strconv.ParseInt(t.Value, 10, 64)
		return t.Key != "" && err == nil && len(content.IsLabelValue(t.Value)) == 0
	}
	return false
}

func validNodeTerm(term corev1.NodeSelectorTerm) bool {
	for _, expr := range term.MatchExpressions {
		if _, err := storageNodeRequirement(expr, nil); err != nil {
			return false
		}
	}
	for _, f := range term.MatchFields {
		if f.Key != "metadata.name" || len(f.Values) != 1 || len(validation.IsDNS1123Subdomain(f.Values[0])) != 0 ||
			(f.Operator != corev1.NodeSelectorOpIn && f.Operator != corev1.NodeSelectorOpNotIn) {
			return false
		}
	}
	return true
}

func validAffinity(a corev1.Affinity) bool {
	if node := a.NodeAffinity; node != nil {
		if required := node.RequiredDuringSchedulingIgnoredDuringExecution; required != nil {
			if len(required.NodeSelectorTerms) == 0 {
				return false
			}
			for _, term := range required.NodeSelectorTerms {
				if !validNodeTerm(term) {
					return false
				}
			}
		}
		for _, term := range node.PreferredDuringSchedulingIgnoredDuringExecution {
			if term.Weight < 1 || term.Weight > 100 || !validNodeTerm(term.Preference) {
				return false
			}
		}
	}
	if p := a.PodAffinity; p != nil && !validPodTerms(p.RequiredDuringSchedulingIgnoredDuringExecution, p.PreferredDuringSchedulingIgnoredDuringExecution) {
		return false
	}
	p := a.PodAntiAffinity
	return p == nil || validPodTerms(p.RequiredDuringSchedulingIgnoredDuringExecution, p.PreferredDuringSchedulingIgnoredDuringExecution)
}

func validPodTerms(required []corev1.PodAffinityTerm, preferred []corev1.WeightedPodAffinityTerm) bool {
	for _, p := range preferred {
		if p.Weight < 1 || p.Weight > 100 {
			return false
		}
		required = append(required, p.PodAffinityTerm)
	}
	for _, term := range required {
		if len(content.IsLabelKey(term.TopologyKey)) != 0 {
			return false
		}
		for _, ns := range term.Namespaces {
			if len(validation.IsDNS1123Label(ns)) != 0 {
				return false
			}
		}
		for _, sel := range []*metav1.LabelSelector{term.LabelSelector, term.NamespaceSelector} {
			if _, err := metav1.LabelSelectorAsSelector(sel); err != nil {
				return false
			}
		}
		used := map[string]bool{}
		if term.LabelSelector != nil {
			for key := range term.LabelSelector.MatchLabels {
				used[key] = true
			}
			for _, row := range term.LabelSelector.MatchExpressions {
				used[row.Key] = true
			}
		}
		for _, keys := range [][]string{term.MatchLabelKeys, term.MismatchLabelKeys} {
			for _, key := range keys {
				if term.LabelSelector == nil || used[key] || len(content.IsLabelKey(key)) != 0 {
					return false
				}
				used[key] = true
			}
		}
	}
	return true
}
