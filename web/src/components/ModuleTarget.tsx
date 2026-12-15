import { Fragment, type ReactNode } from "react";
import { useQuery } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import { Card, CardContent } from "@heroui/react";
import { Clusters } from "@/lib/endpoints";
import { useCurrentCluster } from "@/lib/cluster";
import { useInstallation } from "@/lib/useInstallation";
import { ClusterSelector } from "@/components/ClusterSelector";
import { ErrorCard } from "@/components/ui/ErrorCard";
import { LoadingCard } from "@/components/ui/LoadingCard";
import { useMe } from "@/lib/auth";
import { modulePermissions, type ModulePermissions } from "@/lib/modulePermissions";
import { APIError } from "@/lib/api";
import { useOptionalIntl } from "@/lib/i18n/format";

const unauthorized = (error: unknown) => error instanceof APIError && [401, 403].includes(error.status);

interface ModuleTargetProps {
  children: (cluster: string, access: ModulePermissions, clusterDisplayName: string, selector: ReactNode, unavailable: boolean) => ReactNode;
  sourcesOnly?: boolean;
  loadingMessage?: string;
  renderFallback?: (state: ReactNode, selector: ReactNode) => ReactNode;
}

function defaultFallback(state: ReactNode, selector: ReactNode) {
  return <>{selector}{state}</>;
}

// Do not mount workload queries until the installation and target are known.
// Combined installations retain their existing local module catalog.
export function ModuleTarget({ children, sourcesOnly, loadingMessage: loadingMessageProp, renderFallback = defaultFallback }: ModuleTargetProps) {
  const intl = useOptionalIntl();
  const loadingMessage = loadingMessageProp ?? intl.formatMessage({ id: "web.components.module_target.loading_installation", defaultMessage: "Loading installation…", description: "Module target: loading message while the installation settings load, used when no loadingMessage is passed" });
  const installation = useInstallation();
  const identity = useMe(10_000);
  const selected = useCurrentCluster();
  const registry = useQuery({
    queryKey: ["clusters"], queryFn: () => Clusters.list(),
    enabled: installation.data?.standalone === true,
    refetchInterval: 30_000,
  });
  if (installation.isPending) return <LoadingCard message={loadingMessage} />;
  if (installation.isError && (!installation.data || unauthorized(installation.error))) return <ErrorCard message={intl.formatMessage({ id: "web.components.module_target.couldn_t_load_installation_capabilities", defaultMessage: "Couldn't load installation capabilities.", description: "Module target: error card message shown when the installation's capabilities cannot be loaded; the card has a retry button" })} onRetry={() => void installation.refetch()} />;
  const selector = installation.data.standalone ? <ClusterSelector /> : null;
  const fallback = (state: ReactNode) => renderFallback(state, selector);
  const renderTarget = (cluster: string, clusterDisplayName = cluster) => {
    if (identity.isPending) return fallback(<LoadingCard message={intl.formatMessage({ id: "web.components.module_target.loading_permissions", defaultMessage: "Loading permissions\u2026", description: "Module target: loading message while permissions load" })} />);
    if (identity.isError && (!identity.data || unauthorized(identity.error))) return fallback(<ErrorCard message={intl.formatMessage({ id: "web.components.module_target.permissions_error", defaultMessage: "Couldn't load your permissions.", description: "Module target: error message when permissions fail to load" })} onRetry={() => void identity.refetch()} />);
    const access = modulePermissions(identity.data, cluster);
    const available = access.sources || (!sourcesOnly && (access.catalog || access.installed));
    const unavailable = identity.isError || installation.isError || (installation.data.standalone && registry.isError);
    return <Fragment key={JSON.stringify([cluster, access])}>
      {identity.isError && <ErrorCard message={intl.formatMessage({ id: "web.components.module_target.permissions_error", defaultMessage: "Couldn't load your permissions.", description: "Module target: error message when permissions fail to load" })} onRetry={() => void identity.refetch()} />}
      {available
        ? children(cluster, access, clusterDisplayName, selector, unavailable)
        : fallback(<ErrorCard message={intl.formatMessage({ id: "web.components.module_target.no_permission", defaultMessage: "You don't have permission to view modules on this cluster.", description: "Module target: message shown when the user cannot view modules on this cluster" })} />)}
    </Fragment>;
  };
  const installationError = installation.isError && <ErrorCard message={intl.formatMessage({ id: "web.components.module_target.couldn_t_load_installation_capabilities", defaultMessage: "Couldn't load installation capabilities.", description: "Module target: error card message shown when the installation's capabilities cannot be loaded; the card has a retry button" })} onRetry={() => void installation.refetch()} />;
  if (!installation.data.standalone) return <>{installationError}{renderTarget("local")}</>;
  const target = registry.data?.items.find((cluster) => cluster.name === selected);
  return <div className="space-y-4">
    {installationError}
    {registry.isError && registry.data && !unauthorized(registry.error) && <ErrorCard message={intl.formatMessage({ id: "web.components.module_target.couldn_t_load_registered_clusters", defaultMessage: "Couldn't load registered clusters.", description: "Module target: error card message shown when the list of registered clusters cannot be loaded; the card has a retry button" })} onRetry={() => void registry.refetch()} />}
    {registry.isPending ? fallback(<LoadingCard message={intl.formatMessage({ id: "web.components.module_target.loading_clusters", defaultMessage: "Loading clusters…", description: "Module target: loading text shown while the list of registered clusters is being fetched" })} />)
      : registry.isError && (!registry.data || unauthorized(registry.error)) ? fallback(<ErrorCard message={intl.formatMessage({ id: "web.components.module_target.couldn_t_load_registered_clusters", defaultMessage: "Couldn't load registered clusters.", description: "Module target: error card message shown when the list of registered clusters cannot be loaded; the card has a retry button" })} onRetry={() => void registry.refetch()} />)
      : target ? renderTarget(target.name, target.displayName || target.name)
      : fallback(<Card><CardContent className="space-y-2 p-6">
        <h2 className="font-medium">{intl.formatMessage({ id: "web.components.module_target.select_a_workload_cluster", defaultMessage: "Select a workload cluster", description: "Module target: heading of the empty state asking the user to pick a workload cluster before its modules can be shown" })}</h2>
        <p className="text-sm text-muted">{intl.formatMessage({ id: "web.components.module_target.modules_and_their_sources_are_managed", defaultMessage: "Modules and their sources are managed by the operator on a registered workload cluster.", description: "Module target: explanation under the select-a-cluster heading saying modules and their sources are managed by the operator on a registered workload cluster" })}</p>
        <Link to="/clusters" className="text-sm text-primary">{intl.formatMessage({ id: "web.components.module_target.manage_clusters", defaultMessage: "Manage clusters", description: "Module target: link in the select-a-cluster empty state that opens the clusters page; keep it short" })}</Link>
      </CardContent></Card>)}
  </div>;
}
