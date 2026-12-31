import type { IntlShape } from "react-intl";
import type { ResourceClient } from "@/lib/endpoints";
import { useOptionalIntl } from "@/lib/i18n/format";
import { useClusterChoices, type ClusterChoiceList, type ClusterChoiceState } from "@/lib/useClusterChoices";
import type { StorageClassesResponse } from "@/types";

type StorageClassList = ClusterChoiceList & Pick<StorageClassesResponse, "defaultName" | "defaultSource">;

export type StorageClassState = ClusterChoiceState<StorageClassList>;

/** Reads the storage a new server can be placed on, for a ClusterPicker. */
export function useStorageClasses(client: ResourceClient, scope: { cluster: string; namespace: string }, enabled: boolean): StorageClassState {
  const intl = useOptionalIntl();
  const clusterDefault = intl.formatMessage({ id: "web.lib.storage_classes.cluster_default", defaultMessage: "Cluster default", description: "Mark beside the storage class that the cluster uses when none is named" });
  return useClusterChoices<StorageClassList>({
    queryKey: ["storage-classes", scope.cluster, scope.namespace, intl.locale],
    enabled,
    queryFn: async (signal) => {
      const { available, defaultName, defaultSource, items } = await client.withSignal(signal).StorageClasses.list(scope.namespace);
      return {
        available, defaultName, defaultSource,
        items: items.map((item) => ({ name: item.name, hint: item.provisioner, tag: item.clusterDefault ? clusterDefault : undefined })),
      };
    },
  });
}

/** The class a server gets when none is chosen; "" when it is not known. */
export function defaultStorageClass(state: StorageClassState, templateClass?: string): string {
  return templateClass || (state.data?.available ? state.data.defaultName : "");
}

/** Text of the "no choice" entry, with the name of the default when it is known. */
export function defaultStorageClassLabel(intl: IntlShape, state: StorageClassState, templateClass?: string): string {
  const name = defaultStorageClass(state, templateClass);
  return name
    ? intl.formatMessage({ id: "web.lib.storage_classes.default_name", defaultMessage: "Default ({name})", description: "Storage class dropdown: entry for not choosing a storage class; {name} is the class the server then gets" }, { name })
    : intl.formatMessage({ id: "web.lib.storage_classes.default", defaultMessage: "Default", description: "Storage class dropdown: entry for not choosing a storage class, when the name of the default is not known" });
}
