// Disconnect DNS zone dialog (spec 046, T059): remove or keep the records.
import { describe, expect, it, vi } from "vitest";
import type { ComponentProps } from "react";
import { render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import type { DNSZoneView } from "@/types";
import { DisconnectZoneDialog } from "./DisconnectZoneDialog";
import { makeZone } from "@/test/dnsFactories";

function open(zone: DNSZoneView | null, props: Partial<ComponentProps<typeof DisconnectZoneDialog>> = {}) {
  const onConfirm = vi.fn<(zone: DNSZoneView, keepRecords: boolean) => void>();
  const onOpenChange = vi.fn<(open: boolean) => void>();
  render(<DisconnectZoneDialog zone={zone} onOpenChange={onOpenChange} busy={false} error={null} onConfirm={onConfirm} {...props} />);
  return { onConfirm, onOpenChange };
}

describe("DisconnectZoneDialog", () => {
  it("renders nothing without a zone", () => {
    open(null);
    expect(screen.queryByRole("alertdialog")).toBeNull();
  });

  it("removes the records by default", async () => {
    const zone = makeZone();
    const { onConfirm } = open(zone);
    const dialog = screen.getByRole("alertdialog");
    expect(within(dialog).getByText("Disconnect example.com?")).toBeInTheDocument();
    expect(within(dialog).getByText(/Gameplane owns 12 records in this zone/)).toBeInTheDocument();
    expect(within(dialog).getByText(/Gameplane deletes the 12 records it owns/)).toBeInTheDocument();
    await userEvent.click(within(dialog).getByRole("button", { name: "Disconnect zone" }));
    expect(onConfirm).toHaveBeenCalledWith(zone, false);
  });

  it("keeps the records when that option is chosen", async () => {
    const zone = makeZone({ ownedRecords: 1 });
    const { onConfirm } = open(zone);
    const dialog = screen.getByRole("alertdialog");
    expect(within(dialog).getByText(/Gameplane owns 1 record in this zone/)).toBeInTheDocument();
    await userEvent.click(within(dialog).getByRole("radio", { name: /Keep records/ }));
    await userEvent.click(within(dialog).getByRole("button", { name: "Disconnect zone" }));
    expect(onConfirm).toHaveBeenCalledWith(zone, true);
  });

  it("goes back to removing when that option is chosen again", async () => {
    const zone = makeZone();
    const { onConfirm } = open(zone);
    const dialog = screen.getByRole("alertdialog");
    await userEvent.click(within(dialog).getByRole("radio", { name: /Keep records/ }));
    await userEvent.click(within(dialog).getByRole("radio", { name: /Remove records/ }));
    await userEvent.click(within(dialog).getByRole("button", { name: "Disconnect zone" }));
    expect(onConfirm).toHaveBeenCalledWith(zone, false);
  });

  it("shows the server error, disables while busy, and Cancel closes", async () => {
    const { onOpenChange } = open(makeZone(), { error: "forbidden" });
    const dialog = screen.getByRole("alertdialog");
    expect(within(dialog).getByRole("alert")).toHaveTextContent("forbidden");
    await userEvent.click(within(dialog).getByRole("button", { name: "Cancel" }));
    expect(onOpenChange).toHaveBeenCalledWith(false);
  });

  it("disables both buttons while busy", () => {
    open(makeZone(), { busy: true });
    const dialog = screen.getByRole("alertdialog");
    expect(within(dialog).getByRole("button", { name: "Disconnect zone" })).toBeDisabled();
    expect(within(dialog).getByRole("button", { name: "Cancel" })).toBeDisabled();
  });
});
