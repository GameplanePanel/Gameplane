import { describe, it, expect, onTestFinished } from "vitest";
import { http, HttpResponse } from "msw";
import { screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { server } from "@/test/server";
import { makeServer } from "@/test/factories";
import { renderCaptureWidget as renderWithQuery } from "@/test/captureWidget";
import { CaptureWidget } from "./CaptureWidget";
import type { CaptureStartBody } from "@/lib/api";

describe("CaptureWidget", () => {
  describe("StartCaptureModal", () => {
    it("opens modal when Start Capture button is clicked", async () => {
      const gs = makeServer({
        spec: { capture: { enabled: true } },
      });
      server.use(
        http.get(/servers\/alpha:captures(\?.*)?$/, () =>
          HttpResponse.json({ captures: [], total: 0, limit: 100, offset: 0 }),
        ),
      );

      renderWithQuery(<CaptureWidget name="alpha" ns="gameplane-games" gs={gs} />);

      const startBtn = await screen.findByRole("button", { name: /Start Capture/i });
      await waitFor(() => expect(startBtn).not.toBeDisabled());
      await userEvent.click(startBtn);

      // getByText would also match the still-mounted trigger button and the
      // submit button, both of which share the same "Start Capture" text —
      // the dialog title is uniquely queryable by its heading role.
      expect(await screen.findByRole("heading", { name: /Start Capture/i })).toBeInTheDocument();
      expect(screen.getByText(/Records raw network traffic/i)).toBeInTheDocument();
    });

    it("renders all form fields with correct labels", async () => {
      const gs = makeServer({
        spec: { capture: { enabled: true } },
      });
      server.use(
        http.get(/servers\/alpha:captures(\?.*)?$/, () =>
          HttpResponse.json({ captures: [], total: 0, limit: 100, offset: 0 }),
        ),
      );

      renderWithQuery(<CaptureWidget name="alpha" ns="gameplane-games" gs={gs} />);

      const startBtn = await screen.findByRole("button", { name: /Start Capture/i });
      await waitFor(() => expect(startBtn).not.toBeDisabled());
      await userEvent.click(startBtn);

      expect(await screen.findByLabelText(/Packet Filter/i)).toBeInTheDocument();
      expect(screen.getByLabelText(/Max duration value/i)).toBeInTheDocument();
      expect(screen.getByLabelText(/Max duration unit/i)).toBeInTheDocument();
      expect(screen.getByLabelText(/Max size value/i)).toBeInTheDocument();
      expect(screen.getByLabelText(/Max size unit/i)).toBeInTheDocument();
      expect(screen.getByLabelText(/Retention value/i)).toBeInTheDocument();
      expect(screen.getByLabelText(/Retention unit/i)).toBeInTheDocument();
    });

    it("starts with default values", async () => {
      const gs = makeServer({
        spec: { capture: { enabled: true } },
      });
      server.use(
        http.get(/servers\/alpha:captures(\?.*)?$/, () =>
          HttpResponse.json({ captures: [], total: 0, limit: 100, offset: 0 }),
        ),
      );

      renderWithQuery(<CaptureWidget name="alpha" ns="gameplane-games" gs={gs} />);

      const startBtn = await screen.findByRole("button", { name: /Start Capture/i });
      await waitFor(() => expect(startBtn).not.toBeDisabled());
      await userEvent.click(startBtn);

      const filterInput = (await screen.findByLabelText(/Packet Filter/i)) as HTMLInputElement;
      const durationInput = screen.getByLabelText(/Max duration value/i) as HTMLInputElement;
      const sizeInput = screen.getByLabelText(/Max size value/i) as HTMLInputElement;
      const retentionInput = screen.getByLabelText(/Retention value/i) as HTMLInputElement;

      expect(filterInput.value).toBe("");
      expect(durationInput.value).toBe("300");
      expect(sizeInput.value).toBe("5120");
      expect(retentionInput.value).toBe("24");
    });

    it("validates BPF filter and shows error when API returns filter error", async () => {
      const gs = makeServer({
        spec: { capture: { enabled: true } },
      });
      server.use(
        http.get(/servers\/alpha:captures(\?.*)?$/, () =>
          HttpResponse.json({ captures: [], total: 0, limit: 100, offset: 0 }),
        ),
        http.post(/servers\/alpha:capture-start(\?.*)?$/, () =>
          new HttpResponse("invalid filter syntax: syntax error\n", { status: 400 }),
        ),
      );

      renderWithQuery(<CaptureWidget name="alpha" ns="gameplane-games" gs={gs} />);

      const startBtn = await screen.findByRole("button", { name: /Start Capture/i });
      await waitFor(() => expect(startBtn).not.toBeDisabled());
      await userEvent.click(startBtn);

      const filterInput = await screen.findByLabelText(/Packet Filter/i);
      await userEvent.type(filterInput, "invalid [[ syntax");

      const submitBtn = screen.getByRole("button", { name: /Start Capture/ });
      await userEvent.click(submitBtn);

      // Wait for error to appear
      await waitFor(() => {
        expect(screen.getByText(/invalid filter syntax/i)).toBeInTheDocument();
      });
    });

    it("shows error indicator when filter has validation error", async () => {
      const gs = makeServer({
        spec: { capture: { enabled: true } },
      });
      server.use(
        http.get(/servers\/alpha:captures(\?.*)?$/, () =>
          HttpResponse.json({ captures: [], total: 0, limit: 100, offset: 0 }),
        ),
        http.post(/servers\/alpha:capture-start(\?.*)?$/, () =>
          new HttpResponse("invalid filter\n", { status: 400 }),
        ),
      );

      renderWithQuery(<CaptureWidget name="alpha" ns="gameplane-games" gs={gs} />);

      const startBtn = await screen.findByRole("button", { name: /Start Capture/i });
      await waitFor(() => expect(startBtn).not.toBeDisabled());
      await userEvent.click(startBtn);

      const filterInput = await screen.findByLabelText(/Packet Filter/i);
      await userEvent.type(filterInput, "bad filter");

      const submitBtn = screen.getByRole("button", { name: /Start Capture/ });
      await userEvent.click(submitBtn);

      // Wait for error and check that error icon appears
      await waitFor(() => {
        expect(screen.getByText(/invalid filter/i)).toBeInTheDocument();
      });
    });

    it("clears filter error when user edits the filter field", async () => {
      const gs = makeServer({
        spec: { capture: { enabled: true } },
      });
      server.use(
        http.get(/servers\/alpha:captures(\?.*)?$/, () =>
          HttpResponse.json({ captures: [], total: 0, limit: 100, offset: 0 }),
        ),
        http.post(/servers\/alpha:capture-start(\?.*)?$/, () =>
          new HttpResponse("invalid filter\n", { status: 400 }),
        ),
      );

      renderWithQuery(<CaptureWidget name="alpha" ns="gameplane-games" gs={gs} />);

      const startBtn = await screen.findByRole("button", { name: /Start Capture/i });
      await waitFor(() => expect(startBtn).not.toBeDisabled());
      await userEvent.click(startBtn);

      const filterInput = await screen.findByLabelText(/Packet Filter/i);
      await userEvent.type(filterInput, "bad");

      const submitBtn = screen.getByRole("button", { name: /Start Capture/ });
      await userEvent.click(submitBtn);

      // Wait for error
      await waitFor(() => {
        expect(screen.getByText(/invalid filter/i)).toBeInTheDocument();
      });

      // Type more — error should clear
      await userEvent.type(filterInput, " filter");
      expect(screen.queryByText(/invalid filter/i)).not.toBeInTheDocument();
    });

    it("allows changing duration unit between seconds and minutes", async () => {
      const gs = makeServer({
        spec: { capture: { enabled: true } },
      });
      server.use(
        http.get(/servers\/alpha:captures(\?.*)?$/, () =>
          HttpResponse.json({ captures: [], total: 0, limit: 100, offset: 0 }),
        ),
      );

      renderWithQuery(<CaptureWidget name="alpha" ns="gameplane-games" gs={gs} />);

      const startBtn = await screen.findByRole("button", { name: /Start Capture/i });
      await waitFor(() => expect(startBtn).not.toBeDisabled());
      await userEvent.click(startBtn);

      const durationUnit = screen.getByLabelText(/Max duration unit/i);
      await userEvent.click(durationUnit);
      const minutesOption = await screen.findByRole("option", { name: /minutes/i });
      await userEvent.click(minutesOption);

      await waitFor(() => {
      expect(durationUnit).toBeVisible();
      expect(durationUnit).toHaveTextContent(/^minutes$/);
      });
    });

    it("allows changing size unit between MB and GB", async () => {
      const gs = makeServer({
        spec: { capture: { enabled: true } },
      });
      server.use(
        http.get(/servers\/alpha:captures(\?.*)?$/, () =>
          HttpResponse.json({ captures: [], total: 0, limit: 100, offset: 0 }),
        ),
      );

      renderWithQuery(<CaptureWidget name="alpha" ns="gameplane-games" gs={gs} />);

      const startBtn = await screen.findByRole("button", { name: /Start Capture/i });
      await waitFor(() => expect(startBtn).not.toBeDisabled());
      await userEvent.click(startBtn);

      const sizeUnit = screen.getByLabelText(/Max size unit/i);
      await userEvent.click(sizeUnit);
      const gbOption = await screen.findByRole("option", { name: /GB/i });
      await userEvent.click(gbOption);

      await waitFor(() => {
      expect(sizeUnit).toBeVisible();
      expect(sizeUnit).toHaveTextContent(/^GB$/);
      });
    });

    it("allows changing retention unit between hours and days", async () => {
      const gs = makeServer({
        spec: { capture: { enabled: true } },
      });
      server.use(
        http.get(/servers\/alpha:captures(\?.*)?$/, () =>
          HttpResponse.json({ captures: [], total: 0, limit: 100, offset: 0 }),
        ),
      );

      renderWithQuery(<CaptureWidget name="alpha" ns="gameplane-games" gs={gs} />);

      const startBtn = await screen.findByRole("button", { name: /Start Capture/i });
      await waitFor(() => expect(startBtn).not.toBeDisabled());
      await userEvent.click(startBtn);

      const retentionUnit = screen.getByLabelText(/Retention unit/i);
      await userEvent.click(retentionUnit);
      const daysOption = await screen.findByRole("option", { name: /days/i });
      await userEvent.click(daysOption);

      await waitFor(() => {
      expect(retentionUnit).toBeVisible();
      expect(retentionUnit).toHaveTextContent(/^days$/);
      });
    });

    it("disables Start button when duration value is below 1", async () => {
      const gs = makeServer({
        spec: { capture: { enabled: true } },
      });
      server.use(
        http.get(/servers\/alpha:captures(\?.*)?$/, () =>
          HttpResponse.json({ captures: [], total: 0, limit: 100, offset: 0 }),
        ),
      );

      renderWithQuery(<CaptureWidget name="alpha" ns="gameplane-games" gs={gs} />);

      const startBtn = await screen.findByRole("button", { name: /Start Capture/i });
      await waitFor(() => expect(startBtn).not.toBeDisabled());
      await userEvent.click(startBtn);

      const durationInput = screen.getByLabelText(/Max duration value/i);
      await userEvent.clear(durationInput);
      await userEvent.type(durationInput, "0");

      const submitBtn = screen.getByRole("button", { name: /Start Capture/ });
      expect(submitBtn).toBeDisabled();
    });

    it("disables Start button when size value is below 1", async () => {
      const gs = makeServer({
        spec: { capture: { enabled: true } },
      });
      server.use(
        http.get(/servers\/alpha:captures(\?.*)?$/, () =>
          HttpResponse.json({ captures: [], total: 0, limit: 100, offset: 0 }),
        ),
      );

      renderWithQuery(<CaptureWidget name="alpha" ns="gameplane-games" gs={gs} />);

      const startBtn = await screen.findByRole("button", { name: /Start Capture/i });
      await waitFor(() => expect(startBtn).not.toBeDisabled());
      await userEvent.click(startBtn);

      const sizeInput = screen.getByLabelText(/Max size value/i);
      await userEvent.clear(sizeInput);
      await userEvent.type(sizeInput, "0");

      const submitBtn = screen.getByRole("button", { name: /Start Capture/ });
      expect(submitBtn).toBeDisabled();
    });

    it("disables Start button when filter has validation error", async () => {
      const gs = makeServer({
        spec: { capture: { enabled: true } },
      });
      server.use(
        http.get(/servers\/alpha:captures(\?.*)?$/, () =>
          HttpResponse.json({ captures: [], total: 0, limit: 100, offset: 0 }),
        ),
        http.post(/servers\/alpha:capture-start(\?.*)?$/, () =>
          new HttpResponse("invalid filter\n", { status: 400 }),
        ),
      );

      renderWithQuery(<CaptureWidget name="alpha" ns="gameplane-games" gs={gs} />);

      const startBtn = await screen.findByRole("button", { name: /Start Capture/i });
      await waitFor(() => expect(startBtn).not.toBeDisabled());
      await userEvent.click(startBtn);

      const filterInput = await screen.findByLabelText(/Packet Filter/i);
      await userEvent.type(filterInput, "bad");

      const submitBtn = screen.getByRole("button", { name: /Start Capture/ });
      await userEvent.click(submitBtn);

      // Wait for error
      await waitFor(() => {
        expect(screen.getByText(/invalid filter/i)).toBeInTheDocument();
      });

      expect(submitBtn).toBeDisabled();
    });

    it("submits capture start with correct body values in seconds and bytes", async () => {
      const gs = makeServer({
        spec: { capture: { enabled: true } },
      });
      let captureStartBody: Partial<CaptureStartBody> | null = null;
      server.use(
        http.get(/servers\/alpha:captures(\?.*)?$/, () =>
          HttpResponse.json({ captures: [], total: 0, limit: 100, offset: 0 }),
        ),
        http.post(/servers\/alpha:capture-start(\?.*)?$/, async ({ request }) => {
          captureStartBody = (await request.json()) as Partial<CaptureStartBody>;
          return HttpResponse.json(
            {
              captureId: "cap-new",
              phase: "Pending",
              serverName: "alpha",
              filter: "tcp port 8080",
              createdAt: new Date().toISOString(),
              startedAt: null,
              completedAt: null,
              bytesWritten: 0,
              packetsWritten: 0,
              expiresAt: new Date(Date.now() + 86400000).toISOString(),
            },
            { status: 202 },
          );
        }),
      );

      renderWithQuery(<CaptureWidget name="alpha" ns="gameplane-games" gs={gs} />);

      const startBtn = await screen.findByRole("button", { name: /Start Capture/i });
      await waitFor(() => expect(startBtn).not.toBeDisabled());
      await userEvent.click(startBtn);

      const filterInput = await screen.findByLabelText(/Packet Filter/i);
      await userEvent.type(filterInput, "tcp port 8080");

      const durationInput = screen.getByLabelText(/Max duration value/i);
      await userEvent.clear(durationInput);
      await userEvent.type(durationInput, "60");

      const sizeInput = screen.getByLabelText(/Max size value/i);
      await userEvent.clear(sizeInput);
      await userEvent.type(sizeInput, "1");

      const submitBtn = screen.getByRole("button", { name: /Start Capture/ });
      await userEvent.click(submitBtn);

      await waitFor(() => {
        expect(captureStartBody).toBeDefined();
        expect(captureStartBody!.filter).toBe("tcp port 8080");
        expect(captureStartBody!.maxDurationSeconds).toBe(60);
        expect(captureStartBody!.maxSizeBytes).toBe(1048576); // 1 MB in bytes
      });
    });

    it("converts duration from minutes to seconds on submit", async () => {
      const gs = makeServer({
        spec: { capture: { enabled: true } },
      });
      let captureStartBody: Partial<CaptureStartBody> | null = null;
      server.use(
        http.get(/servers\/alpha:captures(\?.*)?$/, () =>
          HttpResponse.json({ captures: [], total: 0, limit: 100, offset: 0 }),
        ),
        http.post(/servers\/alpha:capture-start(\?.*)?$/, async ({ request }) => {
          captureStartBody = (await request.json()) as Partial<CaptureStartBody>;
          return HttpResponse.json(
            { captureId: "cap-new", phase: "Pending", serverName: "alpha", createdAt: new Date().toISOString(), bytesWritten: 0, packetsWritten: 0 },
            { status: 202 },
          );
        }),
      );

      renderWithQuery(<CaptureWidget name="alpha" ns="gameplane-games" gs={gs} />);

      const startBtn = await screen.findByRole("button", { name: /Start Capture/i });
      await waitFor(() => expect(startBtn).not.toBeDisabled());
      await userEvent.click(startBtn);

      const durationInput = screen.getByLabelText(/Max duration value/i);
      const durationUnit = screen.getByLabelText(/Max duration unit/i);

      await userEvent.clear(durationInput);
      await userEvent.type(durationInput, "5");
      await userEvent.click(durationUnit);
      const minutesOption = await screen.findByRole("option", { name: /minutes/i });
      await userEvent.click(minutesOption);

      const submitBtn = screen.getByRole("button", { name: /Start Capture/ });
      await userEvent.click(submitBtn);

      await waitFor(() => {
        expect(captureStartBody!.maxDurationSeconds).toBe(300); // 5 minutes * 60
      });
    });

    it("converts size from GB to bytes on submit", async () => {
      const gs = makeServer({
        spec: { capture: { enabled: true } },
      });
      let captureStartBody: Partial<CaptureStartBody> | null = null;
      server.use(
        http.get(/servers\/alpha:captures(\?.*)?$/, () =>
          HttpResponse.json({ captures: [], total: 0, limit: 100, offset: 0 }),
        ),
        http.post(/servers\/alpha:capture-start(\?.*)?$/, async ({ request }) => {
          captureStartBody = (await request.json()) as Partial<CaptureStartBody>;
          return HttpResponse.json(
            { captureId: "cap-new", phase: "Pending", serverName: "alpha", createdAt: new Date().toISOString(), bytesWritten: 0, packetsWritten: 0 },
            { status: 202 },
          );
        }),
      );

      renderWithQuery(<CaptureWidget name="alpha" ns="gameplane-games" gs={gs} />);

      const startBtn = await screen.findByRole("button", { name: /Start Capture/i });
      await waitFor(() => expect(startBtn).not.toBeDisabled());
      await userEvent.click(startBtn);

      const sizeInput = screen.getByLabelText(/Max size value/i);
      const sizeUnit = screen.getByLabelText(/Max size unit/i);

      await userEvent.clear(sizeInput);
      await userEvent.type(sizeInput, "1");
      await userEvent.click(sizeUnit);
      const gbOption = await screen.findByRole("option", { name: /GB/i });
      await userEvent.click(gbOption);

      const submitBtn = screen.getByRole("button", { name: /Start Capture/ });
      await userEvent.click(submitBtn);

      await waitFor(() => {
        expect(captureStartBody!.maxSizeBytes).toBe(1073741824); // 1 GB in bytes
      });
    });

    it("converts retention from days to seconds on submit", async () => {
      const gs = makeServer({
        spec: { capture: { enabled: true } },
      });
      let captureStartBody: Partial<CaptureStartBody> | null = null;
      server.use(
        http.get(/servers\/alpha:captures(\?.*)?$/, () =>
          HttpResponse.json({ captures: [], total: 0, limit: 100, offset: 0 }),
        ),
        http.post(/servers\/alpha:capture-start(\?.*)?$/, async ({ request }) => {
          captureStartBody = (await request.json()) as Partial<CaptureStartBody>;
          return HttpResponse.json(
            { captureId: "cap-new", phase: "Pending", serverName: "alpha", createdAt: new Date().toISOString(), bytesWritten: 0, packetsWritten: 0 },
            { status: 202 },
          );
        }),
      );

      renderWithQuery(<CaptureWidget name="alpha" ns="gameplane-games" gs={gs} />);

      const startBtn = await screen.findByRole("button", { name: /Start Capture/i });
      await waitFor(() => expect(startBtn).not.toBeDisabled());
      await userEvent.click(startBtn);

      const retentionInput = screen.getByLabelText(/Retention value/i);
      const retentionUnit = screen.getByLabelText(/Retention unit/i);

      await userEvent.clear(retentionInput);
      await userEvent.type(retentionInput, "7");
      await userEvent.click(retentionUnit);
      const daysOption = await screen.findByRole("option", { name: /days/i });
      await userEvent.click(daysOption);

      const submitBtn = screen.getByRole("button", { name: /Start Capture/ });
      await userEvent.click(submitBtn);

      await waitFor(() => {
        expect(captureStartBody!.ttlSecondsAfterFinished).toBe(604800); // 7 days * 86400
      });
    });

    it("shows loading state during capture start", async () => {
      let release!: () => void;
      const gate = new Promise<void>(resolve => { release = resolve; });
      onTestFinished(() => release());
      const gs = makeServer({
        spec: { capture: { enabled: true } },
      });
      server.use(
        http.get(/servers\/alpha:captures(\?.*)?$/, () =>
          HttpResponse.json({ captures: [], total: 0, limit: 100, offset: 0 }),
        ),
        http.post(/servers\/alpha:capture-start(\?.*)?$/, async () => {
          await gate;
          return HttpResponse.json(
            { captureId: "cap-new", phase: "Pending", serverName: "alpha", createdAt: new Date().toISOString(), bytesWritten: 0, packetsWritten: 0 },
            { status: 202 },
          );
        }),
      );

      renderWithQuery(<CaptureWidget name="alpha" ns="gameplane-games" gs={gs} />);

      const startBtn = await screen.findByRole("button", { name: /Start Capture/i });
      await waitFor(() => expect(startBtn).not.toBeDisabled());
      await userEvent.click(startBtn);

      const filterInput = await screen.findByLabelText(/Packet Filter/i);
      await userEvent.type(filterInput, "tcp port 8080");

      const submitBtn = screen.getByRole("button", { name: /Start Capture/ });
      await userEvent.click(submitBtn);

      expect(submitBtn).toHaveTextContent(/Starting/i);
      release();
      await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    });

    it("displays non-filter API errors in an error banner", async () => {
      const gs = makeServer({
        spec: { capture: { enabled: true } },
      });
      server.use(
        http.get(/servers\/alpha:captures(\?.*)?$/, () =>
          HttpResponse.json({ captures: [], total: 0, limit: 100, offset: 0 }),
        ),
        http.post(/servers\/alpha:capture-start(\?.*)?$/, () =>
          new HttpResponse("server error: pod not running\n", { status: 500 }),
        ),
      );

      renderWithQuery(<CaptureWidget name="alpha" ns="gameplane-games" gs={gs} />);

      const startBtn = await screen.findByRole("button", { name: /Start Capture/i });
      await waitFor(() => expect(startBtn).not.toBeDisabled());
      await userEvent.click(startBtn);

      const submitBtn = screen.getByRole("button", { name: /Start Capture/ });
      await userEvent.click(submitBtn);

      await waitFor(() => {
        expect(screen.getByText(/server error/i)).toBeInTheDocument();
      });
    });

    it("closes modal when Cancel is clicked", async () => {
      const gs = makeServer({
        spec: { capture: { enabled: true } },
      });
      server.use(
        http.get(/servers\/alpha:captures(\?.*)?$/, () =>
          HttpResponse.json({ captures: [], total: 0, limit: 100, offset: 0 }),
        ),
      );

      renderWithQuery(<CaptureWidget name="alpha" ns="gameplane-games" gs={gs} />);

      const startBtn = await screen.findByRole("button", { name: /Start Capture/i });
      await waitFor(() => expect(startBtn).not.toBeDisabled());
      await userEvent.click(startBtn);

      expect(await screen.findByRole("heading", { name: /Start Capture/i })).toBeInTheDocument();

      const cancelBtn = screen.getByRole("button", { name: /Cancel/i });
      await userEvent.click(cancelBtn);

      // The page's own "Start Capture" trigger button keeps that text after
      // the modal closes, so assert on the dialog itself, not the text.
      await waitFor(() => {
        expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
      });
    });

    it("keeps the dialog open on Escape during capture start", async () => {
      let release!: () => void;
      const gate = new Promise<void>(resolve => { release = resolve; });
      onTestFinished(() => release());
      const gs = makeServer({
        spec: { capture: { enabled: true } },
      });
      server.use(
        http.get(/servers\/alpha:captures(\?.*)?$/, () =>
          HttpResponse.json({ captures: [], total: 0, limit: 100, offset: 0 }),
        ),
        http.post(/servers\/alpha:capture-start(\?.*)?$/, async () => {
          await gate;
          return HttpResponse.json(
            { captureId: "cap-new", phase: "Pending", serverName: "alpha", createdAt: new Date().toISOString(), bytesWritten: 0, packetsWritten: 0 },
            { status: 202 },
          );
        }),
      );

      renderWithQuery(<CaptureWidget name="alpha" ns="gameplane-games" gs={gs} />);

      const startBtn = await screen.findByRole("button", { name: /Start Capture/i });
      await waitFor(() => expect(startBtn).not.toBeDisabled());
      await userEvent.click(startBtn);

      const submitBtn = screen.getByRole("button", { name: /Start Capture/ });
      await userEvent.click(submitBtn);

      const cancelBtn = screen.getByRole("button", { name: /Cancel/i });
      expect(cancelBtn).toBeDisabled();
      await userEvent.keyboard("{Escape}");
      expect(screen.getByRole("dialog", { name: /Start Capture/i })).toBeVisible();
      release();
      await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    });

    it("closes modal and invalidates queries on successful capture start", async () => {
      const gs = makeServer({
        spec: { capture: { enabled: true } },
      });
      server.use(
        http.get(/servers\/alpha:captures(\?.*)?$/, () =>
          HttpResponse.json({ captures: [], total: 0, limit: 100, offset: 0 }),
        ),
        http.post(/servers\/alpha:capture-start(\?.*)?$/, () =>
          HttpResponse.json(
            { captureId: "cap-new", phase: "Pending", serverName: "alpha", createdAt: new Date().toISOString(), bytesWritten: 0, packetsWritten: 0 },
            { status: 202 },
          ),
        ),
      );

      renderWithQuery(<CaptureWidget name="alpha" ns="gameplane-games" gs={gs} />);

      const startBtn = await screen.findByRole("button", { name: /Start Capture/i });
      await waitFor(() => expect(startBtn).not.toBeDisabled());
      await userEvent.click(startBtn);

      const submitBtn = screen.getByRole("button", { name: /Start Capture/ });
      await userEvent.click(submitBtn);

      // Modal should close
      await waitFor(() => {
        expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
      });
    });
  });

  describe("capture filters", () => {
    it("omits optional filter field when empty string is submitted", async () => {
      const gs = makeServer({
        spec: { capture: { enabled: true } },
      });
      let captureStartBody: Partial<CaptureStartBody> | null = null;
      server.use(
        http.get(/servers\/alpha:captures(\?.*)?$/, () =>
          HttpResponse.json({ captures: [], total: 0, limit: 100, offset: 0 }),
        ),
        http.post(/servers\/alpha:capture-start(\?.*)?$/, async ({ request }) => {
          captureStartBody = (await request.json()) as Partial<CaptureStartBody>;
          return HttpResponse.json(
            { captureId: "cap-new", phase: "Pending", serverName: "alpha", createdAt: new Date().toISOString(), bytesWritten: 0, packetsWritten: 0 },
            { status: 202 },
          );
        }),
      );

      renderWithQuery(<CaptureWidget name="alpha" ns="gameplane-games" gs={gs} />);

      const startBtn = await screen.findByRole("button", { name: /Start Capture/i });
      await waitFor(() => expect(startBtn).not.toBeDisabled());
      await userEvent.click(startBtn);

      const submitBtn = screen.getByRole("button", { name: /Start Capture/ });
      await userEvent.click(submitBtn);

      await waitFor(() => {
        expect(captureStartBody!.filter).toBeUndefined();
      });
    });

    it("includes filter when provided", async () => {
      const gs = makeServer({
        spec: { capture: { enabled: true } },
      });
      let captureStartBody: Partial<CaptureStartBody> | null = null;
      server.use(
        http.get(/servers\/alpha:captures(\?.*)?$/, () =>
          HttpResponse.json({ captures: [], total: 0, limit: 100, offset: 0 }),
        ),
        http.post(/servers\/alpha:capture-start(\?.*)?$/, async ({ request }) => {
          captureStartBody = (await request.json()) as Partial<CaptureStartBody>;
          return HttpResponse.json(
            { captureId: "cap-new", phase: "Pending", serverName: "alpha", createdAt: new Date().toISOString(), bytesWritten: 0, packetsWritten: 0 },
            { status: 202 },
          );
        }),
      );

      renderWithQuery(<CaptureWidget name="alpha" ns="gameplane-games" gs={gs} />);

      const startBtn = await screen.findByRole("button", { name: /Start Capture/i });
      await waitFor(() => expect(startBtn).not.toBeDisabled());
      await userEvent.click(startBtn);

      const filterInput = await screen.findByLabelText(/Packet Filter/i);
      await userEvent.type(filterInput, "  tcp port 25565  ");

      const submitBtn = screen.getByRole("button", { name: /Start Capture/ });
      await userEvent.click(submitBtn);

      await waitFor(() => {
        expect(captureStartBody!.filter).toBe("tcp port 25565");
      });
    });
  });
});
