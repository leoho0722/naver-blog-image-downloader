import { useCallback, useEffect, useRef } from "react";

/** usePolling 的選項 */
interface UsePollingOptions<T> {
  /** 每次輪詢要執行的查詢；停止輪詢時 signal 會被中止 */
  fn: (signal: AbortSignal) => Promise<T>;
  /** 處理一次查詢的結果；回傳 true 代表停止輪詢 */
  onResult: (result: T) => boolean;
  /** 兩次查詢之間等待的毫秒數，預設 3000 */
  interval?: number;
  /** 最多查詢幾次，預設 200 */
  maxAttempts?: number;
  /** 是否進行輪詢；改成 false 時立刻停止，預設 false */
  enabled?: boolean;
  /** 查詢次數用完時呼叫 */
  onMaxAttemptsReached?: () => void;
}

/**
 * 每隔一段時間執行一次查詢，直到 onResult 回傳 true、查詢次數用完或 enabled 改成 false。
 * 查詢失敗時不中斷，等下一輪再試；回傳的 stop 可以手動停止。
 */
export function usePolling<T>({
  fn,
  onResult,
  interval = 3000,
  maxAttempts = 200,
  enabled = false,
  onMaxAttemptsReached,
}: UsePollingOptions<T>) {
  const attemptsRef = useRef(0);
  const timerRef = useRef<ReturnType<typeof setTimeout>>(undefined);
  const abortRef = useRef<AbortController>(undefined);

  const stop = useCallback(() => {
    clearTimeout(timerRef.current);
    abortRef.current?.abort("polling stopped");
    attemptsRef.current = 0;
  }, []);

  useEffect(() => {
    if (!enabled) {
      stop();
      return;
    }

    let cancelled = false;

    const poll = async () => {
      if (cancelled) return;
      if (attemptsRef.current >= maxAttempts) {
        onMaxAttemptsReached?.();
        return;
      }

      attemptsRef.current++;
      abortRef.current = new AbortController();

      try {
        const result = await fn(abortRef.current.signal);
        if (cancelled) return;
        const shouldStop = onResult(result);
        if (shouldStop) return;
      } catch {
        if (cancelled) return;
      }

      timerRef.current = setTimeout(poll, interval);
    };

    poll();

    return () => {
      cancelled = true;
      stop();
    };
  }, [
    enabled,
    fn,
    onResult,
    interval,
    maxAttempts,
    onMaxAttemptsReached,
    stop,
  ]);

  return { stop };
}
