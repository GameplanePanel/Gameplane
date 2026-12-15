import { describe, expect, it } from "vitest";
import { makeTemplate } from "@/test/factories";
import { controlledTemplate, plainLaunchArguments } from "./contentConfig";
import { validateConfig } from "./validation";

describe("configuration fields managed through content actions", () => {
  it("derives controls from the actual environment, ignoring hints supplied by the template", () => {
    const source = makeTemplate({spec:{
      capabilities:{mods:{
        idList:{env:"MOD_LIST"},
        registry:{providers:[{provider:"modrinth",modpacks:{
          refEnv:"PACK",versionEnv:"VERSION",apiKeyEnv:"API_KEY",env:[{name:"EXTRA"}],
        }}]},
      }},
      configSchema:[
        {name:"mods",envName:"MOD_LIST",type:"string",contentControl:"appendMods"},
        {name:"PACK",type:"string"},
        {name:"version",envName:"VERSION",type:"string"},
        {name:"api",envName:"API_KEY",type:"password",default:"secret"},
        {name:"EXTRA",type:"enum"},
        {name:"file",envName:"MOD_LIST",target:"file",type:"string"},
        {name:"ordinary",type:"string",contentControl:"protected"},
      ],
    }});
    const fields = controlledTemplate(source,false).spec.configSchema!;
    expect(fields.map(f=>f.contentControl)).toEqual(["mods","modpack","modpack","protected","modpack",undefined,undefined]);
    expect(fields[3].default).toBeUndefined();
    expect(source.spec.configSchema?.[0].contentControl).toBe("appendMods");
    expect(source.spec.configSchema?.[3].default).toBe("secret");
  });

  it("uses only the placement projection for limited templates and refuses unknown hints", () => {
    const template = makeTemplate({spec:{configSchema:[
      {name:"workshop",type:"string",required:true,contentControl:"modpack"},
      {name:"args",type:"string",contentControl:"appendMods",default:"-server"},
      {name:"port",type:"int"},
      {name:"other",type:"string",contentControl:"future" as "mods"},
    ]}});
    const fields = controlledTemplate(template,true).spec.configSchema!;
    expect(fields.map(f=>f.contentControl)).toEqual(["modpack","appendMods",undefined,"protected"]);
    expect(fields[1].default).toBe("-server");
    expect(validateConfig(fields,{})).toEqual([]);
    expect(validateConfig(fields,{args:"-mods=1"})[0]?.name).toBe("args");
    expect(validateConfig(fields,{workshop:"custom"})[0]?.name).toBe("workshop");
    expect(controlledTemplate(template,undefined).spec.configSchema?.every(f=>f.contentControl==="protected")).toBe(true);
  });

  it("protects overlapping fields and supports plain arguments only for the exact append format", () => {
    const fields = (format:string, overlap = false) => controlledTemplate(makeTemplate({spec:{
      capabilities:{mods:{
        idList:{env:"START",mode:"append",format},
        registry:{providers:[{provider:"modrinth",modpacks:{refEnv:overlap ? "START" : "PACK"}}]},
      }},
      configSchema:[{name:"START",type:"string"}],
    }}),false).spec.configSchema!;
    expect(fields(" -mods={{ids}}")[0].contentControl).toBe("appendMods");
    expect(fields(" -mods={{ids}}",true)[0].contentControl).toBe("protected");
    expect(fields("-mods={{ids}}")[0].contentControl).toBe("protected");
  });

  it.each(["-NoBattlEye -Map=TheIsland?port=7777", "map:+1,2.3/foo_bar", ""])("allows plain arguments %j", (value)=>{
    expect(plainLaunchArguments(value)).toBe(true);
  });
  it.each(["-mods=9", " -M_O.D S=", "-mOdS", "x\targ", "line\n", "a$VAR", "a\\b", "a%20b", "aé"])("rejects unsafe arguments %j", (value)=>{
    expect(plainLaunchArguments(value)).toBe(false);
  });
});
