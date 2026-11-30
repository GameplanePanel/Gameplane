// Add / edit record dialog of a hosted zone (spec 046, T059).
import { describe, expect, it, vi } from "vitest";
import type { ComponentProps } from "react";
import { render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import type { DNSRecordInput, DNSRecordRow } from "@/types";
import { RecordDialog, buildRecordInput } from "./RecordDialog";
import { makeHostedZone, makeRecord } from "@/test/dnsFactories";
import { pickOption } from "@/test/dnsHelpers";

const zone = makeHostedZone();

describe("buildRecordInput", () => {
  it("sends a full name, the values one per line, and ttl 0 for a blank TTL", () => {
    expect(buildRecordInput({ name: "mail", type: "A", ttl: "", values: "198.51.100.20\n\n 198.51.100.21 " }, zone.zone)).toEqual({
      name: "mail.games.example.org", type: "A", ttl: 0, values: ["198.51.100.20", "198.51.100.21"],
    });
    expect(buildRecordInput({ name: "@", type: "MX", ttl: "3600", values: "10 mail.example.org." }, zone.zone)).toEqual({
      name: "@", type: "MX", ttl: 3600, values: ["10 mail.example.org."],
    });
  });

  it("is null without a name, without values, or with a TTL out of range", () => {
    expect(buildRecordInput({ name: "", type: "A", ttl: "", values: "198.51.100.20" }, zone.zone)).toBeNull();
    expect(buildRecordInput({ name: "mail", type: "A", ttl: "", values: " \n " }, zone.zone)).toBeNull();
    expect(buildRecordInput({ name: "mail", type: "A", ttl: "5", values: "198.51.100.20" }, zone.zone)).toBeNull();
  });
});

function open(record: DNSRecordRow | null, props: Partial<ComponentProps<typeof RecordDialog>> = {}) {
  const onSubmit = vi.fn<(input: DNSRecordInput, editing: DNSRecordRow | null) => void>();
  const onOpenChange = vi.fn<(open: boolean) => void>();
  render(<RecordDialog open onOpenChange={onOpenChange} zone={zone} record={record} busy={false} error={null} onSubmit={onSubmit} {...props} />);
  return { onSubmit, onOpenChange, dialog: screen.getByRole("dialog") };
}

describe("RecordDialog", () => {
  it("renders nothing while closed", () => {
    render(<RecordDialog open={false} onOpenChange={vi.fn()} zone={zone} record={null} busy={false} error={null} onSubmit={vi.fn()} />);
    expect(screen.queryByRole("dialog")).toBeNull();
  });

  it("adds a record with the zone suffix shown beside the name", async () => {
    const { onSubmit, dialog } = open(null);
    expect(within(dialog).getByText("Add a record to games.example.org.")).toBeInTheDocument();
    expect(within(dialog).getByText(".games.example.org")).toBeInTheDocument();
    expect(within(dialog).getByText("Seconds. Blank uses the zone default (300).")).toBeInTheDocument();
    await userEvent.type(within(dialog).getByLabelText("Name"), "mail");
    await userEvent.type(within(dialog).getByLabelText("Values"), "198.51.100.20");
    await userEvent.click(within(dialog).getByRole("button", { name: "Add record" }));
    expect(onSubmit).toHaveBeenCalledWith({ name: "mail.games.example.org", type: "A", ttl: 0, values: ["198.51.100.20"] }, null);
  });

  it("picks another record type", async () => {
    const { onSubmit, dialog } = open(null);
    await pickOption(dialog, /Type/, "TXT");
    await userEvent.type(within(dialog).getByLabelText("Name"), "@");
    await userEvent.type(within(dialog).getByLabelText("Values"), "hello");
    await userEvent.click(within(dialog).getByRole("button", { name: "Add record" }));
    expect(onSubmit.mock.calls[0]?.[0]).toMatchObject({ name: "@", type: "TXT" });
  });

  it("edits a record from its stored values", async () => {
    const record = makeRecord({ values: ["10 mail.example.org.", "20 backup-mail.example.org."] });
    const { onSubmit, dialog } = open(record);
    expect(within(dialog).getByText("Edit record")).toBeInTheDocument();
    expect(within(dialog).getByText("Change a record of games.example.org.")).toBeInTheDocument();
    expect(within(dialog).getByLabelText("Name")).toHaveValue("@");
    expect(within(dialog).getByLabelText("TTL")).toHaveValue("3600");
    expect(within(dialog).getByLabelText("Values")).toHaveValue("10 mail.example.org.\n20 backup-mail.example.org.");
    await userEvent.click(within(dialog).getByRole("button", { name: "Save record" }));
    expect(onSubmit).toHaveBeenCalledWith(
      { name: "@", type: "MX", ttl: 3600, values: ["10 mail.example.org.", "20 backup-mail.example.org."] },
      record,
    );
  });

  it("shows the form error and does not submit without values", async () => {
    const { onSubmit, dialog } = open(null);
    await userEvent.type(within(dialog).getByLabelText("Name"), "mail");
    await userEvent.click(within(dialog).getByRole("button", { name: "Add record" }));
    expect(onSubmit).not.toHaveBeenCalled();
    expect(within(dialog).getByRole("alert")).toHaveTextContent("Enter a name and at least one value.");
  });

  it("shows the server error, and Cancel closes", async () => {
    const { onOpenChange, dialog } = open(null, { error: "a CNAME cannot sit at the zone apex" });
    expect(within(dialog).getByRole("alert")).toHaveTextContent("a CNAME cannot sit at the zone apex");
    await userEvent.click(within(dialog).getByRole("button", { name: "Cancel" }));
    expect(onOpenChange).toHaveBeenCalledWith(false);
  });

  it("disables the buttons while busy", () => {
    const { dialog } = open(null, { busy: true });
    expect(within(dialog).getByRole("button", { name: "Add record" })).toBeDisabled();
  });
});
