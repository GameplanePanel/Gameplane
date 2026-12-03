package handlers

import (
	"net/http"
	"net/url"
	"slices"

	"github.com/GameplanePanel/gameplane/api/internal/kube"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

func publicModuleSource(src *unstructured.Unstructured)*unstructured.Unstructured {
	obj:=src.DeepCopy();obj.SetAnnotations(nil);obj.SetManagedFields(nil)
	for _,backend:=range []string{"oci","git","http"} {
		raw,_,_:=unstructured.NestedString(obj.Object,"spec",backend,"url")
		if raw==""{continue}
		v,err:=url.Parse(raw)
		if err!=nil {unstructured.RemoveNestedField(obj.Object,"spec",backend,"url");continue}
		v.User=nil;v.RawQuery="";v.ForceQuery=false;v.Fragment=""
		_=unstructured.SetNestedField(obj.Object,v.String(),"spec",backend,"url")
	}
	unstructured.RemoveNestedField(obj.Object,"status","conditions")
	unstructured.RemoveNestedField(obj.Object,"status","lastError")
	return obj
}

func (h modulesHandler) catalogContains(req *http.Request, source, name, version string) bool {
	src, err := h.k.Dynamic.Resource(kube.GVRModuleSource).Get(req.Context(), source, metav1.GetOptions{})
	if err != nil || src.GetDeletionTimestamp() != nil {
		return false
	}
	entries, _, _ := unstructured.NestedSlice(src.Object, "status", "modules")
	for _, item := range entries {
		entry, ok := item.(map[string]any)
		if !ok || entry["name"] != name {
			continue
		}
		versions, _, _ := unstructured.NestedStringSlice(entry, "versions")
		latest, _, _ := unstructured.NestedString(entry, "latestVersion")
		return version == "" || version == latest || slices.Contains(versions, version)
	}
	return false
}
