package handlers

import (
 "net/http"
 "slices"

 "github.com/GameplanePanel/gameplane/api/internal/kube"
 metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
 "k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

func (h modulesHandler) catalogContains(req *http.Request,source,name,version string)bool{
 src,err:=h.k.Dynamic.Resource(kube.GVRModuleSource).Get(req.Context(),source,metav1.GetOptions{})
 if err!=nil || src.GetDeletionTimestamp()!=nil{return false}
 entries,_,_:=unstructured.NestedSlice(src.Object,"status","modules")
 for _,item:=range entries {
  entry,ok:=item.(map[string]any);if !ok || entry["name"]!=name {continue}
  versions,_,_:=unstructured.NestedStringSlice(entry,"versions")
  latest,_,_:=unstructured.NestedString(entry,"latestVersion")
  return version=="" || version==latest || slices.Contains(versions,version)
 }
 return false
}
