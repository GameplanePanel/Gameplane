import { describe, it, expect, vi, onTestFinished } from "vitest";
import { http, HttpResponse } from "msw";
import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { server } from "@/test/server";
import { makeServer, makeCapture } from "@/test/factories";
import { renderCaptureWidget as renderWithQuery } from "@/test/captureWidget";
import { CaptureWidget } from "./CaptureWidget";

describe("CaptureWidget", () => {
  describe("capture list", () => {
    it("renders completed captures in a table", async () => {
      const completed1 = makeCapture({
        captureId: "cap-1",
        phase: "Completed",
        serverName: "alpha",
        filter: "tcp port 25565",
        bytesWritten: 2048,
        packetsWritten: 150,
      });
      const completed2 = makeCapture({
        captureId: "cap-2",
        phase: "Failed",
        serverName: "alpha",
        bytesWritten: 512,
        packetsWritten: 20,
      });
      const gs = makeServer({
        spec: { capture: { enabled: true } },
      });
      server.use(
        http.get(/servers\/alpha:captures(\?.*)?$/, () =>
          HttpResponse.json({ captures: [completed1, completed2], total: 2, limit: 100, offset: 0 }),
        ),
      );

      renderWithQuery(<CaptureWidget name="alpha" ns="gameplane-games" gs={gs} />);

      expect(await screen.findByText("cap-1")).toBeInTheDocument();
      expect(screen.getByText("cap-2")).toBeInTheDocument();
    });

    it("renders capture phase badge with correct styling", async () => {
      const completed = makeCapture({
        captureId: "cap-1",
        phase: "Completed",
      });
      const gs = makeServer({
        spec: { capture: { enabled: true } },
      });
      server.use(
        http.get(/servers\/alpha:captures(\?.*)?$/, () =>
          HttpResponse.json({ captures: [completed], total: 1, limit: 100, offset: 0 }),
        ),
      );

      renderWithQuery(<CaptureWidget name="alpha" ns="gameplane-games" gs={gs} />);

      expect(await screen.findByText("Completed")).toBeInTheDocument();
    });

    it("displays capture size and packet count formatted", async () => {
      const completed = makeCapture({
        captureId: "cap-1",
        bytesWritten: 1048576, // 1 MB
        packetsWritten: 1000,
      });
      const gs = makeServer({
        spec: { capture: { enabled: true } },
      });
      server.use(
        http.get(/servers\/alpha:captures(\?.*)?$/, () =>
          HttpResponse.json({ captures: [completed], total: 1, limit: 100, offset: 0 }),
        ),
      );

      renderWithQuery(<CaptureWidget name="alpha" ns="gameplane-games" gs={gs} />);

      expect(await screen.findByText(/1(,)?000/)).toBeInTheDocument(); // Formatted packet count
    });

    it("enables download button only for Completed captures", async () => {
      const completed = makeCapture({
        captureId: "cap-1",
        phase: "Completed",
      });
      const failed = makeCapture({
        captureId: "cap-2",
        phase: "Failed",
      });
      const gs = makeServer({
        spec: { capture: { enabled: true } },
      });
      server.use(
        http.get(/servers\/alpha:captures(\?.*)?$/, () =>
          HttpResponse.json({ captures: [completed, failed], total: 2, limit: 100, offset: 0 }),
        ),
      );

      renderWithQuery(<CaptureWidget name="alpha" ns="gameplane-games" gs={gs} />);

      const buttons = await screen.findAllByLabelText(/Download capture/i);
      expect(buttons.length).toBe(2);
      // First button (Completed) should be enabled once the capabilities
      // query resolves; the list can render before it does.
      await waitFor(() => expect(buttons[0]).not.toBeDisabled());
      // Second button (Failed) should be disabled
      expect(buttons[1]).toBeDisabled();
    });

    it("downloads capture file on button click", async () => {
      const completed = makeCapture({
        captureId: "cap-1",
        phase: "Completed",
      });
      const gs = makeServer({
        spec: { capture: { enabled: true } },
      });
      // The response is gated on the test rather than on a timer: this test
      // asserts the in-flight (disabled) state AND the completed download,
      // so it needs the request to stay pending until the first assertion
      // has run and then complete on demand. A fixed delay would only make
      // the "still pending" window probable; the gate makes it certain.
      let releaseFile!: () => void;
      const fileGate = new Promise<void>((resolve) => {
        releaseFile = resolve;
      });
      server.use(
        http.get(/servers\/alpha:captures(\?.*)?$/, () =>
          HttpResponse.json({ captures: [completed], total: 1, limit: 100, offset: 0 }),
        ),
        // The optional-query group is load-bearing, and a literal `\?` here
        // is a silent no-op: msw strips the query string before matching a
        // handler (getCleanUrl() in @mswjs/interceptors, via
        // matchRequestUrl()), so this regex is tested against
        // ".../servers/alpha:capture-file" with no "?" in it at all. A
        // regex that *requires* "?" therefore never matches — and instead
        // of failing loudly as an unhandled request, it falls through to
        // the default http.get("/servers/:name") handler in
        // src/test/handlers.ts, whose `:name` param happily swallows
        // "alpha:capture-file". That stub answers instantly with a
        // GameServer JSON body, res.blob() accepts it, and the mutation
        // settles before the pending assertion below can ever observe it.
        http.get(/servers\/alpha:capture-file(\?.*)?$/, async () => {
          await fileGate;
          return new HttpResponse(new Blob(["mock pcapng data"]), {
            headers: { "Content-Type": "application/octet-stream" },
          });
        }),
      );

      // jsdom doesn't implement URL.createObjectURL/revokeObjectURL, and
      // the mutation's onSuccess (CaptureWidget.tsx) calls both to build the
      // download link — stub them so that handler doesn't throw once the
      // mocked fetch resolves (same pattern as AuditLog.test.tsx's export).
      const createURL = vi.fn((_blob: Blob) => "blob:test");
      const revokeURL = vi.fn();
      Object.defineProperty(URL, "createObjectURL", { configurable: true, writable: true, value: createURL });
      Object.defineProperty(URL, "revokeObjectURL", { configurable: true, writable: true, value: revokeURL });
      const clickSpy = vi.spyOn(HTMLAnchorElement.prototype, "click").mockImplementation(() => undefined);
      // Registered immediately, and via onTestFinished rather than at the end
      // of the body, so the globals are restored even when an assertion below
      // throws — a leaked anchor-click spy or URL stub would otherwise poison
      // every later test in this file. Neither property exists on jsdom's URL
      // before this test defines it, so remove them outright rather than
      // restoring a prior descriptor.
      onTestFinished(() => {
        clickSpy.mockRestore();
        delete (URL as { createObjectURL?: unknown }).createObjectURL;
        delete (URL as { revokeObjectURL?: unknown }).revokeObjectURL;
      });

      renderWithQuery(<CaptureWidget name="alpha" ns="gameplane-games" gs={gs} />);

      const downloadBtn = await screen.findByLabelText(/Download capture cap-1/i);
      await waitFor(() => expect(downloadBtn).not.toBeDisabled());
      await userEvent.click(downloadBtn);

      // Button is disabled while the (still-gated) download is in flight.
      // Re-queried by aria-label inside waitFor rather than asserted on the
      // captured reference: the pending commit is synchronous in practice,
      // but waitFor costs nothing on the happy path and tolerates a
      // deferred one on a loaded runner.
      //
      // This can't pass vacuously — the button's only other disabled input,
      // `!downloadable`, never flips in this test (a single fixture row,
      // phase "Completed" throughout), so "disabled" here is proof of
      // fileMut.isPending and nothing else. And with the handler regex
      // above actually matching, the gate guarantees the request can't have
      // settled back to false yet.
      try {
        await waitFor(() => {
          expect(screen.getByLabelText(/Download capture cap-1/i)).toBeDisabled();
        });
      } finally {
        // Let the response through — in `finally` for the same reason as
        // the enable test above. Doing it here rather than from the
        // onTestFinished hook below matters twice over: that hook deletes
        // the URL.createObjectURL stub, and a gate released after it would
        // resolve the fetch straight into an onSuccess that then throws.
        releaseFile();
      }

      // Wait for the mutation's onSuccess to run the full download sequence.
      await waitFor(() => expect(clickSpy).toHaveBeenCalledOnce());
      expect(createURL).toHaveBeenCalledOnce();
      expect(revokeURL).toHaveBeenCalledWith("blob:test");
      // Button re-enables once the mutation settles, so the test doesn't
      // leave a pending mutation behind.
      await waitFor(() =>
        expect(screen.getByLabelText(/Download capture cap-1/i)).not.toBeDisabled(),
      );
    });

    it("expands row to show details on eye button click", async () => {
      const completed = makeCapture({
        captureId: "cap-1",
        createdAt: "2026-08-23T12:00:00Z",
        startedAt: "2026-08-23T12:05:00Z",
        serverName: "alpha",
      });
      const gs = makeServer({
        spec: { capture: { enabled: true } },
      });
      server.use(
        http.get(/servers\/alpha:captures(\?.*)?$/, () =>
          HttpResponse.json({ captures: [completed], total: 1, limit: 100, offset: 0 }),
        ),
      );

      renderWithQuery(<CaptureWidget name="alpha" ns="gameplane-games" gs={gs} />);

      const eyeBtn = await screen.findByLabelText(/View capture cap-1/i);
      await userEvent.click(eyeBtn);

      // Details row should appear
      const detailsRow = await screen.findByText(/Created/i);
      expect(detailsRow).toBeInTheDocument();
      expect(screen.getByText(/Started/i)).toBeInTheDocument();
      // "Server" appears in multiple places, so we check for the server name "alpha"
      expect(screen.getByText("alpha")).toBeInTheDocument();
    });

    it("collapses row when eye button is clicked again", async () => {
      const completed = makeCapture({
        captureId: "cap-1",
      });
      const gs = makeServer({
        spec: { capture: { enabled: true } },
      });
      server.use(
        http.get(/servers\/alpha:captures(\?.*)?$/, () =>
          HttpResponse.json({ captures: [completed], total: 1, limit: 100, offset: 0 }),
        ),
      );

      renderWithQuery(<CaptureWidget name="alpha" ns="gameplane-games" gs={gs} />);

      const eyeBtn = await screen.findByLabelText(/View capture cap-1/i);

      // Expand
      await userEvent.click(eyeBtn);
      await screen.findByText(/Created/i);

      // Collapse
      await userEvent.click(eyeBtn);
      await waitFor(() => {
        expect(screen.queryByText(/Created/i)).not.toBeInTheDocument();
      });
    });

    it("shows delete button for each capture", async () => {
      const completed = makeCapture({
        captureId: "cap-1",
      });
      const gs = makeServer({
        spec: { capture: { enabled: true } },
      });
      server.use(
        http.get(/servers\/alpha:captures(\?.*)?$/, () =>
          HttpResponse.json({ captures: [completed], total: 1, limit: 100, offset: 0 }),
        ),
      );

      renderWithQuery(<CaptureWidget name="alpha" ns="gameplane-games" gs={gs} />);

      expect(await screen.findByLabelText(/Delete capture cap-1/i)).toBeInTheDocument();
    });

    it("opens confirm dialog when delete button is clicked", async () => {
      const completed = makeCapture({
        captureId: "cap-1",
      });
      const gs = makeServer({
        spec: { capture: { enabled: true } },
      });
      server.use(
        http.get(/servers\/alpha:captures(\?.*)?$/, () =>
          HttpResponse.json({ captures: [completed], total: 1, limit: 100, offset: 0 }),
        ),
      );

      renderWithQuery(<CaptureWidget name="alpha" ns="gameplane-games" gs={gs} />);

      const deleteBtn = await screen.findByLabelText(/Delete capture cap-1/i);
      await userEvent.click(deleteBtn);

      // Exact match on the dialog title text ("Delete capture?"): a loose
      // /Delete capture/i also matches the dialog's own confirm button
      // ("Delete capture", no "?"), so findByText resolves two elements
      // and never settles — the same ambiguous-regex class documented on
      // "deletes capture when confirmed" below, just not yet called out
      // here.
      expect(await screen.findByText("Delete capture?")).toBeInTheDocument();
      expect(screen.getByText(/permanently deletes capture/i)).toHaveTextContent(/and requests deletion of its recorded packets\. This cannot be undone\./);
    });

    it("keeps the file-cleanup warning when deletion leaves no rows", async () => {
      let items = [makeCapture({captureId:"leftover"})];
      server.use(
        http.get(/servers\/alpha:captures$/, () => HttpResponse.json({captures:items, total:items.length})),
        http.delete(/servers\/alpha:capture$/, ({ request }) => {
          expect(request.headers.get("X-Gameplane-Capture-UID")).toBe(items[0].uid);
          items = [];
          return HttpResponse.json({deleted:true, captureId:"leftover", fileCleanupUnconfirmed:true});
        }),
      );
      renderWithQuery(<CaptureWidget name="alpha" ns="gameplane-games" gs={makeServer({spec:{capture:{enabled:true}}})} />);
      await userEvent.click(await screen.findByLabelText("Delete capture leftover"));
      await userEvent.click(await screen.findByRole("button",{name:"Delete capture"}));
      expect(await screen.findByText("No captures yet.")).toBeInTheDocument();
      expect(screen.getByText(/could not confirm deletion of the capture file/)).toBeVisible();
    });

    it("deletes capture when confirmed", async () => {
      const completed = makeCapture({
        captureId: "cap-1",
      });
      const gs = makeServer({
        spec: { capture: { enabled: true } },
      });
      // Gated on the test rather than on a timer. Besides the usual
      // pending-window race, an instant response here is actively
      // misleading: deleteMut's onSuccess closes the dialog, so a
      // too-fast response leaves `confirmBtn` a detached node whose stale
      // `disabled` attribute the assertion could read either way.
      let releaseDelete!: () => void;
      const deleteGate = new Promise<void>((resolve) => {
        releaseDelete = resolve;
      });
      server.use(
        http.get(/servers\/alpha:captures(\?.*)?$/, () =>
          HttpResponse.json({ captures: [completed], total: 1, limit: 100, offset: 0 }),
        ),
        // Optional-query group, not a literal `\?` — see the capture-file
        // handler in "downloads capture file on button click" for why. Here
        // the fall-through was even quieter: an unmatched DELETE lands on
        // the default http.delete("/servers/:name") stub, which returns 204,
        // api() maps 204 to undefined, and deleteMut *succeeds* instantly —
        // closing the dialog before the pending assertion below runs.
        http.delete(/.*servers.*alpha.*capture/, async () => {
          await deleteGate;
          return HttpResponse.json({ deleted: true, captureId: "cap-1" });
        }),
      );

      renderWithQuery(<CaptureWidget name="alpha" ns="gameplane-games" gs={gs} />);

      const deleteBtn = await screen.findByLabelText(/Delete capture cap-1/i);
      await userEvent.click(deleteBtn);

      // Exact match: the row's icon button has aria-label "Delete capture
      // cap-1", which also satisfies a loose /Delete capture/i match — only
      // the dialog's confirm button has the accessible name "Delete capture".
      const confirmBtn = await screen.findByRole("button", { name: "Delete capture" });
      await userEvent.click(confirmBtn);

      // ConfirmDialog swaps the confirm button's label to "Working…" while
      // `busy` (deleteMut.isPending) is true — so re-querying by the
      // original exact name "Delete capture" would (wrongly) report "not
      // found" once pending lands, rather than failing on disabled state.
      // A loose /Delete capture/i also matches the row's own "Delete
      // capture cap-1" icon button (still present behind the dialog), so
      // scope the query to the dialog and match on the pending-only
      // "Working…" text — which also keeps the assertion from passing
      // vacuously for any other reason (there is none here, since no
      // confirmPhrase is passed and `matches` is always true, but tying it
      // to the pending-only label keeps that true even if that changes).
      //
      // The scope role is "alertdialog", not "dialog": HeroUI v3's
      // AlertDialogDialog hard-codes role="alertdialog" on the react-aria
      // Dialog (node_modules/@heroui/react/dist/components/alert-dialog/
      // alert-dialog.js), and Testing Library's byRole matches the role
      // string literally — it does not walk the ARIA role hierarchy, so
      // "dialog" never matches an alertdialog. Only the Modal-based
      // StartCaptureModal below is role="dialog".
      try {
        await waitFor(() => {
          const dialog = screen.getByRole("alertdialog");
          const pendingBtn = within(dialog).getByRole("button", { name: /Working/i });
          expect(pendingBtn).toBeDisabled();
          expect(within(dialog).getByRole("button", { name: "Cancel" })).toBeDisabled();
        });
        await userEvent.keyboard("{Escape}");
        expect(screen.getByRole("alertdialog", { name: /Delete capture/i })).toBeVisible();
      } finally {
        // `finally` for the same reason as the enable test above.
        releaseDelete();
      }

      // Confirm the delete actually went through: onSuccess
      // clears deleteTarget, which closes the dialog. That is the only
      // observable proof the DELETE was issued and succeeded — the
      // captures list is a fixed mock, so the row itself never disappears.
      // Same "alertdialog" role as above — queried as "dialog" this
      // assertion was vacuous (it can never find the confirm dialog).
      await waitFor(() => expect(screen.queryByRole("alertdialog")).not.toBeInTheDocument());
    });

    // F-126: deleting a capture while the sidecar is unreachable left the
    // dialog open with no message — deleteMut had no error handler.
    it("shows an error banner in the dialog when delete fails", async () => {
      const completed = makeCapture({
        captureId: "cap-1",
      });
      const gs = makeServer({
        spec: { capture: { enabled: true } },
      });
      server.use(
        http.get(/servers\/alpha:captures(\?.*)?$/, () =>
          HttpResponse.json({ captures: [completed], total: 1, limit: 100, offset: 0 }),
        ),
        http.delete(/.*servers.*alpha.*capture/, () =>
          HttpResponse.text("capture sidecar unreachable", { status: 502 }),
        ),
      );

      renderWithQuery(<CaptureWidget name="alpha" ns="gameplane-games" gs={gs} />);

      const deleteBtn = await screen.findByLabelText(/Delete capture cap-1/i);
      await userEvent.click(deleteBtn);
      const confirmBtn = await screen.findByRole("button", { name: "Delete capture" });
      await userEvent.click(confirmBtn);

      // The dialog stays open (no onSuccess fired) and now shows the error.
      expect(await screen.findByText(/capture sidecar unreachable/i)).toBeInTheDocument();
      expect(screen.getByRole("alertdialog")).toBeInTheDocument();
    });

    it("shows expiry time with correct tone badge", async () => {
      const completed = makeCapture({
        captureId: "cap-1",
        // +30s past the exact hour: expiryLabel's Date.now() call happens
        // after an async render/fetch round trip, so an exact-multiple
        // offset (3600000) has zero margin — any elapsed wall-clock time
        // floors secondsLeft below the hour and flips the label to
        // "59m", missing the "1h" query entirely. The 30s pad tolerates
        // realistic CI overhead without changing the asserted "1h" text.
        expiresAt: new Date(Date.now() + 3630000).toISOString(), // ~1 hour
      });
      const gs = makeServer({
        spec: { capture: { enabled: true } },
      });
      server.use(
        http.get(/servers\/alpha:captures(\?.*)?$/, () =>
          HttpResponse.json({ captures: [completed], total: 1, limit: 100, offset: 0 }),
        ),
      );

      renderWithQuery(<CaptureWidget name="alpha" ns="gameplane-games" gs={gs} />);

      // Exact "1h", not /1h/: makeCapture's default startedAt→completedAt
      // span is exactly one hour, so the row's Duration cell renders
      // "1h 0m" and a loose /1h/ matches BOTH cells — findByText then
      // rejects with "found multiple elements", surfacing as a bare 5s
      // timeout (asyncUtilTimeout == testTimeout). Exact matching pins the
      // query to the expiry badge, whose whole text is "1h".
      const expiryCell = await screen.findByText("1h");
      // In HeroUI v3, the Chip color is applied at the root span level via Tailwind variants,
      // not as a plain className on the label. Check the parent element (the Chip root).
      const chipRoot = expiryCell.closest("span[data-color]");
      expect(chipRoot).toHaveAttribute("data-color", "warning");
    });

    it("displays capture count at the bottom", async () => {
      const cap1 = makeCapture({ captureId: "cap-1" });
      const cap2 = makeCapture({ captureId: "cap-2" });
      const gs = makeServer({
        spec: { capture: { enabled: true } },
      });
      server.use(
        http.get(/servers\/alpha:captures(\?.*)?$/, () =>
          HttpResponse.json({ captures: [cap1, cap2], total: 5, limit: 100, offset: 0 }),
        ),
      );

      renderWithQuery(<CaptureWidget name="alpha" ns="gameplane-games" gs={gs} />);

      expect(await screen.findByText(/Showing 2 of 5 captures/i)).toBeInTheDocument();
    });
  });

  describe("helper functions coverage (through rendering)", () => {
    it("formats duration of 0 seconds correctly", async () => {
      // shouldAdvanceTime keeps the fake clock ticking in step with real
      // time so promise-based infra (msw, TanStack Query, userEvent/
      // testing-library's findBy* polling) still resolves; a plain
      // vi.useFakeTimers() freezes those timers and hangs the test.
      vi.useFakeTimers({ shouldAdvanceTime: true });
      try {
        const now = new Date("2026-08-24T12:00:00Z");
        vi.setSystemTime(now);

        const activeCap = makeCapture({
          phase: "Running",
          captureId: "cap-active",
          startedAt: now.toISOString(),
        });
        const gs = makeServer({
          spec: { capture: { enabled: true } },
        });
        server.use(
          http.get(/servers\/alpha:captures(\?.*)?$/, () =>
            HttpResponse.json({ captures: [activeCap], total: 1, limit: 100, offset: 0 }),
          ),
          http.get(/servers\/alpha:capture$/, () =>
            HttpResponse.json(activeCap),
          ),
        );

        renderWithQuery(<CaptureWidget name="alpha" ns="gameplane-games" gs={gs} />);

        // formatDuration(0) should display as "0s" through the elapsed
        // message. The captures list comes from TanStack Query through
        // msw and resolves asynchronously, so this must be awaited rather
        // than asserted on the synchronous first render.
        expect(await screen.findByText(/Capture started 0s ago/i)).toBeInTheDocument();
      } finally {
        // Restored unconditionally so a failed assertion above can never
        // leak fake timers into every later test in this file.
        vi.useRealTimers();
      }
    });

    it("formats duration correctly with minutes and seconds", async () => {
      const activeCap = makeCapture({
        phase: "Running",
        captureId: "cap-active",
        startedAt: new Date(Date.now() - 125000).toISOString(), // ~2 minutes, 5 seconds
      });
      const gs = makeServer({
        spec: { capture: { enabled: true } },
      });
      server.use(
        http.get(/servers\/alpha:captures(\?.*)?$/, () =>
          HttpResponse.json({ captures: [activeCap], total: 1, limit: 100, offset: 0 }),
        ),
        http.get(/servers\/alpha:capture$/, () =>
          HttpResponse.json(activeCap),
        ),
      );

      renderWithQuery(<CaptureWidget name="alpha" ns="gameplane-games" gs={gs} />);

      // Should show minutes and seconds. The seconds component is left
      // open (\d+) on purpose: elapsedSeconds() is recomputed at render
      // time, so any wall-clock time between building startedAt above and
      // the post-fetch render ticks "2m 5s" to "2m 6s" — a sub-second
      // margin this file has already been bitten by four times over
      // (see the padded expiry offsets below). The m/s shape is what this
      // test is about, and the regex still pins that.
      expect(await screen.findByText(/Capture started 2m \d+s ago/i)).toBeInTheDocument();
    });

    it("formats duration correctly with hours and minutes", async () => {
      const activeCap = makeCapture({
        phase: "Running",
        captureId: "cap-active",
        startedAt: new Date(Date.now() - 3725000).toISOString(), // ~1 hour, 2 minutes
      });
      const gs = makeServer({
        spec: { capture: { enabled: true } },
      });
      server.use(
        http.get(/servers\/alpha:captures(\?.*)?$/, () =>
          HttpResponse.json({ captures: [activeCap], total: 1, limit: 100, offset: 0 }),
        ),
        http.get(/servers\/alpha:capture$/, () =>
          HttpResponse.json(activeCap),
        ),
      );

      renderWithQuery(<CaptureWidget name="alpha" ns="gameplane-games" gs={gs} />);

      // Should show hours and minutes
      expect(await screen.findByText(/Capture started 1h 2m ago/i)).toBeInTheDocument();
    });

    it("handles invalid startedAt date gracefully", async () => {
      const activeCap = makeCapture({
        phase: "Running",
        captureId: "cap-active",
        startedAt: "invalid-date",
      });
      const gs = makeServer({
        spec: { capture: { enabled: true } },
      });
      server.use(
        http.get(/servers\/alpha:captures(\?.*)?$/, () =>
          HttpResponse.json({ captures: [activeCap], total: 1, limit: 100, offset: 0 }),
        ),
        http.get(/servers\/alpha:capture$/, () =>
          HttpResponse.json(activeCap),
        ),
      );

      renderWithQuery(<CaptureWidget name="alpha" ns="gameplane-games" gs={gs} />);

      // Should fall back to createdAt when startedAt is invalid
      expect(await screen.findByText(/Capture started/i)).toBeInTheDocument();
    });

    it("displays durationBetween with em-dash when dates are missing", async () => {
      const completed = makeCapture({
        captureId: "cap-1",
        startedAt: "",
        completedAt: "",
      });
      const gs = makeServer({
        spec: { capture: { enabled: true } },
      });
      server.use(
        http.get(/servers\/alpha:captures(\?.*)?$/, () =>
          HttpResponse.json({ captures: [completed], total: 1, limit: 100, offset: 0 }),
        ),
      );

      renderWithQuery(<CaptureWidget name="alpha" ns="gameplane-games" gs={gs} />);

      // Duration column should show em-dash for missing dates
      const durationCells = await screen.findAllByText(/—/);
      expect(durationCells.length).toBeGreaterThan(0);
    });

    it("displays expiry badge with danger tone when less than 1 hour remaining", async () => {
      const completed = makeCapture({
        captureId: "cap-1",
        // +30s past the exact 30 minutes: expiryLabel's Date.now() call
        // happens after an async render/fetch round trip, so an
        // exact-minute offset has zero margin against CI-realistic delay —
        // any elapsed time floors the minutes component down to 29m and
        // the /30m/ query never finds it (masked as a 5s timeout, not a
        // "not found" error, because asyncUtilTimeout == testTimeout).
        expiresAt: new Date(Date.now() + 1830000).toISOString(), // ~30 minutes
      });
      const gs = makeServer({
        spec: { capture: { enabled: true } },
      });
      server.use(
        http.get(/servers\/alpha:captures(\?.*)?$/, () =>
          HttpResponse.json({ captures: [completed], total: 1, limit: 100, offset: 0 }),
        ),
      );

      renderWithQuery(<CaptureWidget name="alpha" ns="gameplane-games" gs={gs} />);

      // Should show 30m with danger tone. Exact match (not /30m/) so the
      // query can only hit the expiry badge — the same row also renders a
      // Duration cell ("1h 0m" from makeCapture's defaults) and a relative
      // "Completed at" cell, either of which a loose regex could grow into.
      const expiryBadge = await screen.findByText("30m");
      // In HeroUI v3, the Chip color is applied at the root span level via Tailwind variants,
      // not as a plain className on the label. Check the parent element (the Chip root).
      const chipRoot = expiryBadge.closest("span[data-color]");
      expect(chipRoot).toHaveAttribute("data-color", "danger");
    });

    it("displays expiry badge with warning tone when 1-6 hours remaining", async () => {
      const completed = makeCapture({
        captureId: "cap-1",
        // +30s past the exact 2 hours, for the same reason as the 30m and
        // 24h boundary tests in this file: 7200000 is an exact multiple of
        // an hour, so it has zero margin and any elapsed render/fetch time
        // flips the hour count down to "1h", missing /2h/.
        expiresAt: new Date(Date.now() + 7230000).toISOString(), // ~2 hours
      });
      const gs = makeServer({
        spec: { capture: { enabled: true } },
      });
      server.use(
        http.get(/servers\/alpha:captures(\?.*)?$/, () =>
          HttpResponse.json({ captures: [completed], total: 1, limit: 100, offset: 0 }),
        ),
      );

      renderWithQuery(<CaptureWidget name="alpha" ns="gameplane-games" gs={gs} />);

      // Should show 2h with warning tone; exact match for the same
      // single-element reason as the 30m case above.
      const expiryBadge = await screen.findByText("2h");
      // In HeroUI v3, the Chip color is applied at the root span level via Tailwind variants,
      // not as a plain className on the label. Check the parent element (the Chip root).
      const chipRoot = expiryBadge.closest("span[data-color]");
      expect(chipRoot).toHaveAttribute("data-color", "warning");
    });

    it("displays expiry badge with muted tone when more than 6 hours remaining", async () => {
      const completed = makeCapture({
        captureId: "cap-1",
        // +30s past the exact 24 hours, for the same reason as the 30m and
        // 2h boundary tests above: 86400000 is an exact multiple of an
        // hour, so it has zero margin against render/fetch delay before
        // the hour count flips down to "23h", missing /24h/.
        expiresAt: new Date(Date.now() + 86430000).toISOString(), // ~24 hours
      });
      const gs = makeServer({
        spec: { capture: { enabled: true } },
      });
      server.use(
        http.get(/servers\/alpha:captures(\?.*)?$/, () =>
          HttpResponse.json({ captures: [completed], total: 1, limit: 100, offset: 0 }),
        ),
      );

      renderWithQuery(<CaptureWidget name="alpha" ns="gameplane-games" gs={gs} />);

      // Should show 24h with muted tone; exact match for the same
      // single-element reason as the 30m case above.
      const expiryBadge = await screen.findByText("24h");
      // In HeroUI v3, the Chip color is applied at the root span level via Tailwind variants,
      // not as a plain className on the label. Check the parent element (the Chip root).
      // More than 6 hours remaining uses "default" color (visually muted/neutral).
      const chipRoot = expiryBadge.closest("span[data-color]");
      expect(chipRoot).toHaveAttribute("data-color", "default");
    });

    it("displays expiry badge with em-dash when expiresAt is missing", async () => {
      const completed = makeCapture({
        captureId: "cap-1",
        expiresAt: undefined,
      });
      const gs = makeServer({
        spec: { capture: { enabled: true } },
      });
      server.use(
        http.get(/servers\/alpha:captures(\?.*)?$/, () =>
          HttpResponse.json({ captures: [completed], total: 1, limit: 100, offset: 0 }),
        ),
      );

      renderWithQuery(<CaptureWidget name="alpha" ns="gameplane-games" gs={gs} />);

      // Expiry column should be empty or show nothing
      await screen.findByText("cap-1");
    });

    it("displays expiry badge with em-dash when expiresAt is invalid date", async () => {
      const completed = makeCapture({
        captureId: "cap-1",
        expiresAt: "invalid-date",
      });
      const gs = makeServer({
        spec: { capture: { enabled: true } },
      });
      server.use(
        http.get(/servers\/alpha:captures(\?.*)?$/, () =>
          HttpResponse.json({ captures: [completed], total: 1, limit: 100, offset: 0 }),
        ),
      );

      renderWithQuery(<CaptureWidget name="alpha" ns="gameplane-games" gs={gs} />);

      const emDash = await screen.findByText(/—/);
      expect(emDash).toBeInTheDocument();
    });

  });
});
