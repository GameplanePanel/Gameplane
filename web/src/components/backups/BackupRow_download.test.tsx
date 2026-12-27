import type React from "react";
import { describe, expect, it, vi } from "vitest";
import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { Table } from "@heroui/react";
import { BackupRow } from "./BackupRow";
import { BackupDownloadDialog } from "./BackupDownloadDialog";
import { bindBrowserSession } from "@/lib/browserSession";
import { makeBackup } from "@/test/factories";

function tableWrap(children: React.ReactNode) {
  return (
    <Table.Root>
      <Table.ScrollContainer>
        <Table.Content aria-label="Backups">
          <Table.Header>
            <Table.Column key="name" isRowHeader>Name</Table.Column>
            <Table.Column key="server">Server</Table.Column>
            <Table.Column key="phase">Phase</Table.Column>
            <Table.Column key="size">Size</Table.Column>
            <Table.Column key="completed">Completed</Table.Column>
            <Table.Column key="actions" />
          </Table.Header>
          <Table.Body>{children}</Table.Body>
        </Table.Content>
      </Table.ScrollContainer>
    </Table.Root>
  );
}

function renderRow(backup = makeBackup(), onDownload?: (b: unknown) => void) {
  return render(tableWrap(
    <BackupRow backup={backup} showServer onSelect={() => {}} onRestore={() => {}} onDownload={onDownload} />,
  ));
}

describe("BackupRow download action", () => {
  it("calls onDownload for a finished restic backup", async () => {
    const onDownload = vi.fn();
    const backup = makeBackup({canDownload:true});
    renderRow(backup, onDownload);
    await userEvent.click(screen.getByRole("button", { name: "Download" }));
    expect(onDownload).toHaveBeenCalledWith(backup);
  });

  it("hides Download without an affirmative projection", () => {
    renderRow(makeBackup(), vi.fn());
    expect(screen.queryByRole("button", { name: "Download" })).not.toBeInTheDocument();
    expect(screen.queryByTitle("Snapshot backups stay inside the storage system.")).not.toBeInTheDocument();
  });

  it("shows a dash instead of Download for a volume-snapshot backup", () => {
    renderRow(makeBackup({ spec: { serverRef: { name: "alpha" }, strategy: "volume-snapshot" } }), vi.fn());
    expect(screen.queryByRole("button", { name: "Download" })).not.toBeInTheDocument();
    expect(screen.getByTitle("Snapshot backups stay inside the storage system.")).toBeInTheDocument();
  });

  it("shows nothing for a backup that is not downloadable yet", () => {
    renderRow(makeBackup({canDownload:true, status: { phase: "Running" } }), vi.fn());
    expect(screen.queryByRole("button", { name: "Download" })).not.toBeInTheDocument();
  });

  it("has no Download control when the page does not wire downloads", () => {
    renderRow(makeBackup({canDownload:true}));
    expect(screen.queryByRole("button", { name: "Download" })).not.toBeInTheDocument();
  });

  it("does not launch an open backup dialog's transfer in a replacement session", async () => {
    const backup = makeBackup({canDownload: true});
    const onStarted = vi.fn();
    const onClose = vi.fn();
    const click = vi.spyOn(HTMLAnchorElement.prototype, "click").mockImplementation(() => {});
    bindBrowserSession();
    try {
      render(<BackupDownloadDialog
        backup={{...backup, metadata: {...backup.metadata, uid: "original-backup"}}}
        ns="games" onStarted={onStarted} onClose={onClose}
      />);
      const download = await screen.findByRole("button", { name: "Download" });
      document.cookie = "gameplane_csrf=replacement; Path=/";
      bindBrowserSession();
      await userEvent.click(download);
      expect(click).not.toHaveBeenCalled();
      expect(onStarted).not.toHaveBeenCalled();
      expect(onClose).not.toHaveBeenCalled();
    } finally {
      click.mockRestore();
      document.cookie = "gameplane_csrf=; Max-Age=0; Path=/";
      bindBrowserSession();
    }
  });
});
