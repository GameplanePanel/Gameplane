import {useQuery} from "@tanstack/react-query";
import {api} from "./api";
import {resourceKey,useResourceAccess,type ResourceTarget} from "./resourceTarget";
import type {Selector} from "./serverAccess";

export interface ActionRequest {
  action:string;
  operation:{transport:"HTTP"|"WebSocket";name:string};
  selector?:Selector;
  resource?:{name:string;uid:string;generation?:number;dropTopFolder?:boolean};
  value?:unknown;
}
export const httpAction = (action:string,name:string):ActionRequest => ({action,operation:{transport:"HTTP",name}});

export function useServerActionDecisions(target: ResourceTarget, requests: Record<string,ActionRequest>) {
  const access=useResourceAccess();
  const entries=Object.entries(requests);
  const modern=access?.availableActions !== undefined;
  const query=useQuery({
    queryKey:[...resourceKey(target,"decisions"),entries,access?.availableActions],
    enabled:modern && !!target.uid && !!target.namespace && entries.length>0,
    retry:false,refetchInterval:10000,
    queryFn:async({signal})=>{
      const result:Record<string,boolean>={};
      // Keep each request within the preview API's limit for large file listings.
      for(let offset=0;offset<entries.length;offset+=256) {
        const batch=entries.slice(offset,offset+256);
        const params=new URLSearchParams({namespace:target.namespace!});
        const decisions=await api<{status:string}[]>("/servers/"+encodeURIComponent(target.name)+"/access/preview?"+params,{
          method:"POST",cluster:target.cluster,signal,body:{expectedUid:target.uid,requests:batch.map(([,request])=>request)},
        });
        batch.forEach(([key],i)=>{result[key]=decisions[i]?.status==="permitted";});
      }
      return result;
    },
  });
  return (key:string,legacy=false) => modern ? !query.isError && query.data?.[key]===true : legacy;
}
