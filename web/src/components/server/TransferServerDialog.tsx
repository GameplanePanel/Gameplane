import { useEffect, useRef, useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import {
  Modal, ModalBackdrop, ModalContainer, ModalDialog, ModalHeader, ModalHeading, ModalBody,
  ModalFooter, Button, ListBox, Popover, PopoverTrigger, PopoverContent,
  TextField, Label, Input, Description,
} from "@heroui/react";
import { TextOption } from "@/components/ui/TextOption";
import { ChevronDown } from "lucide-react";
import { isValidAccount } from "@/components/access/AccessAccountField";
import { useResourceAccess, useResourceClient, useResourceTarget, resourceKey, type ResourceTarget, type ServerAccess } from "@/lib/resourceTarget";
import { can, useMe } from "@/lib/auth";
import { errorTextIntl } from "@/lib/errors";
import { OWNER_ANNOTATION, OWNER_ID_ANNOTATION } from "@/lib/annotations";
import { useOptionalIntl } from "@/lib/i18n/format";
import type { GameServer, User } from "@/types";

interface Props {
  target?: ResourceTarget;
  access?: ServerAccess;
  name: string;
  ns?: string;
  open: boolean;
  onOpenChange: (open: boolean) => void;
  onTransferred?: () => void;
}

type Recipient = {id:number; username?:string};
type TransferProps = Props & {target:ResourceTarget;access:ServerAccess};

function recipientLabel(recipient:Recipient) {
  return recipient.username ? recipient.username + " (#" + recipient.id + ")" : "#" + recipient.id;
}

function reviewFor(user:User | undefined, server:GameServer | undefined, target:ResourceTarget, access:ServerAccess) {
  if (!user?.id || !server || server.metadata.uid !== target.uid || server.metadata.name !== target.name ||
      server.metadata.namespace !== target.namespace) return;
  const annotations = server.metadata.annotations;
  const read = can(user,"users:read");
  const list = can(user,"users:list");
  const lookup = can(user,"users:lookup");
  // A restricted owner projection can omit both owner annotations.
  return {
    actor:user.id, role:user.role, read, list, lookup,
    owner:annotations?.[OWNER_ANNOTATION],
    ownerId:annotations?.[OWNER_ID_ANNOTATION] ?? (access.isOwner ? String(user.id) : undefined),
    full:access.fullSettings === true,
  };
}

export function TransferServerDialog(props:Props) {
  const {name,ns,open}=props;
  const target=useResourceTarget({name,namespace:ns},props.target);
  const access=useResourceAccess(props.access);
  if (!open || !access?.canDelete || !target.uid || !target.namespace || target.name !== name ||
      (ns && ns !== target.namespace)) return null;
  return <LiveTransfer key={JSON.stringify(resourceKey(target,"transfer"))} {...props} target={target} access={access}/>;
}

function LiveTransfer(props:TransferProps) {
  const {target,access}=props;
  const client=useResourceClient(target);
  const identity=useMe(10_000);
  const source=useQuery({
    queryKey:resourceKey(target,"transfer-server"),
    queryFn:({signal})=>client.withSignal(signal).Servers.get(target.name,target.namespace),
    retry:false, staleTime:0, gcTime:0, refetchInterval:5000,
  });
  const review=source.isSuccess && identity.isSuccess ? reviewFor(identity.data,source.data,target,access) : undefined;
  const key=JSON.stringify(review);
  // Opening the dialog starts both reads. Keep the same Cancel button under
  // the pointer while the first result arrives. Only a previous verified
  // review can have a selected recipient or pending transfer to discard.
  const [session,setSession]=useState({key, generation:0});
  if (session.key !== key) {
    setSession({key, generation:session.generation + (session.key === undefined ? 0 : 1)});
  }
  const recheck=async()=>{
    const [actor,server]=await Promise.all([identity.refetch(),source.refetch()]);
    return actor.isSuccess && server.isSuccess &&
      key === JSON.stringify(reviewFor(actor.data,server.data,target,access));
  };
  return <TransferForm key={session.generation} {...props} review={review} recheck={recheck}
    failed={!review && !source.isPending && !identity.isPending} />;
}

function TransferForm({
  target, onOpenChange, onTransferred, review, recheck, failed,
}: TransferProps & {review:ReturnType<typeof reviewFor>;recheck:()=>Promise<boolean>;failed:boolean}) {
  const intl=useOptionalIntl();
  const client=useResourceClient(target);
  const {Servers}=client;
  const qc=useQueryClient();
  const active=useRef(false);
  useEffect(()=>{
    active.current=true;
    return ()=>{ active.current=false; };
  },[]);
  const [choice,setChoice]=useState<Recipient>();
  const [popover,setPopover]=useState(false);
  const [value,setValue]=useState("");
  const directory=!!review && (review.read || review.list);
  const exact=!!review && !directory && review.lookup;
  const users=useQuery({
    queryKey:resourceKey(target,"transfer-candidates",review?.actor,review?.read,review?.list),
    queryFn:({signal})=>client.withSignal(signal).Servers.transferOptions(target.name,target.namespace),
    enabled:directory, retry:false, staleTime:0, gcTime:0, refetchInterval:5000,
  });
  const candidates=(rows?:Pick<User,"id"|"username"|"provider"|"enrollment">[])=>rows?.filter(row=>
    row.provider!=="pending" && !row.enrollment && row.username && Number.isSafeInteger(row.id) &&
    row.id>0 && String(row.id)!==review?.ownerId && row.username!==review?.owner) ?? [];
  const lookupAccount=async(input:string)=>{
    const username=input.trim();
    const rows=await Servers.transferOptions(target.name,target.namespace,username);
    if (rows.length!==1 || rows[0].username!==username) return null;
    return candidates(rows)[0] ?? null;
  };
  const lookup=useMutation({mutationFn:lookupAccount});
  const available=directory && users.isSuccess ? candidates(users.data) : [];
  const matches=(row:Recipient,other:Recipient)=>row.id===other.id && row.username===other.username;
  if (choice && !available.some(row=>matches(row,choice))) setChoice(undefined);
  if (popover && (!directory || !users.isSuccess)) setPopover(false);
  const valid=isValidAccount(value,exact);
  const lookedUp=exact && lookup.isSuccess && lookup.data?.username===value.trim() &&
    Number.isSafeInteger(lookup.data.id) && lookup.data.id>0 ? lookup.data : undefined;
  const result=directory ? choice : exact ? lookedUp : valid ? {id:Number(value)} : undefined;
  const selected=review && result && String(result.id)!==review.ownerId &&
    (!result.username || result.username!==review.owner) ? result : undefined;
  const unavailable=intl.formatMessage({
    id:"web.components.server.transfer_server_dialog.unavailable",defaultMessage:"The server or recipient could not be verified. Review the transfer again.",
    description:"Transfer dialog: the target or account changed or an identity check failed",
  });

  const transfer=useMutation({
    mutationFn:async(recipient:Recipient)=>{
      const current=await recheck();
      let same=current;
      if (same && directory) {
        const fresh=await users.refetch();
        same=fresh.isSuccess && candidates(fresh.data).some(row=>matches(row,recipient));
      } else if (same && exact) {
        const fresh=await lookupAccount(value).catch(()=>undefined);
        same=!!fresh && matches(fresh,recipient);
      }
      if (!same || !active.current) {
        if (active.current) {
          lookup.reset();
          setChoice(undefined);
          setValue("");
        }
        throw new Error(unavailable);
      }
      return Servers.transfer(target.name,recipient.id,target.namespace);
    },
    onSuccess:()=>{
      void qc.invalidateQueries({queryKey:["fleet"]});
      void qc.invalidateQueries({queryKey:resourceKey(target,"server")});
      void qc.invalidateQueries({queryKey:resourceKey(target,"access")});
      onOpenChange(false);
      onTransferred?.();
    },
  });
  const busy=transfer.isPending;
  const label=intl.formatMessage({ id:"web.components.server.transfer_server_dialog.transfer_to",defaultMessage:"Transfer to",description:"Transfer server dialog: label for the list of possible new owners" });
  const owner=review?.owner ?? (review?.full && !review.ownerId
    ? intl.formatMessage({id:"web.components.server.transfer_server_dialog.unassigned",defaultMessage:"unassigned",description:"Transfer server dialog: shown when the server has no owner"})
    : undefined);
  return (
    <Modal isOpen onOpenChange={onOpenChange}>
      <ModalBackdrop isDismissable={!busy} isKeyboardDismissDisabled={busy}>
        <ModalContainer>
          <ModalDialog>
            <ModalHeader>
              <ModalHeading>{intl.formatMessage({ id:"web.components.server.transfer_server_dialog.transfer_name",defaultMessage:"Transfer {name}",description:"Transfer server dialog: sentence with name in ModalHeading" },{name:target.name})}</ModalHeading>
            </ModalHeader>
            <ModalBody>
              <div className="flex flex-col gap-3">
                {owner && <div className="break-all text-sm text-muted">
                  {intl.formatMessage({ id:"web.components.server.transfer_server_dialog.current_owner",defaultMessage:"Current owner: {owner}.",description:"Transfer server dialog: current owner line; {owner} is the owner username or the unassigned label" },{owner})}
                </div>}
                {failed && <div role="alert" className="text-sm text-danger">{unavailable}</div>}
                {directory && (users.isError ?
                  <div role="alert" className="text-sm text-danger">{intl.formatMessage({id:"web.components.server.transfer_server_dialog.list_failed",defaultMessage:"Could not load the user list. Check your access and try again.",description:"Transfer dialog: the permitted directory is unavailable"})}</div>
                  : users.isSuccess && <>
                    <div className="text-sm">{label}</div>
                    <Popover isOpen={popover && !busy} onOpenChange={open=>setPopover(open && !busy)}>
                      <PopoverTrigger aria-disabled={busy} className="flex items-center justify-between gap-2 rounded-lg border border-border bg-card px-3 py-2 text-sm hover:bg-surface">
                        <span className="break-all">{choice ? recipientLabel(choice) : intl.formatMessage({id:"web.components.server.transfer_server_dialog.select_user",defaultMessage:"Select a user…",description:"Transfer server dialog: placeholder of the user select when none is chosen"})}</span>
                        <ChevronDown aria-hidden="true" className="size-4"/>
                      </PopoverTrigger>
                      <PopoverContent className="max-h-72 overflow-y-auto">
                        <ListBox aria-label={label} selectionMode="single" onSelectionChange={keys=>{
                          const [id]=keys==="all"?[]:keys;
                          const row=available.find(u=>u.id===id);
                          if (row) setChoice({id:row.id,username:row.username});
                          transfer.reset();
                          setPopover(false);
                        }}>
                          {available.map(u=><TextOption key={u.id} id={u.id}>{recipientLabel(u)}</TextOption>)}
                        </ListBox>
                      </PopoverContent>
                    </Popover>
                  </>)}
                {review && !directory && <div className="flex items-end gap-2">
                  <TextField className="min-w-0 flex-1" value={value} isDisabled={busy} onChange={text=>{
                    setValue(text);
                    lookup.reset();
                    transfer.reset();
                  }}>
                    <Label>{exact ? intl.formatMessage({id:"web.access.username",defaultMessage:"Exact username",description:"Enter the exact identifier of an account"})
                      : intl.formatMessage({id:"web.components.server.transfer_server_dialog.user_id",defaultMessage:"User ID",description:"Transfer dialog: numeric recipient account ID"})}</Label>
                    <Input type="text" inputMode={exact?"text":"numeric"} autoComplete="off"/>
                    {!exact && <Description>{intl.formatMessage({id:"web.components.server.transfer_server_dialog.user_id_hint",defaultMessage:"Enter the recipient’s numeric account ID.",description:"Transfer dialog: hint for owners without account lookup privileges"})}</Description>}
                  </TextField>
                  {exact && <Button size="sm" variant="outline" isDisabled={!valid || busy || lookup.isPending} onPress={()=>lookup.mutate(value)}>
                    {intl.formatMessage({id:"web.components.server.transfer_server_dialog.lookup",defaultMessage:"Look up",description:"Transfer dialog: find the exact recipient account"})}
                  </Button>}
                </div>}
                {(lookup.isError || (result && !selected) || (exact && lookup.isSuccess && !lookedUp)) &&
                  <div role="alert" className="text-sm text-danger">{unavailable}</div>}
                {selected && <div className="break-all text-sm" role="status">{intl.formatMessage({
                  id:"web.components.server.transfer_server_dialog.confirm_recipient",defaultMessage:"Transfer this server to {recipient}?",
                  description:"Transfer dialog: {recipient} is an account number with the username when available",
                },{recipient:recipientLabel(selected)})}</div>}
                {transfer.isError && <div role="alert" className="text-sm text-danger">
                  {errorTextIntl(intl,transfer.error,intl.formatMessage({id:"web.components.server.transfer_server_dialog.transfer_failed",defaultMessage:"transfer failed",description:"Transfer server dialog: fallback error text when the transfer request fails without a message"}))}
                </div>}
              </div>
            </ModalBody>
            <ModalFooter>
              <Button variant="ghost" size="sm" isDisabled={busy} onPress={()=>onOpenChange(false)}>
                {intl.formatMessage({id:"web.components.server.transfer_server_dialog.cancel",defaultMessage:"Cancel",description:"Transfer server dialog: button that closes the dialog without transferring the server; keep it short"})}
              </Button>
              <Button size="sm" isDisabled={!selected || busy} onPress={()=>{if(selected) transfer.mutate(selected);}}>
                {busy ? intl.formatMessage({id:"web.components.server.transfer_server_dialog.transferring",defaultMessage:"Transferring…",description:"Transfer server dialog: submit button label while the transfer runs"})
                  : intl.formatMessage({id:"web.components.server.transfer_server_dialog.transfer",defaultMessage:"Transfer",description:"Transfer server dialog: submit button label"})}
              </Button>
            </ModalFooter>
          </ModalDialog>
        </ModalContainer>
      </ModalBackdrop>
    </Modal>
  );
}
