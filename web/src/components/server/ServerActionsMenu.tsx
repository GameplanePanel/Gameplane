import { useState } from "react";
import { suggestedCloneName, useClonePreview, type CloneReview } from "@/lib/useClonePreview";
import {
  ArrowRightLeft,
  Copy,
  Eraser,
  MoreHorizontal,
  Trash2,
} from "lucide-react";
import { buttonVariants } from "@heroui/styles";
import type { GameServer } from "@/types";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from "@/components/ui/DropdownMenu";
import { useResourceTarget, useResourceAccess, type ResourceTarget, type ServerAccess } from "@/lib/resourceTarget";

import { CloneServerDialog } from "./CloneServerDialog";
import { DeleteServerDialog } from "./DeleteServerDialog";
import { TransferServerDialog } from "./TransferServerDialog";
import { WipeServerDialog } from "./WipeServerDialog";
import { useOptionalIntl } from "@/lib/i18n/format";

interface Props {
  target?: ResourceTarget;
  access?: ServerAccess;
  gs: GameServer;
  onDeleted?: () => void;
  onTransferred?: () => void;
}

export function ServerActionsMenu({ gs, onDeleted, onTransferred, target: explicitTarget, access: explicitAccess }: Props) {
  const intl = useOptionalIntl();
  const ns = gs.metadata.namespace;
  const target = useResourceTarget({ name: gs.metadata.name, namespace: ns }, explicitTarget);
  const access = useResourceAccess(explicitAccess);
  const bound = !!target.uid && !!target.namespace && target.name === gs.metadata.name &&
    target.namespace === ns && target.uid === gs.metadata.uid;
  const [menuOpen, setMenuOpen] = useState(false);
  const clonePreview = useClonePreview(target, suggestedCloneName(target.name), bound && menuOpen);
  const preview = bound && clonePreview.isSuccess && !clonePreview.isFetching ? clonePreview.data : null;
  const canManage = bound && access?.canDelete === true;
  const ownerHint = canManage ? undefined : intl.formatMessage({
    id: "web.components.server.server_actions_menu.requires_owner_or_admin",
    defaultMessage: "Requires server owner or primary panel admin",
    description: "Server actions menu: requirement for transfer, wipe and deletion",
  });
  const [cloneReview,setCloneReview] = useState<CloneReview | null>(null);
  const [ownerAction,setOwnerAction] = useState<"transfer" | "wipe" | "delete">();
  const identity = JSON.stringify([target.cluster,target.namespace,target.name,target.uid]);
  const [previous,setPrevious] = useState(identity);
  if (identity !== previous) {
    setPrevious(identity);
    setCloneReview(null);
    setMenuOpen(false);
  } else if (!bound && cloneReview) setCloneReview(null);
  if (ownerAction && (!canManage || identity !== previous)) setOwnerAction(undefined);
  const closeOwnerAction = (open:boolean) => { if (!open) setOwnerAction(undefined); };
  if (!bound) return null;

  return (
    <>
      <DropdownMenu key={identity} onOpenChange={setMenuOpen}>
        <DropdownMenuTrigger
          className={buttonVariants({ isIconOnly: true, variant: "ghost", className: "rounded-full" })}
          aria-label={intl.formatMessage({ id: "web.components.server.server_actions_menu.server_actions", defaultMessage: "Server actions", description: "Server actions menu: screen-reader label for the icon-only menu button that opens the server actions; not visible on screen" })}
        >
          <MoreHorizontal className="h-4 w-4" />
        </DropdownMenuTrigger>
        <DropdownMenuContent>
          <DropdownMenuItem
            icon={<Copy className="h-4 w-4" />}
            label={intl.formatMessage({ id: "web.components.server.server_actions_menu.clone_server", defaultMessage: "Clone server", description: "Server actions menu: menu item that opens the Clone server dialog; keep it short" })}
            onSelect={() => setCloneReview(preview)}
            disabled={!preview}
            hint={preview ? undefined : intl.formatMessage({ id: "web.components.server.clone_server_dialog.forbidden", defaultMessage: "Your role does not allow cloning servers.", description: "Clone server dialog: error when the user\u0027s role may not clone servers" })}
          />
          <DropdownMenuItem
            icon={<ArrowRightLeft className="h-4 w-4" />}
            label={intl.formatMessage({ id: "web.components.server.server_actions_menu.transfer_ownership", defaultMessage: "Transfer ownership", description: "Server actions menu: menu item that opens the transfer ownership dialog; disabled with a hint for users without ownership or primary panel admin rights; keep it short" })}
            onSelect={() => setOwnerAction("transfer")}
            disabled={!canManage}
            hint={ownerHint}
          />
          <DropdownMenuItem
            icon={<Eraser className="h-4 w-4" />}
            label={intl.formatMessage({ id: "web.components.server.server_actions_menu.wipe_world_data", defaultMessage: "Wipe world data", description: "Server actions menu: menu item that opens the wipe world data dialog; disabled with a hint for users without ownership or primary panel admin rights; keep it short" })}
            onSelect={() => setOwnerAction("wipe")}
            disabled={!canManage}
            hint={ownerHint}
            destructive
          />
          <DropdownMenuSeparator />
          <DropdownMenuItem
            icon={<Trash2 className="h-4 w-4" />}
            label={intl.formatMessage({ id: "web.components.server.server_actions_menu.delete_server", defaultMessage: "Delete server", description: "Server actions menu: destructive menu item that opens the delete server dialog; keep it short" })}
            onSelect={() => setOwnerAction("delete")}
            disabled={!canManage}
            hint={ownerHint}
            destructive
          />
        </DropdownMenuContent>
      </DropdownMenu>

      <CloneServerDialog
        target={target}
        open={!!cloneReview}
        review={cloneReview ?? undefined}
        onOpenChange={open=>{ if(!open) setCloneReview(null); }}
        sourceName={gs.metadata.name}
        ns={ns}
      />
      {ownerAction === "transfer" && <TransferServerDialog
        target={target}
        access={access}
        name={gs.metadata.name}
        ns={ns}
        open
        onOpenChange={closeOwnerAction}
        onTransferred={onTransferred}
      />}
      {ownerAction === "wipe" && <WipeServerDialog
        target={target}
        name={gs.metadata.name}
        ns={ns}
        open
        onOpenChange={closeOwnerAction}
      />}
      {ownerAction === "delete" && <DeleteServerDialog
        target={target}
        name={gs.metadata.name}
        ns={ns}
        open
        onOpenChange={closeOwnerAction}
        onDeleted={onDeleted}
      />}
    </>
  );
}
