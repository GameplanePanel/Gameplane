import { describe, expect, it, vi } from "vitest";
import type { ReactNode } from "react";
import { render, screen } from "@testing-library/react";
import { SettingsNav } from "./SettingsNav";
import { UserSettingsNav } from "./UserSettingsNav";

vi.mock("@tanstack/react-router", () => ({
  Link: ({ children, to, ...rest }: { children: ReactNode; to: string } & Record<string, unknown>) => (
    <a href={to} {...rest}>{children}</a>
  ),
}));

describe("SettingsNav", () => {
  it("lists the panel sections and no personal page", () => {
    render(<SettingsNav active="general" onSelect={() => undefined} showAdminSections showModuleSources showThemeSources />);
    for (const label of ["General", "Authentication", "Module sources", "Mod registries", "Notifications", "Telemetry", "Updates", "About"]) {
      expect(screen.getByRole("button", { name: label })).toBeInTheDocument();
    }
    expect(screen.getByRole("button", { name: "General" })).toHaveAttribute("aria-current", "page");
    expect(screen.getAllByRole("link").map((link) => link.textContent)).toEqual(["Theme sources"]);
    expect(screen.getByRole("link", { name: "Theme sources" })).toHaveAttribute("href", "/admin/theme-sources");
  });

  it("requires a workload source view for the Module sources link", () => {
    render(<SettingsNav active="general" onSelect={() => undefined} showAdminSections />);
    expect(screen.queryByRole("button", {name:"Module sources"})).toBeNull();
  });

  it("shows only Theme sources to someone who may manage nothing else", () => {
    render(<SettingsNav active="themeSources" onSelect={() => undefined} showAdminSections={false} showThemeSources />);
    expect(screen.getByRole("link", { name: "Theme sources" })).toHaveAttribute("aria-current", "page");
    expect(screen.queryByRole("button")).not.toBeInTheDocument();
  });
});

describe("UserSettingsNav", () => {
  it("lists the personal pages only, with the open one marked", () => {
    render(<UserSettingsNav active="sftp" />);
    expect(screen.getAllByRole("link").map((link) => [link.textContent, link.getAttribute("href")])).toEqual([
      ["Theme", "/settings/theme"],
      ["MCP tokens", "/settings/mcp-tokens"],
      ["SFTP", "/settings/sftp"],
    ]);
    expect(screen.getByRole("link", { current: "page" })).toHaveTextContent("SFTP");
    expect(screen.queryByRole("button")).not.toBeInTheDocument();
  });
});
