// Edit DNS zone dialog (spec 046, T059): blank credentials keep the saved
// ones, a replacement needs every field, and a hosted zone edits its SOA.
import { describe, expect, it, vi } from "vitest";
import type { ComponentProps } from "react";
import { render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import type { DNSZonePatch, DNSZoneView } from "@/types";
import { EditZoneDialog, buildZonePatch } from "./EditZoneDialog";
import { initialHostedForm } from "./HostedZoneFields";
import { makeHostedZone, makeZone } from "@/test/dnsFactories";

describe("buildZonePatch", () => {
  const zone = makeZone();
  const form = { credentials: {}, ttl: "300", hosted: initialHostedForm() };

  it("sends only the TTL when no credential is typed", () => {
    expect(buildZonePatch(zone, form)).toEqual({ ok: true, patch: { defaultTTL: 300 } });
    expect(buildZonePatch(zone, { ...form, ttl: "600", credentials: { apiToken: "  " } })).toEqual({ ok: true, patch: { defaultTTL: 600 } });
  });

  it("replaces the credentials when the token is typed", () => {
    expect(buildZonePatch(zone, { ...form, credentials: { apiToken: " new " } })).toEqual({
      ok: true, patch: { defaultTTL: 300, credentials: { apiToken: "new" } },
    });
  });

  it("asks for every field of a provider with several", () => {
    const ovh = makeZone({ provider: "ovh" });
    expect(buildZonePatch(ovh, { ...form, credentials: { consumerKey: "ck" } })).toEqual({ ok: false, reason: "partial" });
    expect(buildZonePatch(ovh, { ...form, credentials: { endpoint: "ovh-eu", applicationKey: "ak", applicationSecret: "as", consumerKey: "ck" } })).toEqual({
      ok: true,
      patch: { defaultTTL: 300, credentials: { endpoint: "ovh-eu", applicationKey: "ak", applicationSecret: "as", consumerKey: "ck" } },
    });
  });

  it("needs a TTL in range", () => {
    expect(buildZonePatch(zone, { ...form, ttl: "" })).toEqual({ ok: false, reason: "required" });
    expect(buildZonePatch(zone, { ...form, ttl: "10" })).toEqual({ ok: false, reason: "required" });
  });

  it("sends the hosted block of a hosted zone, and no credentials", () => {
    const hostedZone = makeHostedZone();
    const result = buildZonePatch(hostedZone, { credentials: { apiToken: "ignored" }, ttl: "300", hosted: initialHostedForm(hostedZone.hosted) });
    expect(result).toEqual({ ok: true, patch: { defaultTTL: 300, hosted: hostedZone.hosted } });
    expect(buildZonePatch(hostedZone, { ...form, hosted: initialHostedForm() })).toEqual({ ok: false, reason: "required" });
  });
});

function open(zone: DNSZoneView | null, props: Partial<ComponentProps<typeof EditZoneDialog>> = {}) {
  const onSubmit = vi.fn<(zone: DNSZoneView, patch: DNSZonePatch) => void>();
  const onOpenChange = vi.fn<(open: boolean) => void>();
  render(<EditZoneDialog zone={zone} onOpenChange={onOpenChange} busy={false} error={null} onSubmit={onSubmit} {...props} />);
  return { onSubmit, onOpenChange };
}

describe("EditZoneDialog", () => {
  it("renders nothing without a zone", () => {
    open(null);
    expect(screen.queryByRole("dialog")).toBeNull();
  });

  it("shows the fixed zone and provider, the Set badge, and never the saved token", () => {
    open(makeZone());
    const dialog = screen.getByRole("dialog");
    expect(within(dialog).getByText("Edit example.com")).toBeInTheDocument();
    expect(within(dialog).getByText("example.com")).toBeInTheDocument();
    expect(within(dialog).getByText("Cloudflare")).toBeInTheDocument();
    expect(within(dialog).getByText("Set")).toBeInTheDocument();
    const token = within(dialog).getByLabelText("API token");
    expect(token).toHaveValue("");
    expect(token).toHaveAttribute("placeholder", "Leave blank to keep the current token");
    expect(within(dialog).getByLabelText("Default TTL")).toHaveValue("300");
  });

  it("shows Not set when the zone has no credentials", () => {
    open(makeZone({ credentialsSet: false }));
    expect(within(screen.getByRole("dialog")).getByText("Not set")).toBeInTheDocument();
  });

  it("saves a new TTL without touching the credentials", async () => {
    const zone = makeZone();
    const { onSubmit } = open(zone);
    const dialog = screen.getByRole("dialog");
    await userEvent.clear(within(dialog).getByLabelText("Default TTL"));
    await userEvent.type(within(dialog).getByLabelText("Default TTL"), "600");
    await userEvent.click(within(dialog).getByRole("button", { name: "Save changes" }));
    expect(onSubmit).toHaveBeenCalledWith(zone, { defaultTTL: 600 });
  });

  it("replaces the token when one is typed", async () => {
    const zone = makeZone();
    const { onSubmit } = open(zone);
    const dialog = screen.getByRole("dialog");
    await userEvent.type(within(dialog).getByLabelText("API token"), "new-token");
    await userEvent.click(within(dialog).getByRole("button", { name: "Save changes" }));
    expect(onSubmit).toHaveBeenCalledWith(zone, { defaultTTL: 300, credentials: { apiToken: "new-token" } });
  });

  it("refuses a partly filled OVH credential set", async () => {
    const { onSubmit } = open(makeZone({ provider: "ovh" }));
    const dialog = screen.getByRole("dialog");
    await userEvent.type(within(dialog).getByLabelText("Consumer key"), "ck");
    await userEvent.click(within(dialog).getByRole("button", { name: "Save changes" }));
    expect(onSubmit).not.toHaveBeenCalled();
    expect(within(dialog).getByRole("alert")).toHaveTextContent("Fill in every credential field");
  });

  it("shows the required error for an empty TTL", async () => {
    const { onSubmit } = open(makeZone());
    const dialog = screen.getByRole("dialog");
    await userEvent.clear(within(dialog).getByLabelText("Default TTL"));
    await userEvent.click(within(dialog).getByRole("button", { name: "Save changes" }));
    expect(onSubmit).not.toHaveBeenCalled();
    expect(within(dialog).getByRole("alert")).toHaveTextContent("Fill in every field of this form.");
  });

  it("edits a hosted zone through its SOA fields", async () => {
    const zone = makeHostedZone();
    const { onSubmit } = open(zone);
    const dialog = screen.getByRole("dialog");
    expect(within(dialog).queryByLabelText("API token")).toBeNull();
    expect(within(dialog).getByLabelText("Primary name server")).toHaveValue("ns1.example.net");
    await userEvent.clear(within(dialog).getByLabelText("Refresh"));
    await userEvent.type(within(dialog).getByLabelText("Refresh"), "7200");
    await userEvent.click(within(dialog).getByRole("button", { name: "Save changes" }));
    expect(onSubmit).toHaveBeenCalledTimes(1);
    expect(onSubmit.mock.calls[0]?.[1]).toMatchObject({ defaultTTL: 300, hosted: { soa: { refresh: 7200 } } });
  });

  it("shows the server error, and Cancel closes", async () => {
    const { onOpenChange } = open(makeZone(), { error: "credentials must include a non-empty apiToken" });
    const dialog = screen.getByRole("dialog");
    expect(within(dialog).getByRole("alert")).toHaveTextContent("credentials must include a non-empty apiToken");
    await userEvent.click(within(dialog).getByRole("button", { name: "Cancel" }));
    expect(onOpenChange).toHaveBeenCalledWith(false);
  });

  it("disables the buttons while busy", () => {
    open(makeZone(), { busy: true });
    const dialog = screen.getByRole("dialog");
    expect(within(dialog).getByRole("button", { name: "Save changes" })).toBeDisabled();
    expect(within(dialog).getByRole("button", { name: "Cancel" })).toBeDisabled();
  });
});
