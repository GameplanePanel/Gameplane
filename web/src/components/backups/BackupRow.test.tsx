import type React from "react";
import { describe, it, expect, vi } from "vitest";
import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { Table } from "@heroui/react";
import { BackupRow } from "./BackupRow";
import { makeBackup } from "@/test/factories";

function tableWrap(children: React.ReactNode) {
  return (
    <Table.Root>
      <Table.ScrollContainer>
        <Table.Content aria-label="Backups">
          <Table.Header>
            <Table.Column key="name" isRowHeader>
              Name
            </Table.Column>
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

describe("BackupRow", () => {
  it("clicking the row calls onSelect", async () => {
    const onSelect = vi.fn();
    render(
      tableWrap(
        <BackupRow restoreEligible
          backup={makeBackup({ metadata: { name: "alpha-1" } })}
          showServer={true}
          onSelect={onSelect}
          onRestore={() => {}}
        />,
      ),
    );
    await userEvent.click(screen.getByText("alpha-1"));
    expect(onSelect).toHaveBeenCalled();
  });

  it("renders the backup name and server", async () => {
    render(
      tableWrap(
        <BackupRow restoreEligible
          backup={makeBackup({
            metadata: { name: "alpha-1" },
            spec: { serverRef: { name: "alpha" } }
          })}
          showServer={true}
          onSelect={() => {}}
          onRestore={() => {}}
        />,
      ),
    );
    // Verify that the backup row renders the backup name
    expect(screen.getByText("alpha-1")).toBeInTheDocument();
    // Verify that the server name is displayed when showServer=true
    expect(screen.getByText("alpha")).toBeInTheDocument();
  });

  it.each([[undefined, undefined], ["0", "0 B"], ["13827", "14 KB"], ["317Ki", "317 KB"]])("keeps logical size separate from packed bytes %s", (added, formatted) => {
    const backup = makeBackup({ status: { size: "4Gi", bytesAdded: added } });
    render(tableWrap(<BackupRow backup={backup} showServer={false} onSelect={() => {}} onRestore={() => {}} />));
    expect(screen.getByText("4.0 GB")).toBeInTheDocument();
    if (added == null) expect(screen.queryByText(/ added$/)).not.toBeInTheDocument();
    else expect(screen.getByText(formatted + " added")).toBeInTheDocument();
  });

  it("shows the data size as the main value with the added line", () => {
    const backup = makeBackup({ status: { size: "200Gi", dataSize: "15032385536", bytesAdded: "13827" } });
    render(tableWrap(<BackupRow backup={backup} showServer={false} onSelect={() => {}} onRestore={() => {}} />));
    expect(screen.getByText("14 GB")).toBeInTheDocument();
    expect(screen.getByText("14 KB added")).toBeInTheDocument();
    expect(screen.queryByText("200Gi")).not.toBeInTheDocument();
    expect(screen.queryByText("volume size")).not.toBeInTheDocument();
  });

  it("shows no added line when the space used in the store is unknown", () => {
    const backup = makeBackup({ status: { dataSize: "1073741824" } });
    render(tableWrap(<BackupRow backup={backup} showServer={false} onSelect={() => {}} onRestore={() => {}} />));
    expect(screen.getByText("1.0 GB")).toBeInTheDocument();
    expect(screen.queryByText(/ added$/)).not.toBeInTheDocument();
  });

  it("labels the size of a volume snapshot without data size as volume size", () => {
    const backup = makeBackup({ spec: { serverRef: { name: "alpha" }, strategy: "volume-snapshot" }, status: { size: "200Gi" } });
    render(tableWrap(<BackupRow backup={backup} showServer={false} onSelect={() => {}} onRestore={() => {}} />));
    expect(screen.getByText("200Gi")).toBeInTheDocument();
    expect(screen.getByText("volume size")).toBeInTheDocument();
  });

  it("shows an older Restic backup's size as its data size, without the volume size label", () => {
    const backup = makeBackup({ spec: { serverRef: { name: "alpha" }, strategy: "restic-snapshot" }, status: { size: "1073741824" } });
    render(tableWrap(<BackupRow backup={backup} showServer={false} onSelect={() => {}} onRestore={() => {}} />));
    expect(screen.getByText("1.0 GB")).toBeInTheDocument();
    expect(screen.queryByText("volume size")).not.toBeInTheDocument();
  });

  it("hides an action without a verified target or a current source grant", () => {
    const {rerender} = render(tableWrap(<BackupRow backup={makeBackup()} showServer={false} onSelect={()=>{}} onRestore={()=>{}} />));
    expect(screen.queryByRole("button",{name:"Restore"})).toBeNull();
    rerender(tableWrap(<BackupRow restoreEligible backup={makeBackup({canRestore:false})} showServer={false} onSelect={()=>{}} onRestore={()=>{}} />));
    expect(screen.queryByRole("button",{name:"Restore"})).toBeNull();
  });

  it("Restore button is enabled when phase=Succeeded with snapshotID", async () => {
    const onRestore = vi.fn();
    render(
      tableWrap(
        <BackupRow restoreEligible
          backup={makeBackup({
            metadata: { name: "alpha-1" },
            status: { phase: "Succeeded", snapshotID: "abc123" },
          })}
          showServer={false}
          onSelect={() => {}}
          onRestore={onRestore}
        />,
      ),
    );
    const btn = screen.getByRole("button", { name: "Restore" });
    expect(btn).toBeEnabled();
    await userEvent.click(btn);
    expect(onRestore).toHaveBeenCalled();
  });

  it("Restore button is disabled when no snapshotID", () => {
    render(
      tableWrap(
        <BackupRow restoreEligible
          backup={makeBackup({ status: { phase: "Succeeded" } })}
          showServer={false}
          onSelect={() => {}}
          onRestore={() => {}}
        />,
      ),
    );
    expect(screen.getByRole("button", { name: "Restore" })).toBeDisabled();
  });

  it("shows Awaiting snapshot ID instead of Succeeded while the snapshot ID is missing", () => {
    render(
      tableWrap(
        <BackupRow restoreEligible
          backup={makeBackup({ status: { phase: "Succeeded" } })}
          showServer={false}
          onSelect={() => {}}
          onRestore={() => {}}
        />,
      ),
    );
    expect(screen.getByText("Awaiting snapshot ID")).toBeInTheDocument();
    expect(screen.queryByText("Succeeded")).toBeNull();
  });

  it("Restore button is disabled when phase is not Succeeded", () => {
    render(
      tableWrap(
        <BackupRow restoreEligible
          backup={makeBackup({ status: { phase: "Running", snapshotID: "x" } })}
          showServer={false}
          onSelect={() => {}}
          onRestore={() => {}}
        />,
      ),
    );
    expect(screen.getByRole("button", { name: "Restore" })).toBeDisabled();
  });

  it("hides server column when showServer=false", () => {
    render(
      tableWrap(
        <BackupRow restoreEligible
          backup={makeBackup({ spec: { serverRef: { name: "srv-x" } } })}
          showServer={false}
          onSelect={() => {}}
          onRestore={() => {}}
        />,
      ),
    );
    expect(screen.queryByText("srv-x")).not.toBeInTheDocument();
  });

  it("shows the server name when showServer=true", () => {
    render(
      tableWrap(
        <BackupRow restoreEligible
          backup={makeBackup({ spec: { serverRef: { name: "srv-x" } } })}
          showServer={true}
          onSelect={() => {}}
          onRestore={() => {}}
        />,
      ),
    );
    expect(screen.getByText("srv-x")).toBeInTheDocument();
  });
});
