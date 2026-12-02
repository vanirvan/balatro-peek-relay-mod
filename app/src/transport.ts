import { isMyGo } from "mygo-runtime";
import {
  PeekBridge,
  events,
  type LiveState,
  type PredictionResult,
  type ServerInfo,
} from "./mygo";

export type ConnectionStatus =
  | "local"
  | "connecting"
  | "live"
  | "reconnecting"
  | "offline";

export interface TransportHandlers {
  onState: (state: LiveState) => void;
  onPrediction: (pred: PredictionResult) => void;
  onStatus?: (status: ConnectionStatus) => void;
}

export const isDesktopApp = isMyGo();

async function fetchJSON<T>(url: string): Promise<T | null> {
  try {
    const res = await fetch(url, { cache: "no-store" });
    if (res.status === 204 || !res.ok) {
      return null;
    }
    return (await res.json()) as T;
  } catch {
    return null;
  }
}

export async function getInitialState(): Promise<LiveState | null> {
  if (isDesktopApp) {
    return PeekBridge.getCurrentState();
  }
  return fetchJSON<LiveState>("/api/state");
}

export async function getInitialPredictions(): Promise<PredictionResult | null> {
  if (isDesktopApp) {
    return null;
  }
  return fetchJSON<PredictionResult>("/api/predictions");
}

export async function getPredictionsForState(
  state: LiveState
): Promise<PredictionResult | null> {
  if (isDesktopApp) {
    const vKeys = (state.vouchers || []).map((v) => v.key);
    const jNames = (state.jokers || []).map((j) => j.name);
    const cNames = (state.consumables || []).map((c) => c.name);
    return PeekBridge.getPredictions(
      state.seed,
      state.ante,
      vKeys,
      jNames,
      cNames,
      state.pool_flags || {},
      state.deck || "Red Deck",
      state.stake || 1
    );
  }
  return fetchJSON<PredictionResult>("/api/predictions");
}

export async function getServerInfo(): Promise<ServerInfo | null> {
  if (isDesktopApp) {
    return PeekBridge.getServerInfo();
  }
  return fetchJSON<ServerInfo>("/api/info");
}

export function subscribe(handlers: TransportHandlers): () => void {
  if (isDesktopApp) {
    handlers.onStatus?.("local");
    const offState = events.stateUpdated.on(handlers.onState);
    const offPred = events.predictionUpdated.on(handlers.onPrediction);
    return () => {
      offState();
      offPred();
    };
  }

  let disposed = false;
  let source: EventSource | null = null;
  let reconnectTimer: number | null = null;

  const setStatus = (status: ConnectionStatus) => {
    if (!disposed) {
      handlers.onStatus?.(status);
    }
  };

  const syncSnapshot = async () => {
    const [state, pred] = await Promise.all([
      fetchJSON<LiveState>("/api/state"),
      fetchJSON<PredictionResult>("/api/predictions"),
    ]);
    if (disposed) return;
    if (state) handlers.onState(state);
    if (pred) handlers.onPrediction(pred);
  };

  const connect = () => {
    if (disposed) return;
    if (reconnectTimer !== null) {
      window.clearTimeout(reconnectTimer);
      reconnectTimer = null;
    }
    if (source) {
      source.close();
      source = null;
    }

    setStatus("connecting");
    const es = new EventSource("/api/events");
    source = es;

    es.onopen = () => {
      setStatus("live");
    };

    es.addEventListener("state", (ev) => {
      setStatus("live");
      try {
        const parsed = JSON.parse((ev as MessageEvent<string>).data) as LiveState;
        handlers.onState(parsed);
      } catch {
        // Ignore malformed SSE payload
      }
    });

    es.addEventListener("prediction", (ev) => {
      setStatus("live");
      try {
        const parsed = JSON.parse(
          (ev as MessageEvent<string>).data
        ) as PredictionResult;
        handlers.onPrediction(parsed);
      } catch {
        // Ignore malformed SSE payload
      }
    });

    es.onerror = () => {
      if (disposed) return;
      if (es.readyState === EventSource.CLOSED) {
        setStatus("offline");
        // Mobile Safari can close EventSource permanently after background sleep; rebuild cleanly.
        reconnectTimer = window.setTimeout(connect, 2000);
      } else {
        setStatus("reconnecting");
      }
    };
  };

  const handleVisibility = () => {
    if (disposed || document.visibilityState !== "visible") return;
    void syncSnapshot();
    if (!source || source.readyState === EventSource.CLOSED) {
      connect();
    }
  };

  document.addEventListener("visibilitychange", handleVisibility);
  connect();

  return () => {
    disposed = true;
    document.removeEventListener("visibilitychange", handleVisibility);
    if (reconnectTimer !== null) {
      window.clearTimeout(reconnectTimer);
    }
    if (source) {
      source.close();
      source = null;
    }
  };
}
