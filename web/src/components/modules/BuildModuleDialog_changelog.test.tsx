import { describe, expect, it } from "vitest";
import { http, HttpResponse } from "msw";
import { fireEvent, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { firstChangelog } from "@/lib/moduleChangelog";
import { renderWithQuery } from "@/test/render";
import { server } from "@/test/server";
import { BuildModuleDialog } from "./BuildModuleDialog";

const moduleYaml = "name: my-game\nversion: 1.0.0\n";

function builder() {
  const validated: { changelogYaml?: string }[] = [];
  const exported: { changelogYaml?: string }[] = [];
  server.use(
    http.post("/modules/builder/scaffold", () => HttpResponse.json({ moduleYaml, templateYaml: "kind: GameTemplate\n", readmeMd: "# My game\n" })),
    http.post<never, { changelogYaml?: string }>("/modules/builder/validate", async ({ request }) => {
      validated.push(await request.json());
      return HttpResponse.json({ clean: true, errorCount: 0, warningCount: 0, findings: [] });
    }),
    http.post("/modules/builder/preview", () => HttpResponse.json({ resolvedImage: "", effectiveEnv: [], computedConfig: {}, ports: [], storage: { size: "", mountPath: "" } })),
    http.post<never, { changelogYaml?: string }>("/modules/builder/export", async ({ request }) => {
      exported.push(await request.json());
      return HttpResponse.json({ installed: true, moduleName: "my-game" }, { status: 201 });
    }),
  );
  renderWithQuery(<BuildModuleDialog open onOpenChange={() => undefined} sources={["uploads"]} />);
  return { validated, exported, user: userEvent.setup() };
}

async function review(user: ReturnType<typeof userEvent.setup>) {
  await screen.findByText("SteamCMD Dedicated Server");
  await user.type(screen.getByPlaceholderText("e.g. cs2-match"), "my-game");
  await user.click(screen.getByRole("button", { name: /Continue to Container & Ports/ }));
  await user.click(await screen.findByRole("button", { name: /Continue to Review & Export/ }));
  await screen.findByText("Module Validated Cleanly");
}

describe("BuildModuleDialog release note", () => {
  it("checks and installs the typed note with its important mark", async () => {
    const { validated, exported, user } = builder();
    const text = 'Copy "world" first.\n\n- then: start';
    fireEvent.change(screen.getByLabelText("Release note for version 1.0.0"), { target: { value: text } });
    await user.click(screen.getByRole("checkbox", { name: /^Important:/ }));
    await review(user);
    const expected = firstChangelog(moduleYaml, text, true);
    expect(expected).toContain("important: true");
    expect(expected).toContain(JSON.stringify(text));
    expect(validated.map((v) => v.changelogYaml)).toEqual([expected]);
    await user.click(screen.getByRole("button", { name: /Install to Cluster/ }));
    await waitFor(() => expect(exported.map((e) => e.changelogYaml)).toEqual([expected]));
  });

  it("starts with a first note, and follows the version in module.yaml", async () => {
    const { validated, user } = builder();
    expect(screen.getByLabelText("Release note for version 1.0.0")).toHaveValue("First version of this module.");
    await review(user);
    fireEvent.change(screen.getByLabelText("Module definition source"), { target: { value: 'version: "1.2.0" # next\n' } });
    await waitFor(() => expect(validated).toHaveLength(2));
    expect(validated[0].changelogYaml).toContain('version: "1.0.0"');
    expect(validated[1].changelogYaml).toContain('version: "1.2.0"');
    expect(validated[1].changelogYaml).not.toContain("important");
  });

  it("writes no file without a note or a version", () => {
    expect(firstChangelog(moduleYaml, "  \n", true)).toBeUndefined();
    expect(firstChangelog("name: x\n", "note", false)).toBeUndefined();
  });
});
