import { deferredDialog } from "../../ui/deferredView";

export const OpenTrace = deferredDialog("追踪", () => import("./TraceDialog"), { showPending: false });
