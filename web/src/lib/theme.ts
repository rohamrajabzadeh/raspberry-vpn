import { useEffect } from "react";
import { create } from "zustand";

export type ThemePref = "light" | "dark" | "system";
const KEY = "resberry-theme";

function read(): ThemePref {
  try {
    const v = localStorage.getItem(KEY);
    if (v === "light" || v === "dark" || v === "system") return v;
  } catch {
    /* storage blocked: fall through to system */
  }
  return "system";
}

const media = () => window.matchMedia("(prefers-color-scheme: dark)");
const isDark = (p: ThemePref) => p === "dark" || (p === "system" && media().matches);

interface ThemeState {
  pref: ThemePref;
  dark: boolean;
  setPref: (p: ThemePref) => void;
  /** Re-evaluate "system" after the OS theme changed. */
  sync: () => void;
}

// One store for the whole app, so the top-bar toggle and the Settings page
// always agree.
const useThemeStore = create<ThemeState>((set, get) => ({
  pref: read(),
  dark: isDark(read()),
  setPref: (pref) => {
    try {
      localStorage.setItem(KEY, pref);
    } catch {
      /* not persisted; still applies for this session */
    }
    const dark = isDark(pref);
    document.documentElement.classList.toggle("dark", dark);
    set({ pref, dark });
  },
  sync: () => {
    const dark = isDark(get().pref);
    document.documentElement.classList.toggle("dark", dark);
    set({ dark });
  },
}));

/** Theme preference with persistence; follows the OS while set to "system". */
export function useTheme() {
  const { pref, dark, setPref, sync } = useThemeStore();
  useEffect(() => {
    const m = media();
    m.addEventListener("change", sync);
    return () => m.removeEventListener("change", sync);
  }, [sync]);
  return { pref, dark, setPref };
}
