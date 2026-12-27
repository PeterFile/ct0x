import { useEffect, useState } from "react";
import { errorText, readPages, request, type ApiRequest } from "./client";

type Result<T> = { path: string; revision: number; data?: T; error?: string };
export function useQuery<T>(path: string, revision: number) {
  const [result, setResult] = useState<Result<T>>({ path: "", revision });
  useEffect(() => {
    if (!path) return;
    const controller = new AbortController();
    request<T>(path, { signal: controller.signal }).then(data => {
      if (!controller.signal.aborted) setResult({ path, revision, data });
    }, error => {
      if (!controller.signal.aborted) {
        setResult(previous => ({ path, revision, data: previous.path === path ? previous.data : undefined, error: errorText(error) }));
      }
    });
    return () => controller.abort();
  }, [path, revision]);
  return result.path === path ? result : { data: undefined, error: undefined };
}

export { readPages };

export function useCatalog<T>(path: string, revision: number, load: ApiRequest = request) {
  const [result, setResult] = useState<Result<T[]>>({ path: "", revision });
  useEffect(() => {
    if (!path) return;
    const controller = new AbortController();
    readPages<T>(path, controller.signal, load).then(data => {
      if (!controller.signal.aborted) setResult({ path, revision, data });
    }, error => {
      if (!controller.signal.aborted) setResult(previous => ({ path, revision, data: previous.path === path ? previous.data : undefined, error: errorText(error) }));
    });
    return () => controller.abort();
  }, [path, revision, load]);
  return result.path === path ? result : { revision: undefined, data: undefined, error: undefined };
}
