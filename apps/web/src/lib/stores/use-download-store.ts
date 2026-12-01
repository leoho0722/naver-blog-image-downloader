import { create } from "zustand";

import { ApiError, type ApiFailureType } from "../api/client";
import { checkPackageStatus, requestPackage } from "../api/photos";

/** 打包流程的階段。 */
export type DownloadPhase =
  /** 閒置：還沒開始打包。 */
  | "idle"
  /** 打包中：已送出打包請求，正在輪詢狀態。 */
  | "packaging"
  /** 完成：打包好了，已取得下載網址。 */
  | "completed"
  /** 失敗：打包失敗、逾時或請求出錯，錯誤內容在 error。 */
  | "error";

/** 沒有後端字串時，打包錯誤要顯示的翻譯鍵（畫面再以目前語系翻譯）。 */
export type DownloadErrorKey =
  /** 網路錯誤。 */
  | "errorNetworkError"
  /** 請求逾時。 */
  | "errorTimeout"
  /** 伺服器暫時無法使用（HTTP 502、503、504 重試後仍失敗）。 */
  | "errorServerUnavailable"
  /** 伺服器錯誤（HTTP 500）。 */
  | "errorServerError"
  /** 打包失敗：狀態為失敗但沒有後端字串，或其他無法歸類的失敗。 */
  | "packagingFailed"
  /** 打包逾時：輪詢次數用完仍沒有完成。 */
  | "packagingTimeout";

/** 打包錯誤：有後端字串就顯示字串，否則依翻譯鍵顯示目前語系的訊息。 */
export interface DownloadError {
  /** 後端回傳的 error 字串（語言由後端決定）；有值時畫面原樣顯示。 */
  message?: string;
  /** 沒有後端字串時要顯示的翻譯鍵；兩者都沒有時畫面退回顯示 packagingFailed。 */
  key?: DownloadErrorKey;
}

/** 打包下載 store 的狀態與動作。 */
interface DownloadState {
  /** 目前打包任務的編號；還沒送出打包請求時為 null。 */
  packageId: string | null;
  /** 目前的打包階段。 */
  downloadPhase: DownloadPhase;
  /** 打包完成後的 ZIP 下載網址；完成前為 null。 */
  downloadUrl: string | null;
  /** 打包失敗時的錯誤內容；沒有錯誤時為 null。 */
  error: DownloadError | null;
  /** 打包進 ZIP 的照片張數。 */
  fileCount: number;

  /** 送出打包請求並輪詢到完成或失敗；indices 是要打包的照片序號，沒給就打包全部。 */
  startPackaging: (jobId: string, indices?: number[]) => Promise<void>;
  /** 清回初始狀態。 */
  reset: () => void;
}

/** 輪詢打包狀態的間隔（毫秒）。 */
const POLL_INTERVAL = 3000;
/** 輪詢次數上限，用完仍沒有完成就視為逾時。 */
const MAX_POLL_ATTEMPTS = 200;

/** 請求失敗類型對應到翻譯鍵的表；其他失敗一律顯示 packagingFailed。 */
const ERROR_KEY_OF_FAILURE: Record<ApiFailureType, DownloadErrorKey> = {
  /** 網路錯誤 → errorNetworkError。 */
  network: "errorNetworkError",
  /** 請求逾時 → errorTimeout。 */
  timeout: "errorTimeout",
  /** 伺服器暫時無法使用 → errorServerUnavailable。 */
  serverUnavailable: "errorServerUnavailable",
  /** 伺服器錯誤 → errorServerError。 */
  serverError: "errorServerError",
  /** 其他失敗 → packagingFailed。 */
  other: "packagingFailed",
};

/**
 * 依後端字串組出打包錯誤：有非空白的字串就帶著字串，沒有就改用指定的翻譯鍵。
 * @param serverMessage 後端回傳的 error 字串，可能不存在。
 * @param key 沒有後端字串時要顯示的翻譯鍵。
 */
function downloadErrorOf(
  serverMessage: string | undefined,
  key: DownloadErrorKey,
): DownloadError {
  return serverMessage !== undefined && serverMessage.trim() !== ""
    ? { message: serverMessage }
    : { key };
}

/**
 * 把請求或輪詢時丟出的例外轉成打包錯誤。
 * - ApiError 有後端字串：顯示字串。
 * - ApiError 沒有後端字串：依失敗類型顯示對應的翻譯。
 * - 不是 ApiError 的未知例外：顯示 packagingFailed，不顯示例外本身的文字（可能是瀏覽器原文）。
 */
function toDownloadError(e: unknown): DownloadError {
  if (!(e instanceof ApiError)) {
    return { key: "packagingFailed" };
  }
  return downloadErrorOf(e.serverMessage, ERROR_KEY_OF_FAILURE[e.failureType]);
}

/** 打包下載 store：送出打包請求、輪詢狀態，並保存結果與錯誤。 */
export const useDownloadStore = create<DownloadState>((set, get) => ({
  packageId: null,
  downloadPhase: "idle",
  downloadUrl: null,
  error: null,
  fileCount: 0,

  startPackaging: async (jobId, indices) => {
    set({
      downloadPhase: "packaging",
      error: null,
      downloadUrl: null,
      packageId: null,
    });

    try {
      const response = await requestPackage(jobId, indices);

      if (response.status === "completed" && response.download_url) {
        set({
          packageId: response.package_id,
          downloadPhase: "completed",
          downloadUrl: response.download_url,
          fileCount: response.file_count ?? 0,
        });
        window.location.href = response.download_url;
        return;
      }

      set({ packageId: response.package_id });

      let attempts = 0;
      while (attempts < MAX_POLL_ATTEMPTS) {
        await new Promise((r) => setTimeout(r, POLL_INTERVAL));
        if (
          get().downloadPhase !== "packaging" ||
          get().packageId !== response.package_id
        )
          return;
        attempts++;

        const status = await checkPackageStatus(response.package_id);

        if (status.status === "completed" && status.download_url) {
          set({
            downloadPhase: "completed",
            downloadUrl: status.download_url,
            fileCount: status.file_count ?? 0,
          });
          window.location.href = status.download_url;
          return;
        }

        if (status.status === "failed") {
          // 狀態為失敗：有後端字串就顯示它，沒有就顯示 packagingFailed
          set({
            downloadPhase: "error",
            error: downloadErrorOf(status.error, "packagingFailed"),
          });
          return;
        }
      }

      set({ downloadPhase: "error", error: { key: "packagingTimeout" } });
    } catch (e) {
      set({ downloadPhase: "error", error: toDownloadError(e) });
    }
  },

  reset: () =>
    set({
      packageId: null,
      downloadPhase: "idle",
      downloadUrl: null,
      error: null,
      fileCount: 0,
    }),
}));
