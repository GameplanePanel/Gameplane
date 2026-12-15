import { useQuery } from "@tanstack/react-query";
import { APIError } from "@/lib/api";
import { playerRows } from "@/lib/players";
import { useFreshPlayerRead, useModerationCapabilities } from "@/lib/useModerationCapabilities";
import { resourceCan, resourceKey, hasServerAction, useResourceAccess, useResourceClient, type ResourceTarget } from "@/lib/resourceTarget";

// A target can live for one minute. Count from the start of the request
// so a slow response, a throttled background tab or a suspended laptop
// cannot extend the time the panel is willing to submit a reference.
export const targetLifetime = 50_000;

async function read<T>(load: () => Promise<T>) {
  const issued = Date.now();
  return { issued, result: await load() };
}

function fresh(issued: number | undefined, refresh: () => Promise<unknown>) {
  const now = Date.now();
  if (issued !== undefined && now >= issued && now - issued < targetLifetime) return true;
  void refresh();
  return false;
}

function denied(error: unknown) {
  return error instanceof APIError && (error.status === 401 || error.status === 403);
}

export function usePlayerData(target: ResourceTarget) {
  const { name, namespace } = target;
  const access = useResourceAccess();
  const client = useResourceClient(target);
  const actions = access?.availableActions?.filter(id => id.startsWith("players.") || id.startsWith("allowlist."));
  const projected = actions !== undefined;
  const allowed = (id: string, legacy = false) => hasServerAction(access, id, legacy);
  const count = allowed("players.count", true);
  const roster = allowed("players.roster", true);
  const identities = allowed("players.identityDetails", true);
  const snapshotAllowed = count || roster;
  const projectedOptions = projected ? {
    gcTime: 0, refetchInterval: 40_000, refetchOnMount: "always" as const,
    refetchOnWindowFocus: "always" as const, refetchOnReconnect: "always" as const,
  } : {};
  const snapshot = useQuery({
    ...projectedOptions,
    queryKey: resourceKey(target, "players", name, namespace, actions),
    queryFn: ({ signal }) => read(() => client.withSignal(signal).Players.snapshot(name, namespace)),
    enabled: query => snapshotAllowed && !denied(query.state.error),
    refetchInterval: 5_000,
    staleTime: 15_000,
    retry: false,
  });
  const data = snapshotAllowed && snapshot.isSuccess && (!projected || snapshot.isFetchedAfterMount)
    ? snapshot.data.result : undefined;
  const supported = data?.capabilities;
  const live = useFreshPlayerRead(snapshot.dataUpdatedAt);
  const bans = allowed("players.bans", supported?.unban);
  const whitelist = allowed("allowlist.view", supported?.whitelist);
  const moderation = useModerationCapabilities(target,
    (roster && allowed("players.kick")) || (bans && (allowed("players.ban") || allowed("players.unban"))));
  const caps = {
    kick: roster && live && allowed("players.kick") && supported?.kick === true && moderation.verified?.kick === true,
    ban: roster && live && bans && allowed("players.ban") && supported?.ban === true && moderation.verified?.ban === true,
    bans, whitelist,
  };

  // Read each list independently. Neither its count nor a row reference
  // implies the right to carry out the related moderation operation.
  const banned = useQuery({
    ...projectedOptions,
    queryKey: resourceKey(target, "banned", name, namespace, actions),
    queryFn: ({ signal }) => read(() => client.withSignal(signal).Players.banned(name, namespace)),
    enabled: query => bans && !denied(query.state.error),
    retry: false,
  });
  const entries = useQuery({
    ...projectedOptions,
    queryKey: resourceKey(target, "whitelist", name, namespace, actions),
    queryFn: ({ signal }) => read(async () => {
      const api = client.withSignal(signal).Players;
      return projected ? api.whitelistEntries(name,namespace) :
        (await api.whitelist(name,namespace)).map(value => ({name:value, displayName:value, targets:undefined}));
    }),
    enabled: query => whitelist && !denied(query.state.error),
    retry: false,
  });

  // Operators are configured separately from live RCON. Only legacy APIs
  // require a discovery probe when the initial snapshot cannot be read.
  const legacyRead = resourceCan(access?.permissions ?? [], "servers:read") || !!(access?.isOwner || access?.isCollaborator);
  const readOperators = allowed("players.operators", legacyRead && !denied(snapshot.error) &&
    (supported?.operators === true || snapshot.isError));
  const unsupported = (err: unknown) => err instanceof APIError && [404,501].includes(err.status);
  const operators = useQuery({
    ...projectedOptions,
    queryKey: resourceKey(target, "operators", name, namespace, actions),
    queryFn: ({ signal }) => client.withSignal(signal).Players.operators(name, namespace),
    enabled: query => readOperators && !denied(query.state.error) && !unsupported(query.state.error),
    retry: false,
  });
  const queries = [snapshotAllowed && snapshot, bans && banned, whitelist && entries, readOperators && operators,
    moderation.enabled && moderation];
  const current = (q: {isSuccess:boolean; isFetchedAfterMount:boolean}) => q.isSuccess && (!projected || q.isFetchedAfterMount);
  const writable = projected && !!target.uid && !!target.namespace;
  const whitelistRows = whitelist && current(entries) ? entries.data?.result : undefined;
  const canWriteWhitelist = writable && whitelistRows !== undefined;

  return {
    projected, data, caps, identities, mayCount:count, mayRoster:roster,
    rows:roster ? playerRows(data,identities) : [],
    snapshotError:snapshot.error,
    snapshotIssued:snapshot.data?.issued,
    currentRoster:(issued = snapshot.data?.issued) => fresh(issued,snapshot.refetch) && moderation.current(),
    currentBanList:() => fresh(banned.data?.issued,banned.refetch) && moderation.current(),
    currentWhitelist:() => fresh(entries.data?.issued,entries.refetch),
    banned:bans && current(banned) ? banned.data?.result : undefined,
    bannedFetching:banned.isFetching,
    bannedFailed:banned.isError,
    mayUnban:writable && bans && allowed("players.unban") && moderation.verified?.unban === true,
    maySeeBanDetails:allowed("players.banDetails", true),
    whitelist:whitelistRows,
    whitelistFetching:entries.isFetching,
    whitelistFailed:entries.isError,
    mayAdd:canWriteWhitelist && allowed("allowlist.add",true),
    mayRemove:canWriteWhitelist && allowed("allowlist.remove",true),
    hasOperators:readOperators && !unsupported(operators.error),
    operators:current(operators) ? operators.data : undefined,
    operatorsError:operators.error,
    refreshing:queries.some(q => q && q.isFetching),
    refreshPlayers:() => { for (const query of queries) if (query) void query.refetch(); },
  };
}
