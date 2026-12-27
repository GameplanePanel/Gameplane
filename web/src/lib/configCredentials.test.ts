import { describe, expect, it } from "vitest";
import { makeServer, makeTemplate } from "@/test/factories";
import { credentialEnvironment, reservedEnvironmentSecrets } from "./configCredentials";
import { jvmStartup } from "./jvmStartup";
import { englishIntl } from "./i18n/format";

describe("template credentials in the full settings editor", () => {
  it("includes service names and both previous and edited recipient references", () => {
    const gs = makeServer({ spec:{
      networking:{tunnel:{provider:"frp",credentialsSecretRef:{name:"tunnel-secret"}}},
      backupPolicy:{schedule:"0 0 * * *",repoRef:{name:"old-repo",key:"key"}},
    }});
    const next = makeServer({spec:{
      networking:{tunnel:{provider:"playit",credentialsSecretRef:{name:"other-tunnel"}}},
      backupPolicy:{schedule:"0 0 * * *",repoRef:{name:"new-repo",key:"key"}},
    }});
    const template = makeTemplate({spec:{
      rcon:{passwordSecretRef:{name:"console",key:"auth"}},
      capabilities:{mods:{registry:{
        credentialsSecretRef:{name:"legacy-registry"},
        providers:[{provider:"curseforge",credentialsSecretRef:{name:"registry"}}],
      }}},
    }});
    const names = reservedEnvironmentSecrets(gs,next,template);
    for (const name of ["gameplane-sftp-host-key","gameplane-agent-ca","alpha-tunnel-auth","alpha-agent-tls",
      "alpha-rcon","alpha-config","alpha-files","alpha-curseforge-key","tunnel-secret","other-tunnel",
      "old-repo","new-repo","console","legacy-registry","registry"]) expect(names.has(name),name).toBe(true);
    expect(names.has("my-app-key")).toBe(false);
  });

  it("keeps raw password variables and provider API keys out of JVM and ordinary environment displays", () => {
    const template = makeTemplate({spec:{
      game:"minecraft-java", image:"itzg/minecraft-server",
      rcon:{passwordEnv:"MAX_MEMORY"}, configSchema:[
        {name:"INIT_MEMORY",type:"string",default:"1G"},
        {name:"secret",type:"password",envName:"SECRET"},
        {name:"passwordFile",type:"password",target:"file",envName:"FILE"},
      ],
      capabilities:{mods:{registry:{providers:[
        {provider:"curseforge",modpacks:{apiKeyEnv:"KEY"}},
      ]}}},
    }});
    expect(credentialEnvironment(template)).toEqual(new Set(["MAX_MEMORY","SECRET","KEY"]));
    const gs = makeServer({spec:{env:[{name:"MAX_MEMORY",value:"4321M"}]}});
    const jvm = jvmStartup(template,gs,englishIntl);
    expect(jvm.flags).toContain("-Xms1G");
    expect(jvm.flags).not.toContain("-Xmx4321M");
    expect(jvm.errors).toEqual([]);
  });
});
