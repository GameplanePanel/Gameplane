package handlers

import(
 "encoding/json"
 "net/http"
 "net/http/httptest"
 "strconv"
 "testing"

 "github.com/GameplanePanel/gameplane/api/internal/access"
 "github.com/GameplanePanel/gameplane/api/internal/audit"
 "github.com/GameplanePanel/gameplane/api/internal/auth"
 "github.com/GameplanePanel/gameplane/api/internal/kube"
 "github.com/GameplanePanel/gameplane/api/internal/scope"
 metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
 "k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

func TestProvisionerUsesOnlyReviewedTemplateUID(t *testing.T) {
 store:=newTestStore(t);reg:=bindingTestRegistry();admin:=bindingTestAdmin(t,store)
 router,sessions:=bindingTestRouter(t,store,admin,reg)
 ns:=scope.DefaultNamespace;query:="?cluster=remote&namespace="+ns
 k,_:=reg.Get("remote")
 tmpl:=newTemplateObj("approved",nil,nil);tmpl.SetUID("approved-uid")
 if _,err:=k.Dynamic.Resource(kube.GVRs["templates"]).Create(t.Context(),tmpl,metav1.CreateOptions{});err!=nil{t.Fatal(err)}
 other:=tmpl.DeepCopy();other.SetName("unapproved");other.SetUID("other-uid")
 if _,err:=k.Dynamic.Resource(kube.GVRs["templates"]).Create(t.Context(),other,metav1.CreateOptions{});err!=nil{t.Fatal(err)}
 role:="provisioner";body:=map[string]any{"permissions":[]string{"servers:create","templates:use"},"selections":map[string][]string{"templates:use":{"approved-uid"}}}
 commitScopeRole(t,router,"create",role,query,body)
 user:=seedUser(t,store,"provisioner","", "")
 path:="/users/"+strconv.FormatInt(user,10)+"/bindings"
 if r:=remoteBindingRequest(t,router,http.MethodPost,path,addBindingReq{RoleName:role,Namespace:ns,Cluster:"remote"});r.Code!=201{t.Fatalf("binding %d %s",r.Code,r.Body)}
 perms,err:=sessions.LoadPerms(t.Context(),user);if err!=nil{t.Fatal(err)}
 ctx:=auth.WithUser(t.Context(),&auth.User{ID:user,Perms:perms});rt:=&access.Runtime{Registry:reg,Store:store};ctx=access.WithRuntime(ctx,rt)
 obj:=&unstructured.Unstructured{Object:map[string]any{"metadata":map[string]any{"name":"new"},"spec":map[string]any{"templateRef":map[string]any{"name":"approved"}}}}
 req:=httptest.NewRequestWithContext(ctx,http.MethodPost,"/servers"+query,nil)
 if err:=permitProvision(req,k,ns,obj);err!=nil{t.Fatal(err)}
 rr:=httptest.NewRecorder();(fleetHandler{reg:reg,store:store}).placements(rr,httptest.NewRequestWithContext(ctx,http.MethodGet,"/fleet/placements"+query,nil))
 var result fleetResult[fleetPlacement];if err:=json.Unmarshal(rr.Body.Bytes(),&result);err!=nil||len(result.Items)!=1 || len(result.Items[0].Templates)!=1 || result.Items[0].Templates[0].GetName()!="approved"{t.Fatalf("placement response %d %s",rr.Code,rr.Body)}
 _=unstructured.SetNestedField(obj.Object,"unapproved","spec","templateRef","name")
 if err:=permitProvision(req,k,ns,obj);err==nil{t.Fatal("unapproved template permitted")}
 _=unstructured.SetNestedField(obj.Object,"approved","spec","templateRef","name")
 tmpl.SetUID("replacement")
 if _,err:=k.Dynamic.Resource(kube.GVRs["templates"]).Update(ctx,tmpl,metav1.UpdateOptions{});err!=nil{t.Fatal(err)}
 if err:=permitProvision(req,k,ns,obj);err==nil{t.Fatal("replacement template permitted")}
}

func TestScopeAuditFiltersBeforeTotalAndPage(t *testing.T){
 store:=newTestStore(t);reg:=bindingTestRegistry();person:=bindingTestAdmin(t,store);r,_:=bindingTestRouter(t,store,person,reg)
 write:=func(id scope.WorkloadIdentity,subject string){
  h:=audit.Middleware(audit.New(store))(http.HandlerFunc(func(w http.ResponseWriter,req *http.Request){audit.Attribute(req.Context(),id,"example",subject);w.WriteHeader(204)}))
  h.ServeHTTP(httptest.NewRecorder(),httptest.NewRequest(http.MethodPost,"/synthetic",nil))
 }
 id,err:=reg.ResolveWorkloadScope(t.Context(),"remote",scope.DefaultNamespace);if err!=nil{t.Fatal(err)}
 write(id,"match");other:=id;other.NamespaceUID="recreated";write(other,"hidden");other=id;other.RegistrationUID="former-registration";write(other,"also-hidden");write(scope.WorkloadIdentity{},"unknown")
 rr:=rawBindingRequest(t,r,http.MethodGet,"/scope-audit?cluster=remote&namespace="+scope.DefaultNamespace+"&limit=1",nil)
 var page struct{Total int;Items []scopedAuditEvent}
 if err:=json.Unmarshal(rr.Body.Bytes(),&page);err!=nil || page.Total!=1 || len(page.Items)!=1 || page.Items[0].Subject!="match"{t.Fatalf("scope audit %d %s",rr.Code,rr.Body)}
}
