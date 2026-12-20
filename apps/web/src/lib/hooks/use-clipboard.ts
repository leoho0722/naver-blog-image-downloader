import { useCallback, useEffect, useRef } from "react";

import { isValid } from "../services/url-validator";

/** useClipboard 的設定 */
interface UseClipboardOptions {
  /** 剪貼簿裡出現新的 Naver 部落格網址時呼叫，參數是去掉前後空白的網址 */
  onNaverUrlDetected: (url: string) => void;
  /** 是否要在視窗取得焦點時檢查剪貼簿；預設為 true */
  enabled?: boolean;
}

/**
 * useClipboard——視窗重新取得焦點（例如切回這個分頁）時讀取剪貼簿，裡面是 Naver 部落格網址就通知呼叫端。
 *
 * 同一個網址只通知一次；使用者沒有授權讀取剪貼簿時什麼都不做。
 */
export function useClipboard({
  onNaverUrlDetected,
  enabled = true,
}: UseClipboardOptions) {
  const lastDetectedRef = useRef("");

  const checkClipboard = useCallback(async () => {
    try {
      const text = await navigator.clipboard.readText();
      const trimmed = text.trim();
      if (trimmed && isValid(trimmed) && trimmed !== lastDetectedRef.current) {
        lastDetectedRef.current = trimmed;
        onNaverUrlDetected(trimmed);
      }
    } catch {
      // 使用者未授權剪貼簿權限
    }
  }, [onNaverUrlDetected]);

  useEffect(() => {
    if (!enabled) return;

    const handleFocus = () => {
      checkClipboard();
    };

    window.addEventListener("focus", handleFocus);
    return () => window.removeEventListener("focus", handleFocus);
  }, [enabled, checkClipboard]);
}
