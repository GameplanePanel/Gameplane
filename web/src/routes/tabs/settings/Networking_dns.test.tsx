// Server settings > Networking, DNS part (spec 046, T060): the Publish to DNS
// switch writes spec.networking.dns.publish only when it is off, keeps the
// public mappings, and the DNS records card follows status.dns.
import { describe, expect, it, vi } from "vitest";
import type { ReactNode } from "react";
import { fireEvent, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { renderWithQuery } from "@/test/render";
import { makeServer } from "@/test/factories";
import type { GameServer } from "@/types";

vi.mock("@tanstack/react-router", () => ({
  Link: ({ children, to, params, search, ...rest }: { children: ReactNode; to: string; params?: Record<string, string>; search?: Record<string, string> } & Record<string, unknown>) => {
    let href = to;
    for (const [key, value] of Object.entries(params ?? {})) href = href.replace(`$${key}`, value);
    const query = new URLSearchParams(search ?? {}).toString();
    return <a href={query ? `${href}?${query}` : href} {...rest}>{children}</a>;
  },
}));

import { NetworkingSection } from "./Networking";
import { networkingChanges } from "./useTunnelPresence";

const base = makeServer();

function withNetworking(networking: GameServer["spec"]["networking"], dns?: NonNullable<GameServer["status"]>["dns"]): GameServer {
  return {
    ...base,
    spec: { ...base.spec, networking },
    status: { ...base.status, dns },
  };
}

function lastDraft(onChange: ReturnType<typeof vi.fn>): GameServer {
  return onChange.mock.calls.at(-1)![0] as GameServer;
}

describe("NetworkingSection DNS", () => {
  it("shows publishing as on by default and hides the records card without DNS status", () => {
    renderWithQuery(<NetworkingSection draft={withNetworking({ hostname: "play.example.com" })} onChange={vi.fn()} />);
    expect(screen.getByRole("switch", { name: "Publish to DNS" })).toBeChecked();
    expect(screen.queryByTestId("dns-records-card")).toBeNull();
  });

  it("writes dns.publish=false when the switch is turned off", async () => {
    const onChange = vi.fn();
    renderWithQuery(<NetworkingSection draft={withNetworking({ hostname: "play.example.com" })} onChange={onChange} />);
    await userEvent.click(screen.getByRole("switch", { name: "Publish to DNS" }));
    expect(lastDraft(onChange).spec.networking).toEqual({ hostname: "play.example.com", dns: { publish: false } });
  });

  it("drops the dns block when publishing is turned back on", async () => {
    const onChange = vi.fn();
    renderWithQuery(
      <NetworkingSection draft={withNetworking({ hostname: "play.example.com", dns: { publish: false } })} onChange={onChange} />,
    );
    expect(screen.getByRole("switch", { name: "Publish to DNS" })).not.toBeChecked();
    expect(screen.getByText("Publishing is off for this server")).toBeInTheDocument();
    await userEvent.click(screen.getByRole("switch", { name: "Publish to DNS" }));
    expect(lastDraft(onChange).spec.networking).toEqual({ hostname: "play.example.com" });
  });

  it("keeps the public mappings when the switch changes", async () => {
    const publicMappings = [{ port: "game", address: "203.0.113.5", publicPort: 25565 }];
    const onChange = vi.fn();
    renderWithQuery(
      <NetworkingSection draft={withNetworking({ hostname: "play.example.com", dns: { publicMappings } })} onChange={onChange} />,
    );
    await userEvent.click(screen.getByRole("switch", { name: "Publish to DNS" }));
    expect(lastDraft(onChange).spec.networking?.dns).toEqual({ publish: false, publicMappings });
  });

  it("preserves explicit publishing and empty mappings when previewing a hostname-only edit", () => {
    const draft = withNetworking({ hostname: "old.example.com", dns: { publish: true, publicMappings: [] } });
    const onChange = vi.fn();
    renderWithQuery(<NetworkingSection draft={draft} onChange={onChange} />);
    fireEvent.change(screen.getByPlaceholderText("mc.example.com"), { target: { value: "play.example.com" } });
    const after = lastDraft(onChange).spec.networking;
    expect(after?.dns).toStrictEqual({ publish: true, publicMappings: [] });
    const changes = networkingChanges(draft.spec.networking, after);
    expect(Object.keys(changes)).toEqual(["networking.hostname"]);
    expect(changes["networking.hostname"]).toMatchObject({ selector: { field: "hostname" }, value: "play.example.com" });
  });

  it.each([true, false])("previews only the publish change with empty mappings and publish=%s", async (publish) => {
    const draft = withNetworking({ dns: { publish, publicMappings: [] } });
    const onChange = vi.fn();
    renderWithQuery(<NetworkingSection draft={draft} onChange={onChange} />);
    await userEvent.click(screen.getByRole("switch", { name: "Publish to DNS" }));
    const after = lastDraft(onChange).spec.networking;
    expect(after?.dns).toStrictEqual(publish ? { publish: false, publicMappings: [] } : { publicMappings: [] });
    const changes = networkingChanges(draft.spec.networking, after);
    expect(Object.keys(changes)).toEqual(["networking.dns.publish"]);
    expect(changes["networking.dns.publish"]).toMatchObject({ selector: { field: "dns.publish" }, value: publish ? false : null });
  });

  it("lists the records the operator reports", () => {
    renderWithQuery(
      <NetworkingSection
        draft={withNetworking(
          { hostname: "play.example.com" },
          { records: [{ name: "play.example.com", type: "A", zone: "example.com", state: "Published", appliedValues: ["198.51.100.7"] }] },
        )}
        onChange={vi.fn()}
      />,
    );
    expect(screen.getByTestId("dns-records-card")).toBeInTheDocument();
    expect(screen.getByText("DNS records")).toBeInTheDocument();
    expect(screen.getByText("Published through zone example.com")).toBeInTheDocument();
  });

  it("shows the reason when nothing is published", () => {
    renderWithQuery(
      <NetworkingSection
        draft={withNetworking({ hostname: "play.example.com" }, { reason: "Not published: no connected zone" })}
        onChange={vi.fn()}
      />,
    );
    expect(screen.getByText("Not published: no connected zone")).toBeInTheDocument();
  });
});
