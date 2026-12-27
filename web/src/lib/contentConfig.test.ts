import { describe, expect, it } from "vitest";
import { makeTemplate } from "@/test/factories";
import { controlledTemplate, plainLaunchArguments } from "./contentConfig";
import { CONFIG_REDACTED_MARKER, maskPasswordConfig, validateConfig } from "./validation";

describe("configuration fields managed through content actions", () => {
  it("protects every RCON password alias while respecting exact casing and file destinations", () => {
    const source = makeTemplate({spec:{
      rcon:{passwordEnv:"RCON_PASS"},
      configSchema:[
        {name:"alias", envName:"RCON_PASS", type:"enum", enum:["private-default"], default:"private-default"},
        {name:"RCON_PASS", type:"string"},
        {name:"file", envName:"RCON_PASS", type:"string", target:"file"},
        {name:"rcon_pass", type:"string"},
        {name:"other",envName:"PRIVATE",type:"password"},
        {name:"sibling",envName:"PRIVATE",type:"string"},
        {name:"file-only",envName:"PUBLIC",type:"password",target:"file"},
        {name:"PUBLIC",type:"string"},
      ],
    }});
    const schema = controlledTemplate(source,false).spec.configSchema!;
    expect(schema.map(f=>f.type)).toEqual(["password","password","string","string","password","password","password","string"]);
    expect(schema[0].default).toBe(CONFIG_REDACTED_MARKER);
    expect(schema[0].enum).toBeUndefined();
    const masked = maskPasswordConfig(schema,{alias:"first",RCON_PASS:"second"});
    expect(JSON.stringify(masked)).not.toMatch(/first|second/);
    expect(source.spec.configSchema![0].type).toBe("enum");
  });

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
