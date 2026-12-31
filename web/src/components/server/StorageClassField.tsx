import { ClusterPicker } from "@/components/ui/ClusterPicker";
import { useOptionalIntl } from "@/lib/i18n/format";
import { defaultStorageClass, defaultStorageClassLabel, type StorageClassState } from "@/lib/storageClasses";
import { isValidStorageClassName } from "@/lib/validation";

/** Chooses the storage a new server's data is kept on. Empty means the default. */
export function StorageClassField({ value, onChange, templateClass, choices }: {
  value: string;
  onChange: (name: string) => void;
  /** Class the chosen game template names, which wins over the cluster's default. */
  templateClass?: string;
  choices: StorageClassState;
}) {
  const intl = useOptionalIntl();
  const invalid = value !== "" && !isValidStorageClassName(value);
  const name = value || templateClass || "";
  const read = choices.data?.available === true;

  let warning: string | undefined;
  if (read && !invalid && name && !choices.partial && !choices.items.some((item) => item.name === name)) {
    warning = intl.formatMessage({ id: "web.components.server.storage_class_field.not_in_cluster", defaultMessage: "{name} is not in this cluster. The server will wait until that storage exists.", description: "New server: warning under the storage class when the cluster has no class with that name; {name} is the class name. The server can still be created" }, { name });
  } else if (read && !defaultStorageClass(choices, templateClass) && !value && choices.data?.defaultSource === "none") {
    warning = intl.formatMessage({ id: "web.components.server.storage_class_field.no_default", defaultMessage: "This cluster has no default storage. The server will wait until you choose one or an administrator sets a default.", description: "New server: warning under the storage class when nothing is chosen and the cluster has no default storage class. The server can still be created" });
  }

  return (
    <ClusterPicker
      label={intl.formatMessage({ id: "web.components.server.storage_class_field.label", defaultMessage: "Storage class", description: "New server: label of the dropdown that chooses which Kubernetes storage class holds the server's data" })}
      value={value}
      onChange={(next) => onChange(next.trim())}
      choices={choices}
      noChoice={{
        label: defaultStorageClassLabel(intl, choices, templateClass),
        hint: intl.formatMessage({ id: "web.components.server.storage_class_field.default_hint", defaultMessage: "Used when you choose nothing", description: "New server: second line of the Default entry in the storage class dropdown" }),
      }}
      hint={intl.formatMessage({ id: "web.components.server.storage_class_field.hint", defaultMessage: "Where the server’s data is kept. You cannot change it after the server is created.", description: "New server: hint under the storage class dropdown" })}
      warning={warning}
      error={invalid && intl.formatMessage({ id: "web.components.server.storage_class_field.invalid", defaultMessage: "Use lowercase letters, digits, dashes and dots.", description: "New server: error under the storage class text box when the typed name is not a valid Kubernetes name" })}
      loadingNote={intl.formatMessage({ id: "web.components.server.storage_class_field.loading", defaultMessage: "Loading storage classes…", description: "New server: note under the storage class dropdown while the list is read from the cluster" })}
      unavailableNote={intl.formatMessage({ id: "web.components.server.storage_class_field.unavailable", defaultMessage: "The list of storage classes is not available. Type a name, or leave it empty for the default.", description: "New server: note under the storage class text box when the list could not be read from the cluster" })}
    />
  );
}
