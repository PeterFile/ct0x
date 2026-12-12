import { useEffect, useState } from "react";
import { errorText, query, request, type ApiRequest } from "./client";
import type { Page } from "./types";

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

export async function readPages<T>(path: string, signal: AbortSignal, load: ApiRequest = request): Promise<T[]> {
  const items: T[] = [];
  let before = "";
  do {
    const page = await load<Page<T>>(query(path, { limit: 100, before }), { signal });
    items.push(...(page.items ?? []));
    if (before === page.next_cursor) break;
    before = page.next_cursor;
  } while (before && !signal.aborted);
  return items;
}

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
