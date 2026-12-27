import type { ComponentType } from "react";
import { Button } from "../../ui/Button";
import { deferredView } from "../../ui/deferredView";
import type { PanelContext, Write } from "./shared";

type Props = { context: PanelContext; write: Write };
type Page = { default: ComponentType<Props> };

export function deferredPage(title: string, load: () => Promise<Page>) {
  const usePage = deferredView(load);
  return function DeferredPage(props: Props) {
    const { view: page, retry } = usePage();
    if (page === undefined) return <p className="muted" role="status">正在载入{title}…</p>;
    if (!page) return <div className="button-row ops-page-error" role="alert">
      <span>{title}页面载入失败。</span>
      <Button type="button" variant="link" onClick={event => {
        event.currentTarget.closest<HTMLElement>(".ops-body")?.focus({ preventScroll: true });
        retry();
      }}>重新载入页面</Button>
    </div>;
    const View = page.default;
    return <View {...props} />;
  };
}
