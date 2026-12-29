import { describe, it, expect, vi } from "vitest";
import { render, screen, fireEvent } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { VersionSection } from "./Version";
import { makeServer, makeTemplate } from "@/test/factories";
import type { GameTemplate } from "@/types";

// Spec 050: the Custom version choice of Settings → Version.
function customTemplate(): GameTemplate {
  const tmpl = makeTemplate();
  tmpl.spec.versions = [
    { id: "1.21.4-paper", displayName: "1.21.4 · Paper", loader: "paper", gameVersion: "1.21.4", default: true },
  ];
  tmpl.spec.customVersion = {
    placeholder: "1.7.10",
    pattern: "^1\\.[0-9]{1,2}(\\.[0-9]{1,2})?$",
    versionEnv: "VERSION",
    loaders: [
      { loader: "forge", displayName: "Forge" },
      { loader: "fabric", displayName: "Fabric" },
    ],
    images: [
      { below: "1.17", image: "itzg/minecraft-server:java8-multiarch@sha256:aa" },
      { image: "itzg/minecraft-server:java21@sha256:bb" },
    ],
  };
  return tmpl;
}

describe("VersionSection custom version", () => {
  it("offers no Custom version choice when the template has no rule", () => {
    const tmpl = customTemplate();
    tmpl.spec.customVersion = undefined;
    render(<VersionSection draft={makeServer()} onChange={() => {}} template={tmpl} />);
    expect(screen.queryByRole("radio", { name: /Custom version/ })).not.toBeInTheDocument();
  });

  it("picking Custom version clears spec.version and starts with the first loader", async () => {
    const onChange = vi.fn();
    const draft = makeServer();
    draft.spec.version = "1.21.4-paper";
    render(<VersionSection draft={draft} onChange={onChange} template={customTemplate()} />);
    await userEvent.click(screen.getByRole("radio", { name: /Custom version/ }));
    const next = onChange.mock.calls.at(-1)![0];
    expect(next.spec.version).toBeUndefined();
    expect(next.spec.customVersion).toEqual({ version: "", loader: "forge" });
  });

  it("a server on a custom version shows the drawer filled, with the image it runs on", () => {
    const draft = makeServer();
    draft.spec.customVersion = { version: "1.7.10", loader: "forge" };
    render(<VersionSection draft={draft} onChange={() => {}} template={customTemplate()} />);
    expect(screen.getByRole("radio", { name: /Custom version/ })).toBeChecked();
    expect(screen.getByLabelText("Version")).toHaveValue("1.7.10");
    expect(screen.getByLabelText("Loader")).toHaveValue("forge");
    expect(screen.getByText(/on image java8-multiarch/)).toBeInTheDocument();
  });

  it("typing a version and changing the loader write spec.customVersion", () => {
    const onChange = vi.fn();
    const draft = makeServer();
    draft.spec.customVersion = { version: "", loader: "forge" };
    render(<VersionSection draft={draft} onChange={onChange} template={customTemplate()} />);
    fireEvent.change(screen.getByLabelText("Version"), { target: { value: "1.12.2" } });
    expect(onChange.mock.calls.at(-1)![0].spec.customVersion).toEqual({ version: "1.12.2", loader: "forge" });
    fireEvent.change(screen.getByLabelText("Loader"), { target: { value: "fabric" } });
    expect(onChange.mock.calls.at(-1)![0].spec.customVersion).toEqual({ version: "", loader: "fabric" });
  });

  it("shows the inline error for a version the pattern refuses", () => {
    const draft = makeServer();
    draft.spec.customVersion = { version: "1.7.x", loader: "forge" };
    render(<VersionSection draft={draft} onChange={() => {}} template={customTemplate()} />);
    expect(screen.getByText("Not a version this template accepts. Use a release like 1.7.10.")).toBeInTheDocument();
    expect(screen.getByLabelText("Version")).toHaveAttribute("aria-invalid", "true");
  });

  it("holds the world warning back until the typed version is one the template accepts", () => {
    const stored = makeServer({ spec: { version: "1.21.4-paper" } });
    const typed = (version: string) => makeServer({ spec: { customVersion: { version, loader: "forge" } } });
    const view = render(<VersionSection draft={typed("1.")} onChange={() => {}} template={customTemplate()} storedServer={stored} />);
    expect(screen.queryByText("This change can damage the world")).not.toBeInTheDocument();
    view.rerender(<VersionSection draft={typed("1.12.2")} onChange={() => {}} template={customTemplate()} storedServer={stored} />);
    expect(screen.getByText(/older game version/)).toBeInTheDocument();
  });

  it("picking a catalog entry clears spec.customVersion", async () => {
    const onChange = vi.fn();
    const draft = makeServer();
    draft.spec.customVersion = { version: "1.7.10", loader: "forge" };
    render(<VersionSection draft={draft} onChange={onChange} template={customTemplate()} />);
    await userEvent.click(screen.getByRole("radio", { name: /1\.21\.4 · Paper/ }));
    const next = onChange.mock.calls.at(-1)![0];
    expect(next.spec.version).toBe("1.21.4-paper");
    expect(next.spec.customVersion).toBeUndefined();
  });
});
