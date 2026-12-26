import { describe, it, expect, vi } from "vitest";
import type { ReactNode } from "react";
import { screen, fireEvent } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { renderWithQuery } from "@/test/render";

vi.mock("@tanstack/react-router", () => ({
  Link: ({ children, to, params, search, ...rest }: { children: ReactNode; to: string; params?: Record<string, string>; search?: Record<string, unknown> } & Record<string, unknown>) => {
    let href = to;
    // Replace $key placeholders with values from params
    if (params) {
      Object.entries(params).forEach(([key, value]) => {
        href = href.replace(`$${key}`, value);
      });
    }
    // Append search query string
    if (search && Object.keys(search).length > 0) {
      const queryParams = new URLSearchParams();
      Object.entries(search).forEach(([key, value]) => {
        if (value !== undefined && value !== null) {
          queryParams.set(key, String(value));
        }
      });
      href = `${href}?${queryParams.toString()}`;
    }
    return (
      <a href={href} {...rest}>
        {children}
      </a>
    );
  },
}));

import { NetworkingSection } from "./Networking";
import { makeServer } from "@/test/factories";

const baseDraft = makeServer();

describe("NetworkingSection KVEditor (service annotations)", () => {
  it("Add button is disabled until a key is entered", async () => {
    const onChange = vi.fn();
    renderWithQuery(<NetworkingSection draft={baseDraft} onChange={onChange} />);
    const addBtn = screen.getByRole("button", { name: "Add" });
    expect(addBtn).toBeDisabled();
    const keyInput = screen.getByPlaceholderText(/service\.beta/i);
    await userEvent.type(keyInput, "external-dns");
    expect(addBtn).toBeEnabled();
  });

  it("Adding a KV entry persists service annotations", async () => {
    const onChange = vi.fn();
    renderWithQuery(<NetworkingSection draft={baseDraft} onChange={onChange} />);
    const keyInput = screen.getByPlaceholderText(/service\.beta/i);
    const valueInput = screen.getByPlaceholderText("value");
    await userEvent.type(keyInput, "k");
    await userEvent.type(valueInput, "v");
    await userEvent.click(screen.getByRole("button", { name: "Add" }));
    const lastCall = onChange.mock.calls.at(-1)![0];
    expect(lastCall.spec.networking.serviceAnnotations).toEqual({ k: "v" });
  });

  it("Removing a service annotation drops it", async () => {
    const draft = {
      ...baseDraft,
      spec: {
        ...baseDraft.spec,
        networking: { serviceAnnotations: { team: "ops" } },
      },
    };
    const onChange = vi.fn();
    renderWithQuery(<NetworkingSection draft={draft} onChange={onChange} />);
    expect(screen.getByText("team")).toBeInTheDocument();
    // Two Remove buttons exist (KV remove, plus per-port remove if any).
    const removes = screen.getAllByLabelText(/Remove/i);
    await userEvent.click(removes[0]);
    const lastCall = onChange.mock.calls.at(-1)![0];
    expect(lastCall.spec.networking).toBeUndefined();
  });
});

describe("NetworkingSection PortOverridesEditor", () => {
  it("'Add override' appends an empty PortOverride row", async () => {
    const onChange = vi.fn();
    renderWithQuery(<NetworkingSection draft={baseDraft} onChange={onChange} />);
    await userEvent.click(screen.getByRole("button", { name: /Add override/i }));
    const lastCall = onChange.mock.calls.at(-1)![0];
    expect(lastCall.spec.networking.portOverrides).toEqual([{ name: "" }]);
  });

  it("Editing servicePort writes a numeric override", () => {
    const draft = {
      ...baseDraft,
      spec: {
        ...baseDraft.spec,
        networking: { portOverrides: [{ name: "game" }] },
      },
    };
    const onChange = vi.fn();
    renderWithQuery(<NetworkingSection draft={draft} onChange={onChange} />);
    const inputs = screen.getAllByRole("textbox");
    // textboxes: hostname (empty default) + KV key + KV value + port name +
    // service port + nodeport. For simplicity, target by placeholder.
    const sp = screen.getAllByPlaceholderText("—")[0];
    fireEvent.change(sp, { target: { value: "30000" } });
    const lastCall = onChange.mock.calls.at(-1)![0];
    expect(lastCall.spec.networking.portOverrides[0].servicePort).toBe(30000);
    expect(inputs.length).toBeGreaterThan(0);
  });

  it("Removing a PortOverride row drops it", async () => {
    const draft = {
      ...baseDraft,
      spec: {
        ...baseDraft.spec,
        networking: { portOverrides: [{ name: "game" }] },
      },
    };
    const onChange = vi.fn();
    renderWithQuery(<NetworkingSection draft={draft} onChange={onChange} />);
    const removes = screen.getAllByTitle(/Remove/i);
    // The PortOverride remove is the only Remove button when no KV
    // entries exist, so removes[0] targets the row.
    await userEvent.click(removes[0]);
    const lastCall = onChange.mock.calls.at(-1)![0];
    expect(lastCall.spec.networking).toBeUndefined();
  });
});

