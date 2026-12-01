import { createContext, useContext, useEffect, useState, type ReactNode } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { api, setUnauthorizedHandler } from "./api";
import { useLive } from "@/store/live";
import { useJobs } from "@/store/jobs";

interface AuthState {
  user: string | null;
  loading: boolean;
  setUser: (u: string | null) => void;
  logout: () => Promise<void>;
}

const Ctx = createContext<AuthState>({
  user: null,
  loading: true,
  setUser: () => {},
  logout: async () => {},
});

export function useAuth() {
  return useContext(Ctx);
}

export function AuthProvider({ children }: { children: ReactNode }) {
  const qc = useQueryClient();
  const [user, setUser] = useState<string | null>(null);
  const [loading, setLoading] = useState(true);

  useEffect(() => {
    // Forget everything fetched under the old session: it holds the WiFi
    // passphrase and server lists, and must not flash under the next login.
    const signedOut = () => {
      setUser(null);
      qc.clear();
      useLive.getState().reset();
      useJobs.getState().reset();
    };
    setUnauthorizedHandler(signedOut);
    api
      .me(true)
      .then((r) => setUser(r.username))
      .catch(() => setUser(null))
      .finally(() => setLoading(false));
    return () => setUnauthorizedHandler(null);
  }, [qc]);

  const logout = async () => {
    try {
      await api.logout();
    } catch {
      // Unreachable gateway: still drop the local session.
    }
    setUser(null);
    qc.clear();
    useLive.getState().reset();
    useJobs.getState().reset();
  };

  return <Ctx.Provider value={{ user, loading, setUser, logout }}>{children}</Ctx.Provider>;
}
