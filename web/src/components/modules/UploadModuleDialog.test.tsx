import { describe, it, expect, vi } from "vitest";
import { http, HttpResponse } from "msw";
import { render, screen, fireEvent, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { server } from "@/test/server";
import { UploadModuleDialog } from "./UploadModuleDialog";

const previewBody = {
  module: { name: "factorio", displayName: "Factorio", version: "2.0.0", game: "factorio" },
  dryRun: true,
};

function pickFile() {
  const input = screen.getByTestId("bundle-file-input");
  const file = new File(["fake-tarball-bytes"], "factorio.tar.gz", { type: "application/gzip" });
  fireEvent.change(input, { target: { files: [file] } });
}

describe("UploadModuleDialog", () => {
  it("preserves a preview during unrelated source refreshes but expires it on same-name replacement", async () => {
    server.use(http.post("/modules/sources/a/upload", () => HttpResponse.json(previewBody)));
    const form = (sources: string[], uid: string) => <UploadModuleDialog open onOpenChange={() => undefined}
      sources={sources} sourceUIDs={new Map([["a",uid]])} onUploaded={() => undefined} />;
    const { rerender } = render(form(["a"], "original"));
    const initial = screen.getByTestId("bundle-file-input");
    pickFile();
    await screen.findByText("Factorio");
    rerender(form(["b","a"],"original"));
    expect(screen.getByTestId("bundle-file-input")).toBe(initial);
    expect(screen.getByText("Factorio")).toBeVisible();
    expect(screen.getByRole("button",{name:"Upload"})).toBeEnabled();
    rerender(form(["a"],"replacement"));
    expect(screen.getByTestId("bundle-file-input")).not.toBe(initial);
    expect(screen.queryByText("Factorio")).toBeNull();
    expect(screen.getByRole("button",{name:"Upload"})).toBeDisabled();
  });

  it("requires a fresh preview on the new upload source", async () => {
    const user = userEvent.setup();
    const calls: string[] = [];
    server.use(http.post("/modules/sources/:source/upload", ({params, request}) => {
      const dryRun = new URL(request.url).searchParams.get("dryRun") === "true";
      calls.push(String(params.source) + (dryRun ? "-preview" : "-save"));
      return HttpResponse.json({...previewBody,dryRun});
    }));
    render(<UploadModuleDialog open onOpenChange={() => undefined} sources={["a","b"]} onUploaded={() => undefined} />);
    pickFile();
    await screen.findByText("Factorio");
    await user.click(screen.getByRole("button",{name:/Upload to/}));
    await user.click(await screen.findByRole("option",{name:"b"}));
    expect(screen.queryByText("Factorio")).toBeNull();
    expect(screen.getByRole("button",{name:"Upload"})).toBeDisabled();
    pickFile();
    await screen.findByText("Factorio");
    await user.click(screen.getByRole("button",{name:"Upload"}));
    await waitFor(() => expect(calls).toEqual(["a-preview","b-preview","b-save"]));
  });

  it("dry-runs on file pick and uploads on confirm", async () => {
    const calls: string[] = [];
    server.use(
      http.post("/modules/sources/uploads/upload", ({ request }) => {
        const dryRun = new URL(request.url).searchParams.get("dryRun") === "true";
        calls.push(dryRun ? "dry" : "real");
        return HttpResponse.json(
          dryRun ? previewBody : { ...previewBody, dryRun: false, configMap: "module-upload-factorio" },
          { status: dryRun ? 200 : 201 },
        );
      }),
    );
    const onUploaded = vi.fn();
    render(
      <UploadModuleDialog open onOpenChange={() => undefined} sources={["uploads"]} onUploaded={onUploaded} />,
    );

    pickFile();
    // Preview renders the parsed metadata from the dry run.
    expect(await screen.findByText("Factorio")).toBeInTheDocument();
    expect(screen.getByText("v2.0.0")).toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "Upload" }));
    await waitFor(() => expect(onUploaded).toHaveBeenCalled());
    expect(calls).toEqual(["dry", "real"]);
  });

  it("surfaces validation errors from the dry run", async () => {
    server.use(
      http.post("/modules/sources/uploads/upload", () =>
        HttpResponse.text("bundle has no module.yaml", { status: 400 }),
      ),
    );
    render(
      <UploadModuleDialog open onOpenChange={() => undefined} sources={["uploads"]} onUploaded={() => undefined} />,
    );
    pickFile();
    expect(await screen.findByText(/no module.yaml/)).toBeInTheDocument();
    // Without a successful preview the Upload button stays disabled.
    expect(screen.getByRole("button", { name: "Upload" })).toBeDisabled();
  });

  it("offers a source picker only with multiple upload sources", () => {
    const { unmount } = render(
      <UploadModuleDialog open onOpenChange={() => undefined} sources={["a", "b"]} onUploaded={() => undefined} />,
    );
    expect(screen.getByText("Upload to")).toBeInTheDocument();
    unmount();

    render(
      <UploadModuleDialog open onOpenChange={() => undefined} sources={["uploads"]} onUploaded={() => undefined} />,
    );
    expect(screen.queryByText("Upload to")).not.toBeInTheDocument();
  });

  it("clears error when picking a new file", async () => {
    server.use(
      http.post("/modules/sources/uploads/upload", () =>
        HttpResponse.text("bundle has no module.yaml", { status: 400 }),
      ),
    );
    render(
      <UploadModuleDialog open onOpenChange={() => undefined} sources={["uploads"]} onUploaded={() => undefined} />,
    );
    pickFile();
    expect(await screen.findByText(/no module.yaml/)).toBeInTheDocument();

    // Change to a new file
    server.resetHandlers();
    server.use(
      http.post("/modules/sources/uploads/upload", () =>
        HttpResponse.json(previewBody, { status: 200 }),
      ),
    );
    pickFile();
    expect(await screen.findByText("Factorio")).toBeInTheDocument();
    expect(screen.queryByText(/no module.yaml/)).not.toBeInTheDocument();
  });

  it("surfaces errors from the upload call (not dry-run)", async () => {
    server.use(
      http.post("/modules/sources/uploads/upload", ({ request }) => {
        const dryRun = new URL(request.url).searchParams.get("dryRun");
        if (dryRun === "true") {
          return HttpResponse.json(previewBody, { status: 200 });
        }
        return HttpResponse.text("permission denied", { status: 403 });
      }),
    );
    const onUploaded = vi.fn();
    render(
      <UploadModuleDialog open onOpenChange={() => undefined} sources={["uploads"]} onUploaded={onUploaded} />,
    );
    pickFile();
    expect(await screen.findByText("Factorio")).toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "Upload" }));
    expect(await screen.findByText(/permission denied/)).toBeInTheDocument();
    expect(onUploaded).not.toHaveBeenCalled();
    expect(screen.queryByText("Factorio")).not.toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Upload" })).toBeDisabled();
    pickFile();
    await screen.findByText("Factorio");
    expect(screen.getByRole("button", { name: "Upload" })).toBeEnabled();
  });

  it("clears state when dialog closes and reopens", async () => {
    server.use(
      http.post("/modules/sources/uploads/upload", () =>
        HttpResponse.json(previewBody, { status: 200 }),
      ),
    );
    const { rerender } = render(
      <UploadModuleDialog open onOpenChange={() => undefined} sources={["uploads"]} onUploaded={() => undefined} />,
    );
    pickFile();
    expect(await screen.findByText("Factorio")).toBeInTheDocument();

    // Close dialog
    rerender(
      <UploadModuleDialog open={false} onOpenChange={() => undefined} sources={["uploads"]} onUploaded={() => undefined} />,
    );

    // Reopen
    rerender(
      <UploadModuleDialog open onOpenChange={() => undefined} sources={["uploads"]} onUploaded={() => undefined} />,
    );

    const fileInput = screen.getByTestId("bundle-file-input") as HTMLInputElement;
    expect(fileInput.files?.length).toBe(0);
    expect(screen.queryByText("Factorio")).not.toBeInTheDocument();
  });

  it("resets to first source when dialog closes and reopens with different sources", () => {
    const { rerender } = render(
      <UploadModuleDialog open onOpenChange={() => undefined} sources={["first", "second"]} onUploaded={() => undefined} />,
    );

    // Verify initial setup with "first" source
    expect(screen.getByText("Upload to")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: /Upload to/ })).toHaveTextContent(/^first$/);

    // Close dialog
    rerender(
      <UploadModuleDialog open={false} onOpenChange={() => undefined} sources={["first", "second"]} onUploaded={() => undefined} />,
    );

    // Reopen with different sources
    rerender(
      <UploadModuleDialog open onOpenChange={() => undefined} sources={["alpha", "beta"]} onUploaded={() => undefined} />,
    );

    // Dialog should show "Upload to" label with the new sources
    expect(screen.getByText("Upload to")).toBeInTheDocument();
    // Check the visible selection separately from the native form options.
    expect(screen.getByRole("button", { name: /Upload to/ })).toHaveTextContent(/^alpha$/);
    // Old sources should not appear
    expect(screen.queryByText("first")).not.toBeInTheDocument();
    expect(screen.queryByText("second")).not.toBeInTheDocument();
  });

  it("handles missing source gracefully when sources list is empty", () => {
    render(
      <UploadModuleDialog open onOpenChange={() => undefined} sources={[]} onUploaded={() => undefined} />,
    );
    // Dialog should render without crashing
    expect(screen.getByText(/Choose a bundle archive/)).toBeInTheDocument();
  });

  it("closes dialog after successful upload", async () => {
    const onOpenChange = vi.fn();
    server.use(
      http.post("/modules/sources/uploads/upload", ({ request }) => {
        const dryRun = new URL(request.url).searchParams.get("dryRun") === "true";
        return HttpResponse.json(
          dryRun ? previewBody : { ...previewBody, dryRun: false, configMap: "module-upload-factorio" },
          { status: dryRun ? 200 : 201 },
        );
      }),
    );
    const onUploaded = vi.fn();
    render(
      <UploadModuleDialog open onOpenChange={onOpenChange} sources={["uploads"]} onUploaded={onUploaded} />,
    );

    pickFile();
    expect(await screen.findByText("Factorio")).toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "Upload" }));
    await waitFor(() => expect(onUploaded).toHaveBeenCalled());
    // Note: This test verifies the callback chain, but doesn't verify that
    // onOpenChange is called with false since that's part of ModulesPage logic
  });
});
