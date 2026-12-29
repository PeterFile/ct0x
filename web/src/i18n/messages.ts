export type Locale = "zh-CN" | "en-US";
let locale: Locale = "zh-CN";

export function getLocale() {
  return locale;
}

export function activateLocale(next: Locale) {
  locale = next;
}

export function byLocale<T>(make: (language: Locale) => T) {
  const values: Partial<Record<Locale, T>> = {};
  return () => values[locale] ??= make(locale);
}

export function translator<Key extends string>(english: Record<Key, string>) {
  return (key: Key, ...args: unknown[]): string => {
    const message = locale === "en-US" ? english[key] : key;
    return args.length ? message.replace(/\{(\d+)\}/g, (_, index) => String(args[index])) : message;
  };
}
