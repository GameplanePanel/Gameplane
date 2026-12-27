// Add DNS zone dialog (spec 046, T059): the form to API mapping for each
// provider and for a hosted zone, and the dialog's own behaviour.
import { describe, expect, it, vi } from "vitest";
import type { ComponentProps } from "react";
import { render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import {
  AddZoneDialog,
  buildZoneCreate,
  initialAddZoneForm,
  type AddZoneFormState,
  type AddZoneRequest,
} from "./AddZoneDialog";
import { initialHostedForm } from "./HostedZoneFields";
import type { DnsCluster } from "./model";
import { pickOption } from "@/test/dnsHelpers";

const clusters: DnsCluster[] = [
  { name: "homelab-01", label: "homelab-01" },
  { name: "remote-lab", label: "remote-lab" },
];

const base: AddZoneFormState = {
  ...initialAddZoneForm(clusters),
  zone: "Example.com.",
  credentials: { apiToken: " cf-token " },
};

describe("buildZoneCreate", () => {
  it("starts on Cloudflare with the first cluster and the default TTL", () => {
    expect(initialAddZoneForm(clusters)).toMatchObject({
      zone: "", kind: "Provider", provider: "cloudflare", credentials: { apiToken: "" }, ttl: "300", clusters: ["homelab-01"],
    });
    expect(initialAddZoneForm([]).clusters).toEqual([]);
  });

  it("builds a provider zone for every selected cluster", () => {
    expect(buildZoneCreate({ ...base, clusters: ["homelab-01", "remote-lab"] })).toEqual({
      cluster: "homelab-01",
      body: {
        zone: "example.com", kind: "Provider", provider: "cloudflare",
        credentials: { apiToken: "cf-token" }, defaultTTL: 300, clusters: ["homelab-01", "remote-lab"],
      },
    });
  });

  it("sends the four OVH keys and the four RFC 2136 keys", () => {
    const ovh = buildZoneCreate({
      ...base, provider: "ovh",
      credentials: { endpoint: "ovh-eu", applicationKey: "ak", applicationSecret: "as", consumerKey: "ck" },
    });
    expect(ovh?.body.credentials).toEqual({ endpoint: "ovh-eu", applicationKey: "ak", applicationSecret: "as", consumerKey: "ck" });
    const rfc = buildZoneCreate({
      ...base, provider: "rfc2136",
      credentials: { server: "ns1.example.dev:53", tsigName: "gameplane-update", tsigAlgorithm: "hmac-sha256", tsigSecret: "c2VjcmV0" },
    });
    expect(rfc?.body.credentials).toEqual({ server: "ns1.example.dev:53", tsigName: "gameplane-update", tsigAlgorithm: "hmac-sha256", tsigSecret: "c2VjcmV0" });
  });

  it("uses the default TTL when the field is blank", () => {
    expect(buildZoneCreate({ ...base, ttl: "" })?.body.defaultTTL).toBe(300);
    expect(buildZoneCreate({ ...base, ttl: "3600" })?.body.defaultTTL).toBe(3600);
  });

  it("is null without a zone, a credential, a cluster or a valid TTL", () => {
    expect(buildZoneCreate({ ...base, zone: " " })).toBeNull();
    expect(buildZoneCreate({ ...base, credentials: { apiToken: "" } })).toBeNull();
    expect(buildZoneCreate({ ...base, clusters: [] })).toBeNull();
    expect(buildZoneCreate({ ...base, ttl: "30" })).toBeNull();
    expect(buildZoneCreate({ ...base, provider: "ovh", credentials: { endpoint: "ovh-eu" } })).toBeNull();
  });

  it("builds a hosted zone in exactly one cluster, without credentials", () => {
    const hosted = {
      ...initialHostedForm(),
      mname: "ns1.example.net", rname: "hostmaster.example.org", nameservers: ["ns1.example.net"],
    };
    const request = buildZoneCreate({ ...base, zone: "games.example.org", kind: "Hosted", clusters: ["remote-lab"], hosted });
    expect(request?.cluster).toBe("remote-lab");
    expect(request?.body).toEqual({
      zone: "games.example.org", kind: "Hosted", defaultTTL: 300, clusters: ["remote-lab"],
      hosted: {
        soa: { mname: "ns1.example.net", rname: "hostmaster.example.org", refresh: 3600, retry: 600, expire: 1209600, minimum: 300 },
        nameservers: ["ns1.example.net"],
      },
    });
    expect(buildZoneCreate({ ...base, kind: "Hosted", hosted: initialHostedForm() })).toBeNull();
  });
});

function open(props: Partial<ComponentProps<typeof AddZoneDialog>> = {}) {
  const onSubmit = vi.fn<(request: AddZoneRequest) => void>();
  const onOpenChange = vi.fn<(open: boolean) => void>();
  render(<AddZoneDialog open onOpenChange={onOpenChange} clusters={clusters} busy={false} error={null} onSubmit={onSubmit} {...props} />);
  return { onSubmit, onOpenChange, dialog: screen.getByRole("dialog") };
}

describe("AddZoneDialog", () => {
  it("renders nothing while closed", () => {
    render(<AddZoneDialog open={false} onOpenChange={vi.fn()} clusters={clusters} busy={false} error={null} onSubmit={vi.fn()} />);
    expect(screen.queryByRole("dialog")).toBeNull();
  });

  it("submits a Cloudflare zone for the selected clusters", async () => {
    const { onSubmit, dialog } = open();
    expect(within(dialog).getByText("Add DNS zone")).toBeInTheDocument();
    await userEvent.type(within(dialog).getByLabelText("Zone"), "example.com");
    await userEvent.type(within(dialog).getByLabelText("API token"), "cf-token");
    await userEvent.click(within(dialog).getByRole("checkbox", { name: "remote-lab" }));
    await userEvent.click(within(dialog).getByRole("button", { name: "Add zone" }));
    expect(onSubmit).toHaveBeenCalledWith({
      cluster: "homelab-01",
      body: {
        zone: "example.com", kind: "Provider", provider: "cloudflare",
        credentials: { apiToken: "cf-token" }, defaultTTL: 300, clusters: ["homelab-01", "remote-lab"],
      },
    });
  });

  it("selects a provider by typing its displayed label without submitting", async () => {
    const user = userEvent.setup();
    const { dialog, onSubmit, onOpenChange } = open();
    await user.click(within(dialog).getByRole("button", { name: /Cloudflare/ }));
    await screen.findByRole("option", { name: "RFC 2136" });
    await user.keyboard("rfc{Enter}");
    expect(await within(dialog).findByLabelText("TSIG algorithm")).toHaveValue("hmac-sha256");
    expect(onSubmit).not.toHaveBeenCalled();
    expect(onOpenChange).not.toHaveBeenCalled();
  });

  it("masks secrets and never masks the plain fields", async () => {
    const { dialog } = open();
    expect(within(dialog).getByLabelText("API token")).toHaveAttribute("type", "password");
    await pickOption(dialog, /Cloudflare/, "OVH");
    expect(within(dialog).getByLabelText("Endpoint")).toHaveValue("ovh-eu");
    expect(within(dialog).getByLabelText("Endpoint")).toHaveAttribute("type", "text");
    expect(within(dialog).getByLabelText("Application key")).toHaveAttribute("type", "password");
    expect(within(dialog).getByLabelText("Application secret")).toHaveAttribute("type", "password");
    expect(within(dialog).getByLabelText("Consumer key")).toHaveAttribute("type", "password");
  });

  it("shows the RFC 2136 fields with the default algorithm", async () => {
    const { dialog } = open();
    await pickOption(dialog, /Cloudflare/, "RFC 2136");
    expect(within(dialog).getByLabelText("Server")).toBeInTheDocument();
    expect(within(dialog).getByLabelText("TSIG key name")).toBeInTheDocument();
    expect(within(dialog).getByLabelText("TSIG algorithm")).toHaveValue("hmac-sha256");
    expect(within(dialog).getByLabelText("TSIG secret")).toHaveAttribute("type", "password");
  });

  it("shows the required error and does not submit an incomplete form", async () => {
    const { onSubmit, dialog } = open();
    await userEvent.click(within(dialog).getByRole("button", { name: "Add zone" }));
    expect(onSubmit).not.toHaveBeenCalled();
    expect(within(dialog).getByRole("alert")).toHaveTextContent("Fill in every field of this form.");
  });

  it("switches to a hosted zone: SOA fields, one cluster, no credentials", async () => {
    const { onSubmit, dialog } = open();
    await userEvent.click(within(dialog).getByRole("checkbox", { name: "remote-lab" }));
    await userEvent.click(within(dialog).getByRole("radio", { name: "Hosted by Gameplane" }));
    expect(within(dialog).queryByLabelText("API token")).toBeNull();
    expect(within(dialog).getByText("A hosted zone lives in exactly one cluster.")).toBeInTheDocument();
    expect(within(dialog).queryByText(/runs a write test/)).toBeNull();
    await userEvent.type(within(dialog).getByLabelText("Zone"), "games.example.org");
    await userEvent.type(within(dialog).getByLabelText("Primary name server"), "ns1.example.net");
    await userEvent.type(within(dialog).getByLabelText("Responsible mailbox"), "hostmaster.example.org");
    await userEvent.type(within(dialog).getByLabelText("Name server 1"), "ns1.example.net");
    await userEvent.click(within(dialog).getByRole("radio", { name: "remote-lab" }));
    await userEvent.click(within(dialog).getByRole("button", { name: "Add zone" }));
    expect(onSubmit).toHaveBeenCalledTimes(1);
    const request = onSubmit.mock.calls[0]?.[0];
    expect(request?.cluster).toBe("remote-lab");
    expect(request?.body).toMatchObject({ zone: "games.example.org", kind: "Hosted", clusters: ["remote-lab"] });
    expect(request?.body.credentials).toBeUndefined();
  });

  it("shows the server error, and Cancel closes", async () => {
    const { onOpenChange, dialog } = open({ error: "zone example.com already exists" });
    expect(within(dialog).getByRole("alert")).toHaveTextContent("zone example.com already exists");
    await userEvent.click(within(dialog).getByRole("button", { name: "Cancel" }));
    expect(onOpenChange).toHaveBeenCalledWith(false);
  });

  it("does not submit while busy", async () => {
    const { onSubmit, dialog } = open({ busy: true });
    expect(within(dialog).getByRole("button", { name: "Add zone" })).toBeDisabled();
    expect(within(dialog).getByRole("button", { name: "Cancel" })).toBeDisabled();
    expect(onSubmit).not.toHaveBeenCalled();
  });
});
