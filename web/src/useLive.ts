import { useEffect, useState } from "react";
import { ApiError, api, type Node } from "./api";

/** 订阅节点快照；断线自动重连，会话失效时调用 onExpired。 */
export function useLive(onExpired: () => void) {
  const [nodes, setNodes] = useState<Node[] | null>(null);
  const [connected, setConnected] = useState(true);

  useEffect(() => {
    let stopped = false;
    let socket: WebSocket | undefined;
    let timer: number | undefined;
    let delay = 1000;

    const connect = () => {
      socket = new WebSocket(`${location.origin.replace(/^http/, "ws")}/api/v1/live`);
      socket.onmessage = (event) => {
        delay = 1000;
        setConnected(true);
        setNodes(JSON.parse(event.data).nodes);
      };
      socket.onclose = async () => {
        if (stopped) return;
        setConnected(false);
        // 浏览器不暴露握手的状态码，所以用普通接口判断是否是会话失效。
        try {
          await api.session();
        } catch (e) {
          if (!stopped && e instanceof ApiError && e.status === 401) return onExpired();
        }
        if (stopped) return;
        timer = window.setTimeout(connect, delay);
        delay = Math.min(delay * 2, 15000);
      };
    };
    connect();
    return () => {
      stopped = true;
      clearTimeout(timer);
      socket?.close();
    };
  }, [onExpired]);

  return { nodes, connected };
}
