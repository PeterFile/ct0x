import { expect, it, vi } from "vitest";
import * as messages from "./messages";

const catalogs = import.meta.glob("./*.ts");

it("英文词典没有空译文、中文残留或丢失的插值参数", async () => {
  const registered = vi.spyOn(messages, "translator");
  const placeholders = (text: string) => (text.match(/\{\d+\}/g) ?? []).sort();
  try {
    for (const [path, load] of Object.entries(catalogs)) {
      if (!path.endsWith(".test.ts")) await load();
    }
    expect(registered).toHaveBeenCalled();
    const invalid: string[] = [];
    for (const [catalog] of registered.mock.calls) {
      for (const [source, english] of Object.entries(catalog)) {
        if (!english.trim() || /\p{Script=Han}/u.test(english) ||
          placeholders(english).join() !== placeholders(source).join()) {
          invalid.push(source + " → " + english);
        }
      }
    }
    expect(invalid).toEqual([]);
  } finally {
    registered.mockRestore();
  }
});
