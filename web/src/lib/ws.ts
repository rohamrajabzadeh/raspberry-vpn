import { useEffect, useRef, useState } from "react";
import { api } from "./api";

/**
 * Subscribes to one resberryd WebSocket channel with reconnect and backoff.
 * onMessage receives each frame's `data`. Returns whether the socket is
 * currently open.
 *
 * `staleMs` is for channels that send on a fixed cadence (metrics): if no
 * frame arrives for that long the socket is assumed half-open (the gateway
 * rebooted, the phone slept) and is replaced.
 */
export function useWebSocket<T = unknown>(
  path: string,
  onMessage: (data: T) => void,
  opts: { enabled?: boolean; staleMs?: number } = {},
): { connected: boolean } {
  const { enabled = true, staleMs } = opts;
  const [connected, setConnected] = useState(false);
  const cbRef = useRef(onMessage);
  cbRef.current = onMessage;

  useEffect(() => {
    if (!enabled) return;
    let ws: WebSocket | null = null;
    let closed = false;
    let backoff = 500;
    let retry: number | undefined;
    let watchdog: number | undefined;
    let lastFrame = Date.now();

    const schedule = () => {
      if (closed) return;
      // Jitter so several sockets don't reconnect in lockstep.
      retry = window.setTimeout(connect, backoff + Math.random() * 250);
      backoff = Math.min(backoff * 2, 10_000);
    };

    const connect = () => {
      if (closed) return;
      window.clearTimeout(retry);
      const proto = location.protocol === "https:" ? "wss" : "ws";
      const sock = new WebSocket(`${proto}://${location.host}/api/v1${path}`);
      ws = sock;
      sock.onopen = () => {
        setConnected(true);
        backoff = 500;
        lastFrame = Date.now();
      };
      sock.onmessage = (ev) => {
        lastFrame = Date.now();
        try {
          cbRef.current(JSON.parse(ev.data).data as T);
        } catch {
          /* ignore malformed frames */
        }
      };
      sock.onclose = () => {
        if (ws !== sock) return; // replaced by a newer socket
        setConnected(false);
        if (closed) return;
        // A refused upgrade may mean the session expired. /auth/me answers
        // that: a 401 there sends the app back to the login page.
        api.me().catch(() => {});
        schedule();
      };
      sock.onerror = () => sock.close();
    };

    const reconnectNow = () => {
      if (closed) return;
      backoff = 500;
      const old = ws;
      ws = null;
      old?.close();
      setConnected(false);
      connect();
    };

    const onWake = () => {
      if (document.visibilityState !== "visible") return;
      if (!ws || ws.readyState !== WebSocket.OPEN || (staleMs && Date.now() - lastFrame > staleMs)) reconnectNow();
    };

    connect();
    if (staleMs) {
      watchdog = window.setInterval(() => {
        if (ws?.readyState === WebSocket.OPEN && Date.now() - lastFrame > staleMs) reconnectNow();
      }, Math.max(1000, staleMs / 2));
    }
    document.addEventListener("visibilitychange", onWake);
    window.addEventListener("online", onWake);

    return () => {
      closed = true;
      window.clearTimeout(retry);
      window.clearInterval(watchdog);
      document.removeEventListener("visibilitychange", onWake);
      window.removeEventListener("online", onWake);
      ws?.close();
    };
  }, [path, enabled, staleMs]);

  return { connected };
}
