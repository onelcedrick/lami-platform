/**
 * Hook React pour consommer le flux SSE du dashboard admin.
 * Se connecte a /api/v1/analytics/stream via fetch avec bearer auth.
 */

"use client";

import { useEffect } from "react";
import { useLiveStore, type LiveEvent } from "./live-store";
import { useAuthStore } from "./store";

const API_BASE = process.env.NEXT_PUBLIC_API_URL || "http://localhost:8000";

export function useSSE() {
  const pushEvent = useLiveStore((s) => s.pushEvent);
  const setConnected = useLiveStore((s) => s.setConnected);
  const token = useAuthStore((s) => s.accessToken);

  useEffect(() => {
    if (!token) {
      setConnected(false);
      return;
    }

    let cancelled = false;
    let controller: AbortController | null = null;
    let retryTimer: ReturnType<typeof setTimeout> | null = null;
    let retryDelay = 2000;
    const eventTypes = new Set(["order", "visitor", "ticket", "ia", "error", "activity"]);

    const connect = async () => {
      if (cancelled) return;
      try {
        controller = new AbortController();
        const response = await fetch(`${API_BASE}/api/v1/analytics/stream`, {
          headers: { Authorization: `Bearer ${token}` },
          signal: controller.signal,
        });
        if (!response.ok || !response.body) throw new Error("Flux indisponible");
        setConnected(true);
        retryDelay = 2000;
        const reader = response.body.getReader();
        const decoder = new TextDecoder();
        let buffer = "";
        while (!cancelled) {
          const { value, done } = await reader.read();
          if (done) break;
          buffer += decoder.decode(value, { stream: true });
          const frames = buffer.split(/\r?\n\r?\n/);
          buffer = frames.pop() || "";
          for (const frame of frames) {
            const eventName = frame.match(/^event:\s*(.+)$/m)?.[1];
            if (eventName === "connected") {
              setConnected(true);
              continue;
            }
            if (!eventName || !eventTypes.has(eventName)) continue;
            const data = frame
              .split(/\r?\n/)
              .filter((line) => line.startsWith("data:"))
              .map((line) => line.slice(5).trim())
              .join("\n");
            try {
              pushEvent(JSON.parse(data) as LiveEvent);
            } catch {
              // Ignore malformed SSE frames.
            }
          }
        }
        if (!cancelled) throw new Error("Flux termine");
      } catch {
        if (!cancelled) {
          setConnected(false);
          retryTimer = setTimeout(() => void connect(), retryDelay);
          retryDelay = Math.min(retryDelay * 2, 30000);
        }
      }
    };
    void connect();

    return () => {
      cancelled = true;
      if (retryTimer) clearTimeout(retryTimer);
      controller?.abort();
      setConnected(false);
    };
  }, [pushEvent, setConnected, token]);
}
