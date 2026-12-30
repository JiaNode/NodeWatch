import { useSyncExternalStore } from "react";
import { load, store } from "./storage";

export type Theme = "light" | "dark" | "system";

const system = matchMedia("(prefers-color-scheme: dark)");
const listeners = new Set<() => void>();
let theme = load<Theme>("theme", ["system", "light", "dark"]);

function apply() {
  document.documentElement.classList.toggle("dark", theme === "dark" || (theme === "system" && system.matches));
}

/** 在首次渲染前调用，避免先闪出浅色。 */
export function initTheme() {
  apply();
  system.addEventListener("change", apply);
}

export function setTheme(next: Theme) {
  theme = next;
  store("theme", next);
  apply();
  for (const notify of listeners) notify();
}

export function useTheme(): Theme {
  return useSyncExternalStore(
    (notify) => {
      listeners.add(notify);
      return () => listeners.delete(notify);
    },
    () => theme,
  );
}
