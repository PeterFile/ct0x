import { useSyncExternalStore } from "react";
import { subscribeJournal, unconfirmedWrites, type Write } from "../../api/client";

export function usePendingSetting(matches: (item: Write) => boolean) {
  return useSyncExternalStore(subscribeJournal, () => unconfirmedWrites().some(matches));
}
