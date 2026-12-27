import { http, HttpResponse } from "msw";
import { makeTemplate } from "./factories";
import { describe, expect, it } from "vitest";
import { buildScreenshotHandlers, handlers } from "./handlers";
import { server } from "./server";

describe("browser projection fixtures", () => {
  it.each(["alpha","mc-survival"])("supports the detail tabs for %s without a live API", async name => {
    server.resetHandlers(...(name === "alpha" ? handlers : buildScreenshotHandlers()));
    const path = "/servers/"+name;
    expect((await fetch(path+":collaborators?namespace=gameplane-games", {method:"PUT"})).status).toBe(410);
    const scope = new URLSearchParams({namespace:"gameplane-games"});
    const access = await (await fetch(path+"/access?"+scope)).json();
    const {uid} = access.target;
    expect(uid).toBeTruthy();
    const get = async (url:string) => {
      const response = await fetch(url);
      expect(response.status).toBe(200);
      return response.json();
    };
    expect(await get(path+"/players/operators?"+scope)).toEqual([]);
    expect(await get(path+"/mods/registry/providers?"+scope)).toEqual(expect.any(Array));
    expect(await get(path+"/modpack?"+scope)).toMatchObject({active:null,backupAvailable:false});
    expect(await get("/access/review")).toMatchObject({items:[],people:0});
    expect(await get("/admin/telemetry/notice")).toEqual({pending:false});
    expect(await get("/admin/telemetry")).toMatchObject({consent:{basic:false,extended:false}});
    expect(await get("/security-settings?preview=disable")).toMatchObject({
      cluster:"local",allowRootOverrides:false,present:true,canEnable:true,policyVersion:"local-1",
    });
    const policy = "/security-settings?cluster=test-policy";
    const version = "X-Gameplane-Policy-Version";
    const enabled = await fetch(policy,{
      method:"PUT",headers:{[version]:"test-policy-1"},body:JSON.stringify({allowRootOverrides:true}),
    });
    expect(await enabled.json()).toMatchObject({allowRootOverrides:true,policyVersion:"test-policy-2"});
    expect((await fetch(policy,{headers:{[version]:"test-policy-1"}})).status).toBe(412);
    expect(await get(policy+"&preview=disable")).toMatchObject({restartImpact:{visibleServers:0,partial:false}});
    expect(await get("/roles")).toContainEqual(expect.objectContaining({
      name:"@assigned-servers-only",builtin:true,transferable:true,permissions:[],editable:false,deletable:false,
    }));
    expect(await get("/users/me/themes")).toEqual([]);
    expect(await get("/admin/registries/curseforge/share")).toEqual({share:false,managedKey:false,keySource:""});
    scope.set("expectedUid",uid);
    expect(await get(path+"/settings/security?"+scope)).toMatchObject({
      uid,fields:{runAsUser:null},controls:{runAsUser:{kind:"security-id",editable:true}},
    });
    expect(await get(path+"/settings/version?"+scope)).toMatchObject({
      uid,fields:{templateRollout:null},controls:{templateRollout:{kind:"json",editable:true}},
    });
    scope.set("projection","references");
    expect(await get(path+"/access/recovery-options?"+scope)).toEqual([{name:"default",uid:"default-uid",approved:true}]);
    scope.set("expectedUid","replacement");
    expect((await fetch(path+"/settings/security?"+scope)).status).toBe(409);
    expect((await fetch(path+"/settings/version?"+scope)).status).toBe(409);
  });

  it("projects version selectors without launch credentials and refuses missing grants", async () => {
    server.resetHandlers(...handlers);
    const path = "/servers/alpha";
    const {target} = await (await fetch(path+"/access?namespace=gameplane-games")).json();
    const url = path+"/settings/version?namespace=gameplane-games&expectedUid="+encodeURIComponent(target.uid);
    const env = [{name:"PASSWORD",value:"private"}];
    server.use(http.get(path+"/template",()=>HttpResponse.json(makeTemplate({spec:{
      versions:[{id:"1.21",displayName:"1.21",image:"registry.private/app:v1",env}],
      customVersion:{
        pattern:"^[0-9.]+$",loaders:[{loader:"vanilla",displayName:"Vanilla",env}],
        images:[{image:"registry.private/app:v2"}],
      },
    }}))));
    const response = await fetch(url);
    expect(response.status).toBe(200);
    const {controls} = await response.json();
    expect(controls.version.editable).toBe(true);
    expect(controls.version.versionChoices).toEqual({
      versions:[{id:"1.21",displayName:"1.21"}],
      customVersion:{
        selectionOnly:true,pattern:"^[0-9.]+$",loaders:[{loader:"vanilla",displayName:"Vanilla"}],
        images:[{runtimeTag:"v2"}],
      },
    });
    server.use(http.get(path+"/access",()=>HttpResponse.json({target,availableActions:["settings.version.edit"]})));
    expect((await fetch(url)).status).toBe(403);
  });
});
