import { useEffect, useState } from "react";
import { useMutation } from "@tanstack/react-query";

// Refetches may return new object instances for the same authoring options.
// Retain the reviewed receipt only for the selected role and relevant choices.
export function useScopePreview<T>(authority: string, load: () => Promise<T>) {
  const result = useMutation({ mutationFn: load });
  const [reviewed, setReviewed] = useState<string>();
  if (reviewed && reviewed !== authority) setReviewed(undefined);
  const { data, reset } = result;
  useEffect(() => {
    if (data && authority !== reviewed) reset();
  }, [authority, reviewed, data, reset]);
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
