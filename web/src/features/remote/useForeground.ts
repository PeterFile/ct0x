import { t } from "../../i18n/remote";
import { useEffect, useReducer, useState } from "react";
import { ApiError, errorText } from "../../api/client";

function describe(error: unknown) {
  if (error instanceof ApiError) {
    if (error.status === 401 || error.status === 403) return t("主机拒绝访问，请检查配对状态。");
    if (!error.status || error.status >= 500) return t("连接中断，正在重连");
  }
  return errorText(error);
}

export function useForeground<T>(read: (signal: AbortSignal) => Promise<T>, interval: number | ((value: T) => number), reconnect = false) {
  const [result, setResult] = useState<{ data?: T; error?: string }>({});
  const [revision, refresh] = useReducer(n => n + 1, 0);
  const delay = typeof interval === "number" ? interval : result.data ? interval(result.data) : 0;
  useEffect(() => {
    let active: AbortController | undefined;
    let timer: ReturnType<typeof setTimeout> | undefined;
    function stop() {
      clearTimeout(timer);
      active?.abort();
    }
    async function readVisible() {
      stop();
      if (document.hidden) return;
      const controller = new AbortController();
      active = controller;
      const { signal } = controller;
      let next = delay;
      try {
        const data = await read(signal);
        if (!signal.aborted) setResult({ data });
      } catch (error) {
        if (signal.aborted) return;
        if (reconnect && error instanceof ApiError && (!error.status || error.status >= 500)) {
          next = 3000;
          setResult(previous => ({ data: previous.data, get error() { return describe(error); } }));
        } else setResult({ get error() { return describe(error); } });
      } finally {
        if (!signal.aborted && next) timer = setTimeout(readVisible, next);
      }
    }
    document.addEventListener("visibilitychange", readVisible);
    void readVisible();
    return () => {
      stop();
      document.removeEventListener("visibilitychange", readVisible);
    };
  }, [read, delay, revision, reconnect]);
  return { ...result, refresh };
}
