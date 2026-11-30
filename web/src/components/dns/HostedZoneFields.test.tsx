// Hosted zone fields (spec 046): the form to API mapping, and adding and
// removing name server and secondary rows.
import { describe, expect, it, vi } from "vitest";
import { useState } from "react";
import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { HostedZoneFields, hostedFromForm, initialHostedForm, type HostedForm } from "./HostedZoneFields";
import { makeHostedZone } from "@/test/dnsFactories";

const filled: HostedForm = {
  ...initialHostedForm(),
  mname: " ns1.example.net ",
  rname: "hostmaster.example.org",
  nameservers: ["ns1.example.net", " ", "ns2.example.net"],
  secondaries: [{ address: "203.0.113.10/32", tsigSecretRef: "tsig-games" }, { address: "", tsigSecretRef: "" }],
};

describe("hostedFromForm", () => {
  it("starts with the SOA defaults of the design and one empty name server", () => {
    expect(initialHostedForm()).toEqual({
      mname: "", rname: "", refresh: "3600", retry: "600", expire: "1209600", minimum: "300",
      nameservers: [""], secondaries: [],
    });
  });

  it("starts an edit from the stored hosted block", () => {
    const zone = makeHostedZone();
    const form = initialHostedForm(zone.hosted);
    expect(form.mname).toBe("ns1.example.net");
    expect(form.nameservers).toEqual(["ns1.example.net", "ns2.example.net"]);
    expect(form.secondaries).toHaveLength(2);
    expect(hostedFromForm(form)).toEqual(zone.hosted);
  });

  it("trims values and drops blank rows", () => {
    expect(hostedFromForm(filled)).toEqual({
      soa: { mname: "ns1.example.net", rname: "hostmaster.example.org", refresh: 3600, retry: 600, expire: 1209600, minimum: 300 },
      nameservers: ["ns1.example.net", "ns2.example.net"],
      secondaries: [{ address: "203.0.113.10/32", tsigSecretRef: "tsig-games" }],
    });
  });

  it("omits secondaries when there are none, and accepts a minimum of 0", () => {
    const hosted = hostedFromForm({ ...filled, secondaries: [], minimum: "0" });
    expect(hosted).not.toBeNull();
    expect(hosted?.secondaries).toBeUndefined();
    expect(hosted?.soa.minimum).toBe(0);
  });

  it("is null when a required value is missing or not a number", () => {
    expect(hostedFromForm({ ...filled, mname: "" })).toBeNull();
    expect(hostedFromForm({ ...filled, rname: " " })).toBeNull();
    expect(hostedFromForm({ ...filled, refresh: "0" })).toBeNull();
    expect(hostedFromForm({ ...filled, retry: "soon" })).toBeNull();
    expect(hostedFromForm({ ...filled, expire: "" })).toBeNull();
    expect(hostedFromForm({ ...filled, minimum: "-1" })).toBeNull();
    expect(hostedFromForm({ ...filled, nameservers: ["", " "] })).toBeNull();
    expect(hostedFromForm({ ...filled, secondaries: [{ address: "203.0.113.10/32", tsigSecretRef: "" }] })).toBeNull();
    expect(hostedFromForm({ ...filled, secondaries: [{ address: "", tsigSecretRef: "tsig-games" }] })).toBeNull();
  });
});

function Harness({ onChange }: { onChange: (next: HostedForm) => void }) {
  const [value, setValue] = useState<HostedForm>(() => initialHostedForm());
  return (
    <HostedZoneFields
      value={value}
      onChange={(next) => {
        setValue(next);
        onChange(next);
      }}
    />
  );
}

describe("HostedZoneFields", () => {
  it("edits the SOA fields", async () => {
    const onChange = vi.fn<(next: HostedForm) => void>();
    render(<Harness onChange={onChange} />);
    await userEvent.type(screen.getByLabelText("Primary name server"), "ns1.example.net");
    await userEvent.type(screen.getByLabelText("Responsible mailbox"), "hostmaster.example.org");
    await userEvent.clear(screen.getByLabelText("Refresh"));
    await userEvent.type(screen.getByLabelText("Refresh"), "7200");
    const last = onChange.mock.lastCall?.[0];
    expect(last).toMatchObject({ mname: "ns1.example.net", rname: "hostmaster.example.org", refresh: "7200" });
    expect(screen.getByLabelText("Retry")).toHaveValue("600");
    expect(screen.getByLabelText("Expire")).toHaveValue("1209600");
    expect(screen.getByLabelText("Minimum")).toHaveValue("300");
  });

  it("adds and removes name servers, keeping at least one", async () => {
    const onChange = vi.fn<(next: HostedForm) => void>();
    render(<Harness onChange={onChange} />);
    expect(screen.getByRole("button", { name: "Remove name server 1" })).toBeDisabled();
    await userEvent.type(screen.getByLabelText("Name server 1"), "ns1.example.net");
    await userEvent.click(screen.getByRole("button", { name: "Add name server" }));
    await userEvent.type(screen.getByLabelText("Name server 2"), "ns2.example.net");
    expect(onChange.mock.lastCall?.[0].nameservers).toEqual(["ns1.example.net", "ns2.example.net"]);
    await userEvent.click(screen.getByRole("button", { name: "Remove name server 1" }));
    expect(onChange.mock.lastCall?.[0].nameservers).toEqual(["ns2.example.net"]);
  });

  it("adds, fills and removes a secondary", async () => {
    const onChange = vi.fn<(next: HostedForm) => void>();
    render(<Harness onChange={onChange} />);
    expect(screen.queryByLabelText("Address of secondary 1")).toBeNull();
    await userEvent.click(screen.getByRole("button", { name: "Add secondary" }));
    await userEvent.type(screen.getByLabelText("Address of secondary 1"), "203.0.113.10/32");
    await userEvent.type(screen.getByLabelText("TSIG Secret name of secondary 1"), "tsig-games");
    expect(onChange.mock.lastCall?.[0].secondaries).toEqual([{ address: "203.0.113.10/32", tsigSecretRef: "tsig-games" }]);
    await userEvent.click(screen.getByRole("button", { name: "Remove secondary 1" }));
    expect(onChange.mock.lastCall?.[0].secondaries).toEqual([]);
  });
});
