// Import zone file dialog and its result (spec 046, T059).
import { describe, expect, it, vi } from "vitest";
import type { ComponentProps } from "react";
import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import type { DNSImportResult } from "@/types";
import { ImportZoneDialog, zoneFileTooLarge } from "./ImportZoneDialog";
import { makeHostedZone } from "@/test/dnsFactories";

const zone = makeHostedZone();
const ZONE_FILE = "$ORIGIN games.example.org.\n@ IN MX 10 mail.example.org.\n";

function open(props: Partial<ComponentProps<typeof ImportZoneDialog>> = {}) {
  const onSubmit = vi.fn<(zoneFile: string) => void>();
  const onOpenChange = vi.fn<(open: boolean) => void>();
  render(<ImportZoneDialog open onOpenChange={onOpenChange} zone={zone} busy={false} error={null} result={null} onSubmit={onSubmit} {...props} />);
  return { onSubmit, onOpenChange, dialog: screen.getByRole("dialog") };
}

// tileOf is the result tile of one count: the nearest box around the label
// that also holds the number, so "4" is read beside "Parsed" and nowhere else.
function tileOf(dialog: HTMLElement, label: string): HTMLElement {
  const chip = within(dialog).getByText(label);
  let box: HTMLElement | null = chip.parentElement;
  while (box && !/\d/.test(box.textContent ?? "")) box = box.parentElement;
  if (!box) throw new Error(`no tile for ${label}`);
  return box;
}

describe("zoneFileTooLarge", () => {
  it("counts bytes, with 1 MiB still allowed", () => {
    expect(zoneFileTooLarge("a".repeat(1024 * 1024))).toBe(false);
    expect(zoneFileTooLarge("a".repeat(1024 * 1024 + 1))).toBe(true);
    // Two bytes per character in UTF-8.
    expect(zoneFileTooLarge("é".repeat(1024 * 512 + 1))).toBe(true);
  });
});

describe("ImportZoneDialog", () => {
  it("renders nothing while closed", () => {
    render(<ImportZoneDialog open={false} onOpenChange={vi.fn()} zone={zone} busy={false} error={null} result={null} onSubmit={vi.fn()} />);
    expect(screen.queryByRole("dialog")).toBeNull();
  });

  it("keeps Import disabled until there is text, then sends the pasted text", async () => {
    const { onSubmit, dialog } = open();
    expect(within(dialog).getByText(/Paste or upload the existing zone file of games.example.org/)).toBeInTheDocument();
    expect(within(dialog).getByText("Plain text, 1 MiB at most.")).toBeInTheDocument();
    const submit = within(dialog).getByRole("button", { name: "Import" });
    expect(submit).toBeDisabled();
    fireEvent.change(within(dialog).getByLabelText("Zone file"), { target: { value: ZONE_FILE } });
    expect(submit).toBeEnabled();
    await userEvent.click(submit);
    expect(onSubmit).toHaveBeenCalledWith(ZONE_FILE);
  });

  it("loads a chosen file into the text area", async () => {
    const { dialog } = open();
    const file = new File([ZONE_FILE], "games.zone", { type: "text/plain" });
    fireEvent.change(within(dialog).getByTestId("dns-import-file"), { target: { files: [file] } });
    await waitFor(() => expect(within(dialog).getByLabelText("Zone file")).toHaveValue(ZONE_FILE));
  });

  it("refuses a file over 1 MiB", async () => {
    const { onSubmit, dialog } = open();
    const file = new File(["a".repeat(1024 * 1024 + 1)], "big.zone", { type: "text/plain" });
    fireEvent.change(within(dialog).getByTestId("dns-import-file"), { target: { files: [file] } });
    expect(await within(dialog).findByRole("alert")).toHaveTextContent("The zone file is larger than 1 MiB.");
    expect(within(dialog).getByLabelText("Zone file")).toHaveValue("");
    expect(onSubmit).not.toHaveBeenCalled();
  });

  it("reports a file that cannot be read", async () => {
    const { dialog } = open();
    const file = new File([ZONE_FILE], "games.zone", { type: "text/plain" });
    Object.defineProperty(file, "text", { value: () => Promise.reject(new Error("unreadable")) });
    fireEvent.change(within(dialog).getByTestId("dns-import-file"), { target: { files: [file] } });
    expect(await within(dialog).findByRole("alert")).toHaveTextContent("The file could not be read.");
  });

  it("refuses pasted text over 1 MiB", async () => {
    const { onSubmit, dialog } = open();
    fireEvent.change(within(dialog).getByLabelText("Zone file"), { target: { value: "a".repeat(1024 * 1024 + 1) } });
    await userEvent.click(within(dialog).getByRole("button", { name: "Import" }));
    expect(onSubmit).not.toHaveBeenCalled();
    expect(within(dialog).getByRole("alert")).toHaveTextContent("The zone file is larger than 1 MiB.");
  });

  it("shows the server error, and Cancel closes", async () => {
    const { onOpenChange, dialog } = open({ error: "the zone already has admin records" });
    expect(within(dialog).getByRole("alert")).toHaveTextContent("the zone already has admin records");
    await userEvent.click(within(dialog).getByRole("button", { name: "Cancel" }));
    expect(onOpenChange).toHaveBeenCalledWith(false);
  });

  it("disables the buttons while busy", () => {
    const { dialog } = open({ busy: true });
    expect(within(dialog).getByRole("button", { name: "Import" })).toBeDisabled();
    expect(within(dialog).getByRole("button", { name: "Choose file" })).toBeDisabled();
  });

  it("shows the result: counts, the ignored note and each rejected line", async () => {
    const result: DNSImportResult = {
      parsed: 4,
      ignored: 2,
      rejected: [{ line: 9, text: '@ IN SPF "v=spf1 mx -all"', reason: "Record type SPF is not supported. Add it as a TXT record." }],
    };
    const { onOpenChange, dialog } = open({ result });
    expect(within(dialog).getByText("Zone file imported")).toBeInTheDocument();
    expect(tileOf(dialog, "Parsed")).toHaveTextContent(/^4\s*Parsed$/);
    expect(tileOf(dialog, "Ignored")).toHaveTextContent(/^2\s*Ignored$/);
    expect(tileOf(dialog, "Rejected")).toHaveTextContent(/^1\s*Rejected$/);
    expect(within(dialog).getByText(/Ignored lines are the SOA record/)).toBeInTheDocument();
    expect(within(dialog).getByText('line 9: @ IN SPF "v=spf1 mx -all"')).toBeInTheDocument();
    expect(within(dialog).getByText("Record type SPF is not supported. Add it as a TXT record.")).toBeInTheDocument();
    await userEvent.click(within(dialog).getByRole("button", { name: "Done" }));
    expect(onOpenChange).toHaveBeenCalledWith(false);
  });

  it("leaves out the ignored note and the rejected list of a clean import", () => {
    const { dialog } = open({ result: { parsed: 3, ignored: 0, rejected: [] } });
    expect(tileOf(dialog, "Parsed")).toHaveTextContent(/^3\s*Parsed$/);
    expect(tileOf(dialog, "Ignored")).toHaveTextContent(/^0\s*Ignored$/);
    expect(tileOf(dialog, "Rejected")).toHaveTextContent(/^0\s*Rejected$/);
    expect(within(dialog).queryByText(/Ignored lines are the SOA record/)).toBeNull();
    expect(within(dialog).queryByText("Rejected lines")).toBeNull();
  });
});
