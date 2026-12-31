// Settings nav: the "DNS zones" entry (spec 046, T059).
import { describe, expect, it, vi } from "vitest";
import type { ReactNode } from "react";
import { render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { SettingsNav } from "./SettingsNav";

vi.mock("@tanstack/react-router", () => ({
  Link: ({ children, to, ...rest }: { children: ReactNode; to: string } & Record<string, unknown>) => (
    <a href={to} {...rest}>{children}</a>
  ),
}));

describe("SettingsNav DNS zones", () => {
  it("lists DNS zones after Mod registries and reports its key", async () => {
    const onSelect = vi.fn();
    render(<SettingsNav active="dnsZones" onSelect={onSelect} showAdminSections />);
    const group = within(screen.getByRole("navigation", { name: "Settings sections" }));
    const registries = group.getByRole("button", { name: "Mod registries" });
    const dns = group.getByRole("button", { name: "DNS zones" });
    expect(registries.compareDocumentPosition(dns) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    expect(dns).toHaveAttribute("aria-current", "page");
    await userEvent.click(group.getByRole("button", { name: "General" }));
    await userEvent.click(dns);
    expect(onSelect).toHaveBeenLastCalledWith("dnsZones");
  });

  it("hides DNS zones from users without the admin sections", () => {
    render(<SettingsNav active="themeSources" onSelect={() => undefined} showAdminSections={false} />);
    expect(screen.queryByRole("button", { name: "DNS zones" })).toBeNull();
  });
});
