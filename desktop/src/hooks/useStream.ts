import { useEffect, useRef } from "react";
import { listen } from "@tauri-apps/api/event";

export interface StreamPayload {
  event: string;
  data: unknown;
}

/**
 * 订阅后端事件流：tick 结果、策略事件、sidecar 之外的杂项。
 *
 * 注册失败时改为每 30 秒调一次 onPoll（通常是整份快照刷新），
 * 至少保证界面还在更新，而不是安静地停在最后一帧。
 */
export function useStream(onEvent: (payload: StreamPayload) => void, onPoll?: () => void) {
  const handler = useRef(onEvent);
  handler.current = onEvent;
  const pollHandler = useRef(onPoll);
  pollHandler.current = onPoll;

  useEffect(() => {
    let dispose: (() => void) | undefined;
    let cancelled = false;
    let poll: ReturnType<typeof setInterval> | undefined;

    listen<StreamPayload>("wifipilot://stream", (e) => {
      if (e.payload) handler.current(e.payload);
    })
      .then((un) => {
        if (cancelled) {
          un();
        } else {
          dispose = un;
        }
      })
      .catch((err) => {
        console.error("事件流订阅失败，改用 30 秒轮询兜底：", err);
        if (cancelled) return;
        poll = setInterval(() => pollHandler.current?.(), 30_000);
      });

    return () => {
      cancelled = true;
      dispose?.();
      if (poll) clearInterval(poll);
    };
  }, []);
}
