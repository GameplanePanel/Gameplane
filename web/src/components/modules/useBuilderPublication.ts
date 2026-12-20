import { useEffect, useMemo, useState } from "react";
import { APIError } from "@/lib/api";
import { ModuleBuilder, ModuleSources, type BuilderArchiveRequest } from "@/lib/endpoints";
import { useOptionalIntl } from "@/lib/i18n/format";

// Authors without upgrade rights may not be able to read installations.
// Check the actual bundle against the selected upload source without
// requesting hidden catalog data or sending an installation request.
export function useBuilderPublication(
  required: boolean, cluster: string, source: string, uid: string | undefined,
  { name, moduleYaml, templateYaml, readmeMd }: BuilderArchiveRequest,
) {
  const intl = useOptionalIntl();
  const invalid = intl.formatMessage({ id: "web.components.modules.build_module_dialog.validation_failed", defaultMessage: "Validation failed", description: "Build module dialog: fallback finding message when validation fails without a message" });
  const draft = useMemo(() => required ? {
    cluster, source, uid, files: { name, moduleYaml, templateYaml, readmeMd },
  } : null, [required, cluster, source, uid, name, moduleYaml, templateYaml, readmeMd]);
  const [check, setCheck] = useState<{ draft: typeof draft; allowed: boolean; error?: string }>();
  useEffect(() => {
    if (!draft) return;
    let current = true;
    async function preview(target: NonNullable<typeof draft>) {
      try {
        const archive = await ModuleBuilder.downloadArchive(target.files, target.cluster);
        if (!current) return;
        const result = await ModuleSources.upload(target.source, archive, { dryRun: true }, target.cluster);
        const allowed = result.dryRun === true && result.module?.name === target.files.name;
        if (current) setCheck({ draft: target, allowed, error: allowed ? undefined : invalid });
      } catch (err) {
        if (current) setCheck({ draft: target, allowed: false,
          error: err instanceof APIError ? err.body || err.message : (err as Error).message });
      }
    }
    const timer = setTimeout(() => void preview(draft), 300);
    return () => {
      current = false;
      clearTimeout(timer);
    };
  }, [draft, invalid]);
  return {
    allowed: !required || (check?.draft === draft && check?.allowed === true),
    error: draft && check?.draft === draft ? check.error : undefined,
    refuse: () => setCheck({ draft, allowed: false }),
  };
}
