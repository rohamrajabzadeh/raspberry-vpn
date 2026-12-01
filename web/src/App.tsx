import { Routes, Route, Navigate, useLocation } from "react-router-dom";
import { useAuth } from "@/lib/auth";
import { AppShell } from "@/components/AppShell";
import { ErrorBoundary } from "@/components/Fallbacks";
import { PageLoader } from "@/ui/kit";
import Login from "@/pages/Login";
import Dashboard from "@/pages/Dashboard";
import Servers from "@/pages/Servers";
import Chain from "@/pages/Chain";
import Network from "@/pages/Network";
import DNS from "@/pages/DNS";
import Speedtest from "@/pages/Speedtest";
import Logs from "@/pages/Logs";
import Settings from "@/pages/Settings";

export default function App() {
  const { user, loading } = useAuth();
  const location = useLocation();

  if (loading) return <PageLoader />;

  if (!user) {
    // Remember where the user was heading so login can return there.
    if (location.pathname !== "/login") {
      const from = location.pathname + location.search;
      return <Navigate to="/login" replace state={from === "/" ? undefined : { from }} />;
    }
    return (
      <Routes>
        <Route path="/login" element={<Login />} />
      </Routes>
    );
  }

  if (location.pathname === "/login") {
    const from = (location.state as { from?: string } | null)?.from;
    return <Navigate to={from && from.startsWith("/") ? from : "/"} replace />;
  }

  return (
    <AppShell>
      <ErrorBoundary resetKey={location.pathname}>
        <Routes>
          <Route path="/" element={<Dashboard />} />
          <Route path="/servers" element={<Servers />} />
          <Route path="/chain" element={<Chain />} />
          <Route path="/network" element={<Network />} />
          <Route path="/dns" element={<DNS />} />
          <Route path="/speedtest" element={<Speedtest />} />
          <Route path="/logs" element={<Logs />} />
          <Route path="/settings" element={<Settings />} />
          <Route path="*" element={<Navigate to="/" replace />} />
        </Routes>
      </ErrorBoundary>
    </AppShell>
  );
}
