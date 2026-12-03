import type {GameServer} from "@/types";
import {useOptionalIntl} from "@/lib/i18n/format";
import {useResourceAccess,useResourceTarget} from "@/lib/resourceTarget";
import {ServerMembers} from "@/components/access/ServerMembers";
import {accessMessages as m} from "@/components/access/accessMessages";

export function AccessSection({gs}:{gs?:GameServer}){
  const intl=useOptionalIntl();
  const target=useResourceTarget({name:gs?.metadata.name??"",namespace:gs?.metadata.namespace});
  const access=useResourceAccess();
  if(!gs)return <p role="status">{intl.formatMessage(m.loading)}</p>;
  if(!access?.canViewMembers)return <p>{intl.formatMessage(m.denied)}</p>;
  return <ServerMembers key={target.uid} target={target}/>;
}
