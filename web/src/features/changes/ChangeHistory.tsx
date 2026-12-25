import type { PanelContext } from "../operations/shared";
import { LiveChangesPanel } from "./LiveChangesPanel";

type Props = { context: PanelContext };

export function ProjectChanges({ context }: Props) {
  return <LiveChangesPanel key={context.changesAccessRevision} context={context} />;
}
