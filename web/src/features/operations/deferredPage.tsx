import { t } from "../../i18n/ops";
import type { ComponentType } from "react";
import { AlertBanner } from "../../ui/Alert";
import { Data, type DataSkeleton } from "../../ui/ReadState";
import { deferredView } from "../../ui/deferredView";
import type { PanelContext, Write } from "./shared";

type Props = { context: PanelContext; write: Write };
type Page = { default: ComponentType<Props> };

export function deferredPage(titleKey: Parameters<typeof t>[0], load: () => Promise<Page>, skeleton: DataSkeleton = "rows") {
  const usePage = deferredView(load);
  return function DeferredPage(props: Props) {
    const { view: page, retry } = usePage();
    const title = t(titleKey);
    if (page === undefined) return <Data data={undefined} label={title} skeleton={skeleton} />;
    if (!page) return <AlertBanner variant="danger" title={t("{0}页面载入失败。", title)}
      action={{ label: t("重新载入页面"), onClick: retry }} />;
    const View = page.default;
    return <View {...props} />;
  };
}
