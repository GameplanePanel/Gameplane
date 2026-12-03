package handlers

import (
 "context"
 "errors"
 "net/http"
 "slices"

 "github.com/GameplanePanel/gameplane/api/internal/access"
 "github.com/GameplanePanel/gameplane/api/internal/auth"
 "github.com/GameplanePanel/gameplane/api/internal/db"
 "github.com/GameplanePanel/gameplane/api/internal/kube"
 "github.com/GameplanePanel/gameplane/api/internal/rbac"
 "github.com/GameplanePanel/gameplane/api/internal/scope"
 metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
 "k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

func readTargetSelections(ctx context.Context,q db.Reader,role string)(map[string][]string,error){
 rows,err:=q.QueryContext(ctx,"SELECT permission,target_uid FROM workload_permission_targets WHERE role_name=? ORDER BY permission,target_uid",role)
 if err!=nil {return nil,err}
 defer func(){_=rows.Close()}()
 out:=map[string][]string{}
 for rows.Next(){var key,uid string;if err:=rows.Scan(&key,&uid);err!=nil{return nil,err};out[key]=append(out[key],uid)}
 return out,rows.Err()
}

func validateWorkloadSelections(role workloadRole) error {
 for key:=range role.Selections {if (key!="templates:use" && key!="destinations:use") || !slices.Contains(role.Permissions,key){return errScopeEligibility}}
 for _,key:=range role.Permissions {
  if key=="templates:use" || key=="destinations:use" {
   def,_:=rbac.LookupFleetPermission(key)
   if err:=def.Selection.Validate(role.Selections[key]);err!=nil{return errScopeEligibility}
  }
 }
 return nil
}

func hasSelectedTarget(grants []auth.WorkloadGrants,verified map[scope.WorkloadIdentity]bool,target scope.WorkloadIdentity,key,uid string)bool{
 for _,g:=range grants {
  if verified[g.Scope] && g.Scope.Covers(target) && uid!="" && slices.Contains(g.Selections[key],uid){return true}
 }
 return false
}

// A matching persisted registration and namespace generation is required on
// each decision. A broad template reader can select any live template at
// that placement, while a narrow user can select only reviewed object UIDs.
func selectedUIDs(ctx context.Context,rt *access.Runtime,u *auth.User,cl,ns,key string)(map[string]bool,error){
 selected:=map[string]bool{}
 if rt==nil || !u.Can(key,true,cl,ns) {return selected,nil}
 target,err:=rt.Registry.ResolveWorkloadScope(ctx,cl,ns)
 if err!=nil {return nil,err}
 grants,err:=auth.ReadWorkloadGrants(ctx,rt.Store.DB,u.ID); if err!=nil {return nil,err}
 for _,g:=range grants {
  if g.Scope.Covers(target) {for _,uid:=range g.Selections[key]{selected[uid]=true}}
 }
 return selected,nil
}

func permitProvision(req *http.Request,k *kube.Client,ns string,obj *unstructured.Unstructured) error {
 rt:=access.RuntimeFrom(req.Context())
 if rt==nil {return nil}
 u:=auth.UserFromContext(req.Context())
 cl:=scope.RequestedCluster(req)
 if !rbac.InfrastructureAllowed(u,cl,ns,"servers:create","servers:write"){return errScopeDenied}
 name,_,_:=unstructured.NestedString(obj.Object,"spec","templateRef","name")
 if name=="" {return errors.New("a template is required")}
 tmpl,err:=k.Dynamic.Resource(kube.GVRs["templates"]).Get(req.Context(),name,metav1.GetOptions{});if err!=nil || tmpl.GetDeletionTimestamp()!=nil{return errScopeDenied}
 if !u.Can("templates:read",true,cl,""){
  uids,err:=selectedUIDs(req.Context(),rt,u,cl,ns,"templates:use");if err!=nil{return err}
  if !uids[string(tmpl.GetUID())]{return errScopeDenied}
 }
 if !u.Can("servers:write",true,cl,ns){
  spec,_,_:=unstructured.NestedMap(obj.Object,"spec")
  for field:=range spec {
   switch field {case "name","description","templateRef","version","config","storage","networking","resources","security":default:return errScopeDenied}
  }
  // Workload-owned metadata on a new server comes from the API/operator.
  if len(obj.GetLabels())!=0 || len(obj.GetAnnotations())!=0{return errScopeDenied}
 }
 return nil
}

func placementTemplate(obj unstructured.Unstructured) unstructured.Unstructured {
 spec:=map[string]any{}
 for _,key:=range []string{"displayName","game","description","categories","version","icon","ports","resources","storage"}{
  if v,found,_:=unstructured.NestedFieldCopy(obj.Object,"spec",key);found {spec[key]=v}
 }
 for _,group:=range []struct{key string;fields []string}{
  {"versions",[]string{"id","displayName","loader"}},
  {"configSchema",[]string{"key","type","label","description","required","min","max","options","placeholder"}},
 }{
  entries,found,_:=unstructured.NestedSlice(obj.Object,"spec",group.key); if !found {continue}
  out:=[]any{}
  for _,entry:=range entries {
   item,ok:=entry.(map[string]any);if !ok{continue}
   row:=map[string]any{}
   for _,field:=range group.fields {if v,ok:=item[field];ok {row[field]=v}}
   if group.key=="configSchema" && item["type"]!="password" {if v,ok:=item["default"];ok {row["default"]=v}}
   out=append(out,row)
  }
  spec[group.key]=out
 }
 return unstructured.Unstructured{Object:map[string]any{"apiVersion":obj.GetAPIVersion(),"kind":obj.GetKind(),"metadata":map[string]any{"name":obj.GetName(),"uid":string(obj.GetUID())},"spec":spec}}
}
