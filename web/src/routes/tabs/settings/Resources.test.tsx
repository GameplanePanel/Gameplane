import { describe, it, expect, vi } from "vitest";
import { render, screen, fireEvent } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { ResourcesSection } from "./Resources";
import { makeServer } from "@/test/factories";
import type { ResourceRequirements } from "@/types";

function withResources(resources: ResourceRequirements) {
  const server = makeServer();
  return { ...server, spec: { ...server.spec, resources } };
}

const guaranteed: ResourceRequirements = {
  requests: { cpu: "2", memory: "4Gi" },
  limits: { cpu: "2", memory: "4Gi" },
};

const burstable: ResourceRequirements = {
  requests: { cpu: "500m", memory: "2Gi" },
  limits: { cpu: "2", memory: "4Gi" },
};

function commit(label: string, value: string) {
  const input = screen.getByLabelText(label);
  fireEvent.change(input, { target: { value } });
  fireEvent.blur(input);
}

describe("ResourcesSection", () => {
  it("renders default CPU and memory values when no resources set", () => {
    render(<ResourcesSection draft={makeServer()} onChange={() => {}} />);
    // Defaults are 2 CPU / 4 Gi.
    expect(screen.getByLabelText("CPU value")).toHaveValue(2);
    expect(screen.getByLabelText("Memory value")).toHaveValue(4);
  });

  it("changing CPU slider updates draft to a quantity", () => {
    const onChange = vi.fn();
    render(<ResourcesSection draft={makeServer()} onChange={onChange} />);
    const cpuInput = screen.getByLabelText("CPU value");
    fireEvent.change(cpuInput, { target: { value: "4" } });
    fireEvent.blur(cpuInput);
    const lastCall = onChange.mock.calls.at(-1)![0];
    expect(lastCall.spec.resources.requests.cpu).toBe("4");
    expect(lastCall.spec.resources.limits.cpu).toBe("4");
  });

  it("fractional CPU produces a milli-string", () => {
    const onChange = vi.fn();
    render(<ResourcesSection draft={makeServer()} onChange={onChange} />);
    const cpuInput = screen.getByLabelText("CPU value");
    fireEvent.change(cpuInput, { target: { value: "0.5" } });
    fireEvent.blur(cpuInput);
    const lastCall = onChange.mock.calls.at(-1)![0];
    expect(lastCall.spec.resources.requests.cpu).toBe("500m");
  });

  it("memory slider sets memory limits", () => {
    const onChange = vi.fn();
    render(<ResourcesSection draft={makeServer()} onChange={onChange} />);
    const memInput = screen.getByLabelText("Memory value");
    fireEvent.change(memInput, { target: { value: "8" } });
    fireEvent.blur(memInput);
    const lastCall = onChange.mock.calls.at(-1)![0];
    expect(lastCall.spec.resources.requests.memory).toBe("8Gi");
  });

  it("rejects an invalid storage size with an error message", () => {
    const onChange = vi.fn();
    render(
      <ResourcesSection
        draft={{
          ...makeServer(),
          spec: { ...makeServer().spec, storage: { size: "10Pi-bad" } },
        }}
        onChange={onChange}
      />,
    );
    expect(screen.getByText(/Invalid quantity/i)).toBeInTheDocument();
  });

  it("typing valid storage sets spec.storage.size", () => {
    const onChange = vi.fn();
    render(<ResourcesSection draft={makeServer()} onChange={onChange} />);
    const sizeInput = screen.getByLabelText("Storage size value");
    fireEvent.change(sizeInput, { target: { value: "20" } });
    fireEvent.blur(sizeInput);
    const lastCall = onChange.mock.calls.at(-1)![0];
    expect(lastCall.spec.storage.size).toBe("20Gi");
  });

  it("clearing storage size leaves storage undefined", () => {
    const onChange = vi.fn();
    render(
      <ResourcesSection
        draft={{
          ...makeServer(),
          spec: { ...makeServer().spec, storage: { size: "5Gi" } },
        }}
        onChange={onChange}
      />,
    );
    const sizeInput = screen.getByLabelText("Storage size value");
    fireEvent.change(sizeInput, { target: { value: "" } });
    fireEvent.blur(sizeInput);
    const lastCall = onChange.mock.calls.at(-1)![0];
    expect(lastCall.spec.storage).toBeUndefined();
  });

  it("shows 1536Mi as 1536 MiB and keeps it unchanged when only focused", () => {
    const onChange = vi.fn();
    render(
      <ResourcesSection
        draft={{ ...makeServer(), spec: { ...makeServer().spec, storage: { size: "1536Mi" } } }}
        onChange={onChange}
      />,
    );
    const sizeInput = screen.getByLabelText("Storage size value");
    expect(sizeInput).toHaveValue(1536);
    expect((screen.getByLabelText("Storage size unit") as HTMLSelectElement).value).toBe("Mi");
    fireEvent.focus(sizeInput);
    fireEvent.blur(sizeInput);
    expect(onChange).not.toHaveBeenCalled();
  });

  it("switching the storage unit does not change the stored size", () => {
    const onChange = vi.fn();
    render(
      <ResourcesSection
        draft={{ ...makeServer(), spec: { ...makeServer().spec, storage: { size: "1536Mi" } } }}
        onChange={onChange}
      />,
    );
    fireEvent.change(screen.getByLabelText("Storage size unit"), { target: { value: "Gi" } });
    expect(screen.getByLabelText("Storage size value")).toHaveValue(1.5);
    expect(onChange).not.toHaveBeenCalled();
  });

  it("typing a fraction of a GiB emits a whole MiB quantity", () => {
    const onChange = vi.fn();
    render(
      <ResourcesSection
        draft={{ ...makeServer(), spec: { ...makeServer().spec, storage: { size: "10Gi" } } }}
        onChange={onChange}
      />,
    );
    const sizeInput = screen.getByLabelText("Storage size value");
    fireEvent.change(sizeInput, { target: { value: "1.5" } });
    fireEvent.blur(sizeInput);
    expect(onChange.mock.calls.at(-1)![0].spec.storage.size).toBe("1536Mi");
  });

  it("shows the storage the data is on, not the one in the spec", () => {
    const server = makeServer({ spec: { ...makeServer().spec, storage: { storageClassName: "typed-later" } }, status: { storageClassName: "hdd" } });
    render(<ResourcesSection draft={server} onChange={() => {}} />);
    expect(screen.getByTestId("storage-class")).toHaveTextContent(/^hdd$/);
    expect(screen.queryByText("typed-later")).not.toBeInTheDocument();
  });

  it("says when the storage does not exist yet and offers no field to edit it", () => {
    render(<ResourcesSection draft={makeServer()} onChange={() => {}} />);
    expect(screen.getByTestId("storage-class")).toHaveTextContent("Not created yet");
    expect(screen.queryByRole("textbox", { name: /storage ?class/i })).not.toBeInTheDocument();
    expect(screen.getByRole("link", { name: "How to move a server" })).toHaveAttribute("href", expect.stringContaining("gameplane.net/docs/"));
  });

  it.each([["80", "80Gi"], ["", undefined]])("a size edit to %j keeps every other storage field", (typed, size) => {
    const onChange = vi.fn();
    const saved = {
      storageClassName: "hdd", mountPath: "/data",
      extra: [{ name: "worlds", mountPath: "/worlds" }],
      dataSource: { volumeSnapshot: { name: "snap-1" } },
    };
    const server = makeServer();
    render(<ResourcesSection draft={{ ...server, spec: { ...server.spec, storage: { size: "20Gi", ...saved } } }} onChange={onChange} />);
    const input = screen.getByLabelText("Storage size value");
    fireEvent.change(input, { target: { value: typed } });
    fireEvent.blur(input);
    expect(onChange.mock.calls.at(-1)![0].spec.storage).toEqual(size ? { size, ...saved } : saved);
  });

  it("renders storage section when storage already set", () => {
    render(
      <ResourcesSection
        draft={{
          ...makeServer(),
          spec: {
            ...makeServer().spec,
            storage: { size: "50Gi", storageClassName: "fast-ssd", mountPath: "/data" },
          },
          status: { ...makeServer().status, storageClassName: "fast-ssd" },
        }}
        onChange={() => {}}
      />,
    );
    expect(screen.getByLabelText("Storage size value")).toHaveValue(50);
    expect((screen.getByLabelText("Storage size unit") as HTMLSelectElement).value).toBe("Gi");
    expect(screen.getByText("fast-ssd")).toBeInTheDocument();
  });

  it("CPU slider to 0 clamps to the 100m floor", () => {
    const onChange = vi.fn();
    render(<ResourcesSection draft={makeServer()} onChange={onChange} />);
    const cpuInput = screen.getByLabelText("CPU value");
    // ResourceInput's CPU_DEFAULTS floors the slider at 0.1 cores (100m) —
    // a raw DOM value of "0" (below the slider's own min) still gets
    // clamped there by emitBase, it never reaches true zero.
    fireEvent.change(cpuInput, { target: { value: "0" } });
    fireEvent.blur(cpuInput);
    const lastCall = onChange.mock.calls.at(-1)![0];
    expect(lastCall.spec.resources.requests.cpu).toBe("100m");
  });

  it("memory slider min value", () => {
    const onChange = vi.fn();
    render(<ResourcesSection draft={makeServer()} onChange={onChange} />);
    const memInput = screen.getByLabelText("Memory value");
    fireEvent.change(memInput, { target: { value: "1" } });
    fireEvent.blur(memInput);
    const lastCall = onChange.mock.calls.at(-1)![0];
    expect(lastCall.spec.resources.requests.memory).toBe("1Gi");
  });

  it("preserves storage config when updating resources", () => {
    const onChange = vi.fn();
    render(
      <ResourcesSection
        draft={{
          ...makeServer(),
          spec: {
            ...makeServer().spec,
            storage: { size: "10Gi" },
          },
        }}
        onChange={onChange}
      />,
    );
    const cpuInput = screen.getByLabelText("CPU value");
    fireEvent.change(cpuInput, { target: { value: "8" } });
    fireEvent.blur(cpuInput);
    const lastCall = onChange.mock.calls.at(-1)![0];
    expect(lastCall.spec.storage.size).toBe("10Gi");
    expect(lastCall.spec.resources.requests.cpu).toBe("8");
  });

  describe("reserve less than the limit", () => {
    const switchName = { name: "Reserve less than the limit" };

    it("is off by default and hides the reserved fields", () => {
      render(<ResourcesSection draft={withResources(guaranteed)} onChange={() => {}} />);
      expect(screen.getByRole("switch", switchName)).not.toBeChecked();
      expect(screen.queryByLabelText("Reserved CPU value")).not.toBeInTheDocument();
      expect(screen.queryByLabelText("Reserved memory value")).not.toBeInTheDocument();
    });

    it("switching on shows the reserved fields at the limits without changing the draft", async () => {
      const onChange = vi.fn();
      render(<ResourcesSection draft={withResources(guaranteed)} onChange={onChange} />);
      await userEvent.click(screen.getByRole("switch", switchName));
      expect(screen.getByRole("switch", switchName)).toBeChecked();
      expect(screen.getByLabelText("Reserved CPU value")).toHaveValue(2);
      expect(screen.getByLabelText("Reserved memory value")).toHaveValue(4);
      expect(screen.getByText("Limit: the most CPU this server can use.")).toBeInTheDocument();
      expect(screen.getByText("Limit: the most memory this server can use.")).toBeInTheDocument();
      expect(onChange).not.toHaveBeenCalled();
    });

    it("lowering the reserved CPU writes requests below the limits", async () => {
      const onChange = vi.fn();
      render(<ResourcesSection draft={withResources(guaranteed)} onChange={onChange} />);
      await userEvent.click(screen.getByRole("switch", switchName));
      commit("Reserved CPU value", "0.5");
      expect(onChange.mock.calls.at(-1)![0].spec.resources).toEqual({
        requests: { cpu: "500m", memory: "4Gi" },
        limits: { cpu: "2", memory: "4Gi" },
      });
    });

    it("a reserved memory of 0 reserves nothing", async () => {
      const onChange = vi.fn();
      render(<ResourcesSection draft={withResources(guaranteed)} onChange={onChange} />);
      await userEvent.click(screen.getByRole("switch", switchName));
      commit("Reserved memory value", "0");
      expect(onChange.mock.calls.at(-1)![0].spec.resources).toEqual({
        requests: { cpu: "2", memory: "0Gi" },
        limits: { cpu: "2", memory: "4Gi" },
      });
    });

    it("opens switched on when the saved requests are below the limits", () => {
      render(<ResourcesSection draft={withResources(burstable)} onChange={() => {}} />);
      expect(screen.getByRole("switch", switchName)).toBeChecked();
      // 500m shows in its natural mCPU unit.
      expect(screen.getByLabelText("Reserved CPU value")).toHaveValue(500);
      expect(screen.getByLabelText("Reserved memory value")).toHaveValue(2);
      expect(screen.getByLabelText("CPU value")).toHaveValue(2);
      expect(screen.getByLabelText("Memory value")).toHaveValue(4);
    });

    it("lowering a limit below its reservation lowers the reservation too", () => {
      const onChange = vi.fn();
      const draft = withResources({
        requests: { cpu: "1500m", memory: "3Gi" },
        limits: { cpu: "4", memory: "4Gi" },
      });
      const { unmount } = render(<ResourcesSection draft={draft} onChange={onChange} />);
      commit("CPU value", "1");
      expect(onChange.mock.calls.at(-1)![0].spec.resources).toEqual({
        requests: { cpu: "1", memory: "3Gi" },
        limits: { cpu: "1", memory: "4Gi" },
      });
      unmount();

      render(<ResourcesSection draft={draft} onChange={onChange} />);
      commit("Memory value", "2");
      expect(onChange.mock.calls.at(-1)![0].spec.resources).toEqual({
        requests: { cpu: "1500m", memory: "2Gi" },
        limits: { cpu: "4", memory: "2Gi" },
      });
    });

    it("raising a limit keeps the reservation", () => {
      const onChange = vi.fn();
      const { unmount } = render(<ResourcesSection draft={withResources(burstable)} onChange={onChange} />);
      commit("CPU value", "4");
      expect(onChange.mock.calls.at(-1)![0].spec.resources).toEqual({
        requests: { cpu: "500m", memory: "2Gi" },
        limits: { cpu: "4", memory: "4Gi" },
      });
      unmount();

      render(<ResourcesSection draft={withResources(burstable)} onChange={onChange} />);
      commit("Memory value", "8");
      expect(onChange.mock.calls.at(-1)![0].spec.resources).toEqual({
        requests: { cpu: "500m", memory: "2Gi" },
        limits: { cpu: "2", memory: "8Gi" },
      });
    });

    it("switching off puts the requests back on the limits", async () => {
      const onChange = vi.fn();
      render(<ResourcesSection draft={withResources(burstable)} onChange={onChange} />);
      await userEvent.click(screen.getByRole("switch", switchName));
      expect(onChange.mock.calls.at(-1)![0].spec.resources).toEqual(guaranteed);
    });

    it("switching off before lowering anything leaves the draft alone", async () => {
      const onChange = vi.fn();
      render(<ResourcesSection draft={withResources(guaranteed)} onChange={onChange} />);
      await userEvent.click(screen.getByRole("switch", switchName));
      await userEvent.click(screen.getByRole("switch", switchName));
      expect(screen.getByRole("switch", switchName)).not.toBeChecked();
      expect(screen.queryByLabelText("Reserved CPU value")).not.toBeInTheDocument();
      expect(onChange).not.toHaveBeenCalled();
    });

    // CPU has a reservation but no limit (e.g. edited with kubectl); memory
    // reserves less than its limit, so the switch opens on.
    const cpuWithoutLimit: ResourceRequirements = {
      requests: { cpu: "500m", memory: "1Gi" },
      limits: { memory: "2Gi" },
    };

    it("editing a reservation never adds a limit the server did not have", () => {
      const onChange = vi.fn();
      render(<ResourcesSection draft={withResources(cpuWithoutLimit)} onChange={onChange} />);
      commit("Reserved memory value", "0.5");
      expect(onChange.mock.calls.at(-1)![0].spec.resources).toEqual({
        requests: { cpu: "500m", memory: "512Mi" },
        limits: { memory: "2Gi" },
      });
      // 500m shows in mCPU, so the typed value is in millicores.
      commit("Reserved CPU value", "250");
      expect(onChange.mock.calls.at(-1)![0].spec.resources).toEqual({
        requests: { cpu: "250m", memory: "1Gi" },
        limits: { memory: "2Gi" },
      });
    });

    it("switching off copies only the saved limits onto the requests", async () => {
      const onChange = vi.fn();
      render(<ResourcesSection draft={withResources(cpuWithoutLimit)} onChange={onChange} />);
      await userEvent.click(screen.getByRole("switch", switchName));
      expect(onChange.mock.calls.at(-1)![0].spec.resources).toEqual({
        requests: { cpu: "500m", memory: "2Gi" },
        limits: { memory: "2Gi" },
      });
    });
  });
});