describe("NetworkingSection AddressInUse rendering (T065)", () => {
  it("covers explicit-address field and renders AddressInUse message with link to conflicting server", () => {
    const draft = {
      ...baseDraft,
      spec: {
        ...baseDraft.spec,
        networking: { address: "203.0.113.50" },
      },
      status: {
        conditionArgs: { AddressAssignment: { address: "203.0.113.50", server: "competing-server", serverUID: "same-namespace-uid" } },
        conditions: [
          {
            type: "AddressAssignment",
            status: "False",
            reason: "AddressInUse",
            message:
              'Requested address "203.0.113.50" is already in use by GameServer "competing-server".',
          },
        ],
      },
    };
    const onChange = vi.fn();
    renderWithQuery(<NetworkingSection draft={draft} onChange={onChange} />);

    // Verify the explicit-address field exists and shows the requested value
    const addressInput = screen.getByPlaceholderText(
      "e.g. 203.0.113.50",
    ) as HTMLInputElement;
    expect(addressInput).toBeInTheDocument();
    expect(addressInput.value).toBe("203.0.113.50");

    // Verify the AddressInUse condition is rendered with a link to the conflicting server
    expect(screen.getByText("Error")).toBeInTheDocument();
    const link = screen.getByRole("link", { name: 'GameServer "competing-server"' });
    expect(link).toBeInTheDocument();
    expect(link).toHaveAttribute("href", expect.stringContaining("/servers/competing-server"));
    expect(link).toHaveAttribute("href", expect.stringContaining("uid=same-namespace-uid"));
  });

  it("renders a link to cross-namespace conflicting server with correct namespace", () => {
    const draft = {
      ...baseDraft,
      spec: {
        ...baseDraft.spec,
        networking: { address: "203.0.113.50" },
      },
      status: {
        conditionArgs: { AddressAssignment: { address: "203.0.113.50", server: "other-ns/other-server", serverUID: "other-namespace-uid" } },
        conditions: [
          {
            type: "AddressAssignment",
            status: "False",
            reason: "AddressInUse",
            message:
              'Requested address "203.0.113.50" is already in use by GameServer "other-ns/other-server".',
          },
        ],
      },
    };
    const onChange = vi.fn();
    renderWithQuery(<NetworkingSection draft={draft} onChange={onChange} />);

    // Verify the link is rendered to the conflicting server in the other namespace
    const link = screen.getByRole("link", { name: 'GameServer "other-server"' });
    expect(link).toBeInTheDocument();
    // The href should contain the server name, and the search params should include the correct namespace
    expect(link).toHaveAttribute("href", expect.stringContaining("/servers/other-server"));
    expect(link).toHaveAttribute("href", expect.stringContaining("ns=other-ns"));
    expect(link).toHaveAttribute("href", expect.stringContaining("uid=other-namespace-uid"));
  });

  it.each([undefined, "", " "])("hides an unverified conflict in both the message and arguments (UID %s)", serverUID => {
    const draft = {
      ...baseDraft,
      spec: { ...baseDraft.spec, networking: { address: "203.0.113.50" } },
      status: {
        conditionArgs: {AddressAssignment: { address: "203.0.113.50", server: "production", ...(serverUID === undefined ? {} : {serverUID}) }},
        conditions: [{ type: "AddressAssignment", status: "False", reason: "AddressInUse",
          message: 'Requested address "203.0.113.50" is already in use by GameServer "production".' }],
      },
    };
    renderWithQuery(<NetworkingSection draft={draft} onChange={() => {}} />);
    expect(screen.getByText("The requested address is already in use.")).toBeVisible();
    expect(screen.queryByText(/production/)).toBeNull();
    expect(screen.queryByRole("link", { name: /GameServer/ })).toBeNull();
  });
});
