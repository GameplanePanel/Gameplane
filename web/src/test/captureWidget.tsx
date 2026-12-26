import type { ReactElement } from "react";
import type { GameServer } from "@/types";
import { ResourceTargetProvider, type ResourceTarget } from "@/lib/resourceTarget";
import { renderWithQuery as renderQuery } from "./render";

export function renderCaptureWidget(ui: ReactElement<{gs?: GameServer}>, permissions = ["captures:manage"], target: ResourceTarget = { cluster: "remote", namespace: "gameplane-games", name: "alpha", uid: "remote/gameplane-games/alpha" }) {
  const read = permissions.includes("captures:manage");
  const enabled = !!ui.props.gs?.spec.capture?.enabled;
  return renderQuery(
    <ResourceTargetProvider target={target}
      access={{ capture: { read, enabled, enable: read, disable: read, start: read }, canWrite: false, canControl: false, canConsole: false, canDelete: false, isOwner: false, isCollaborator: false, permissions }}>
      {ui}
    </ResourceTargetProvider>,
  );
}
