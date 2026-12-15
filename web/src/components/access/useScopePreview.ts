import { useEffect, useState } from "react";
import { useMutation } from "@tanstack/react-query";

// Refetches may return new object instances for the same authoring options.
// Retain the reviewed receipt only for the selected role and relevant choices.
export function useScopePreview<T>(authority: string, load: () => Promise<T>) {
  const result = useMutation({ mutationFn: load });
  const [reviewed, setReviewed] = useState<string>();
  if (reviewed && reviewed !== authority) setReviewed(undefined);
  const { data, reset, submittedAt } = result;
  useEffect(() => {
    if (data && authority !== reviewed) reset();
  }, [authority, reviewed, data, reset]);
  // The API expires each receipt after 15 minutes. Use the earlier request
  // time and let the API recheck validity when a sleeping tab resumes.
  useEffect(() => {
    if (!data) return;
    const timer = setTimeout(reset, Math.max(0, submittedAt + 15 * 60_000 - Date.now()));
    return () => clearTimeout(timer);
  }, [data, submittedAt, reset]);
  return {
    ...result,
    data: authority === reviewed ? data : undefined,
    error: authority === reviewed ? result.error : null,
    mutate: () => {
      setReviewed(authority);
      result.mutate();
    },
  };
}
