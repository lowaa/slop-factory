import { useLayoutEffect } from "react";
import { enumCodec, type KeyValueStore } from "@slop-factory/storage";
import { usePersisted } from "@slop-factory/storage/react";

const theme = {
  key: "slop-bot.theme",
  codec: enumCodec(["system", "light", "dark"] as const),
  fallback: "system",
} as const;

export function useAppearance(store: KeyValueStore) {
  const [value, select] = usePersisted(store, theme);
  useLayoutEffect(() => {
    const root = document.documentElement;
    root.dataset.theme = value;
    return () => { delete root.dataset.theme; };
  }, [value]);
  return { value, select };
}
