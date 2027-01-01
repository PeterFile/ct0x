import { useCallback, useEffect, useRef, useState } from "react";
import { ApiError, errorText, readPages, request, type ApiRequest } from "./client";

export { readPages };

export function useRefresh<R>(revision: R, read: (revision: R, signal: AbortSignal) => Promise<void>) {
  const refresh = useRef<(revision: R) => void>(undefined);
  useEffect(() => {
    const controller = new AbortController();
    const { signal } = controller;
    let pending: { revision: R } | undefined;
    let busy = false;
    let retry: ReturnType<typeof setTimeout> | undefined;
    let delay = 1000;
    async function load(current: R) {
      clearTimeout(retry);
      if (busy) {
        pending = { revision: current };
        return;
      }
      busy = true;
      try {
        await read(current, signal);
        delay = 1000;
      } catch (error) {
        if (!signal.aborted && error instanceof ApiError && (!error.status || error.status === 429 || error.status >= 500)) {
          retry = setTimeout(() => load(current), delay);
          delay = Math.min(delay * 2, 15_000);
        }
      } finally {
        busy = false;
        if (pending && !signal.aborted) {
          const next = pending;
          pending = undefined;
          void load(next.revision);
        }
      }
    }
    refresh.current = load;
    return () => {
      controller.abort();
      clearTimeout(retry);
    };
  }, [read]);
  useEffect(() => { refresh.current?.(revision); }, [revision, read]);
}

type Result<T> = { path: string; revision: number; data?: T; error?: string };

export function useRead<T>(path: string, revision: number, read: (path: string, signal: AbortSignal) => Promise<T>) {
  const [result, setResult] = useState<Result<T>>({ path: "", revision });
  const load = useCallback(async (current: number, signal: AbortSignal) => {
    if (!path) return;
    try {
      const data = await read(path, signal);
      if (!signal.aborted) setResult({ path, revision: current, data });
    } catch (error) {
      if (!signal.aborted) {
        const status = error && typeof error === "object" && "status" in error ? error.status : undefined;
        setResult(previous => ({
          path, revision: current,
          data: previous.path === path && status !== 401 && status !== 403 ? previous.data : undefined,
          get error() { return errorText(error); },
        }));
      }
      throw error;
    }
  }, [path, read]);
  useRefresh(revision, load);
  return result.path === path ? result : { revision: undefined, data: undefined, error: undefined };
}

function readOne<T>(path: string, signal: AbortSignal) {
  return request<T>(path, { signal });
}

export function useQuery<T>(path: string, revision: number) {
  return useRead(path, revision, readOne<T>);
}

export function useCatalog<T>(path: string, revision: number, load: ApiRequest = request) {
  const read = useCallback((url: string, signal: AbortSignal) => readPages<T>(url, signal, load), [load]);
  return useRead(path, revision, read);
}
