import type { ComponentType } from "react";
import { AlertBanner } from "../../ui/Alert";
import { Data, type DataSkeleton } from "../../ui/ReadState";
import { deferredView } from "../../ui/deferredView";
import type { PanelContext, Write } from "./shared";

type Props = { context: PanelContext; write: Write };
type Page = { default: ComponentType<Props> };

export function deferredPage(title: string, load: () => Promise<Page>, skeleton: DataSkeleton = "rows") {
  const usePage = deferredView(load);
  return function DeferredPage(props: Props) {
    const { view: page, retry } = usePage();
    if (page === undefined) return <Data data={undefined} label={title} skeleton={skeleton} />;
    if (!page) return <AlertBanner variant="danger" title={`${title}页面载入失败。`}
      action={{ label: "重新载入页面", onClick: retry }} />;
    const View = page.default;
    return <View {...props} />;
  };
}
