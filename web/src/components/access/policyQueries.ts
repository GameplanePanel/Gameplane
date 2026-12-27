import { useQuery } from "@tanstack/react-query";
import { APIError } from "@/lib/api";
import { can, useMe } from "@/lib/auth";
import { roleLibraryKey, serverRoles } from "@/lib/serverAccess";

export function usePolicyAdmin() {
  const me = useMe(10_000);
  return !refusedPolicyRead(me.error) && can(me.data, "*") ? me.data : undefined;
}

export function refusedPolicyRead(error:unknown) {
  return error instanceof APIError && [401,403].includes(error.status);
}

export function policyRead(enabled = true) {
  return {
    enabled: (query:{state:{error:Error|null}}) => enabled && !refusedPolicyRead(query.state.error),
    refetchInterval:10_000, retry:false,
  };
}

export function useRoleLibrary(adminId:number, enabled = true) {
  return useQuery({
    queryKey:[...roleLibraryKey,adminId], queryFn:serverRoles.list, ...policyRead(enabled),
  });
}
