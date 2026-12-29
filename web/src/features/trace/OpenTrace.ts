import { t } from "../../i18n/ui";
import { deferredDialog } from "../../ui/deferredView";

export const OpenTrace = deferredDialog(() => t("追踪"), () => import("./TraceDialog"), { showPending: false });
