import { type ComponentType, useEffect, useState } from "react";
import type { PanelContext, Write } from "./shared";

type Props = { context: PanelContext; write: Write };
type Page = { default: ComponentType<Props> };

export function deferredPage(title: string, load: () => Promise<Page>) {
  let loaded: Page | undefined;
  return function DeferredPage(props: Props) {
    const [page, setPage] = useState<Page | undefined | null>(() => loaded);
    useEffect(() => {
      if (page !== undefined) return;
      let active = true;
      load().then(result => {
        loaded = result;
        if (active) setPage(result);
      }, () => {
        if (active) setPage(null);
      });
      return () => { active = false; };
    }, [page]);
    if (page === undefined) return <p className="muted" role="status">正在载入{title}…</p>;
    if (!page) return <div className="button-row ops-page-error" role="alert">
      <span>{title}页面载入失败。</span>
      <button type="button" className="button-link" onClick={event => {
        event.currentTarget.closest<HTMLElement>(".ops-body")?.focus({ preventScroll: true });
        setPage(undefined);
      }}>重新载入页面</button>
    </div>;
    const View = page.default;
    return <View {...props} />;
  };
}
