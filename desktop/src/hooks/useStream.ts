import { useEffect, useRef } from "react";
import { listen } from "@tauri-apps/api/event";

export interface StreamPayload {
  event: string;
  data: unknown;
}

/** 订阅后端事件流：tick 结果、策略事件、sidecar 之外的杂项。 */
export function useStream(onEvent: (payload: StreamPayload) => void) {
  const handler = useRef(onEvent);
  handler.current = onEvent;

  useEffect(() => {
    let dispose: (() => void) | undefined;
    let cancelled = false;

    listen<StreamPayload>("wifipilot://stream", (e) => {
      if (e.payload) handler.current(e.payload);
    }).then((un) => {
      if (cancelled) {
        un();
      } else {
        dispose = un;
      }
    });

    return () => {
      cancelled = true;
      dispose?.();
    };
  }, []);
}
