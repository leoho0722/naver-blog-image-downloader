import { create } from "zustand";

import { ApiError, type ApiFailureType } from "../api/client";
import { checkJobStatus, submitAiPhotoJob, submitJob } from "../api/photos";
import type {
  FetchResult,
  JobStatus,
  JobStatusResponse,
  PhotoEntity,
} from "../api/types";
import { blogId } from "../services/blog-id";
import { isValid, normalize } from "../services/url-validator";

/** 擷取的階段：還沒開始、送出中、等待後端處理、已完成或發生錯誤 */
export type FetchPhase =
  | "idle"
  | "submitting"
  | "processing"
  | "completed"
  | "error";

/** 畫面要顯示的擷取錯誤 */
export interface FetchError {
  /** 錯誤的種類，畫面依它挑選目前語系的訊息 */
  type:
    | "emptyUrl"
    | "invalidUrl"
    | "timeout"
    | "serverUnavailable"
    | "serverError"
    | "networkError"
    | "unknown";
  /** 後端回報的錯誤說明，有時畫面原樣顯示（語言由後端決定）；沒有時顯示 type 對應的翻譯 */
  message?: string;
}

/** 網址輸入與擷取流程的狀態與動作 */
interface BlogInputState {
  /** 使用者輸入的文章網址（還沒整理） */
  blogUrl: string;
  /** 目前的擷取階段 */
  fetchPhase: FetchPhase;
  /** 要顯示的錯誤；沒有錯誤時是 null */
  error: FetchError | null;
  /** 擷取完成的結果；還沒完成時是 null */
  fetchResult: FetchResult | null;
  /** 目前在輪詢的任務編號；還沒送出時是 null */
  jobId: string | null;

  /** 更新輸入的網址，並清掉上一次的錯誤 */
  setUrl: (url: string) => void;
  /**
   * 送出網址開始擷取；參數 useAiPhotoParser 是使用者對「使用 AI 解析」開關的選擇：
   * true 送到 AI 解析路徑，沒帶或 false 走 Python 路徑，沒有其他條件會改變這個選擇
   */
  fetchPhotos: (useAiPhotoParser?: boolean) => Promise<void>;
  /** 回到初始狀態：清掉網址、錯誤、結果與任務編號 */
  reset: () => void;
}

/** 每次查詢任務進度之間等待的毫秒數 */
const POLL_INTERVAL = 3000;
/** 最多查詢幾次任務進度（約 10 分鐘），超過就當成逾時 */
const MAX_POLL_ATTEMPTS = 200;

/** 請求失敗類型對應到畫面錯誤類型的表；畫面再依錯誤類型挑選目前語系的訊息。 */
const ERROR_TYPE_OF_FAILURE: Record<ApiFailureType, FetchError["type"]> = {
  /** 網路錯誤 → 顯示 errorNetworkError。 */
  network: "networkError",
  /** 請求逾時 → 顯示 errorTimeout。 */
  timeout: "timeout",
  /** 伺服器暫時無法使用（502、503、504 重試後仍失敗）→ 顯示 errorServerUnavailable。 */
  serverUnavailable: "serverUnavailable",
  /** 伺服器錯誤（500）→ 顯示 errorServerError。 */
  serverError: "serverError",
  /** 其他失敗（例如非 JSON 的 404）→ 顯示 errorGeneric。 */
  other: "unknown",
};

/**
 * 把送出或輪詢時丟出的例外轉成畫面要顯示的錯誤。
 * - 有後端 error 字串：帶著字串，畫面原樣顯示（語言由後端決定）。
 * - 沒有後端字串：只留錯誤類型、不帶訊息，畫面以目前語系顯示對應的翻譯。
 * - 不是 ApiError 的未知例外：一律當作 unknown，不顯示例外本身的文字（可能是瀏覽器原文）。
 */
function toFetchError(e: unknown): FetchError {
  if (!(e instanceof ApiError)) {
    return { type: "unknown" };
  }
  const type = ERROR_TYPE_OF_FAILURE[e.failureType];
  return e.serverMessage === undefined
    ? { type }
    : { type, message: e.serverMessage };
}

/**
 * 把「狀態為失敗」的任務回應轉成畫面要顯示的錯誤。
 * - result.errors 有內容：把它們串起來當成後端說明，畫面原樣顯示。
 * - result.errors 是空的，但頂層 error 是去除空白後仍有內容的字串：以它當成後端說明。
 * - 兩者都沒有：只留 unknown，不帶訊息，畫面以目前語系顯示一般錯誤。
 */
function toFailedJobError(status: JobStatusResponse): FetchError {
  const errors = status.result?.errors ?? [];
  if (errors.length > 0) {
    return { type: "serverError", message: errors.join(", ") };
  }
  // 後端有時只用頂層 error 字串回報失敗；用 typeof 擋掉非字串，用 trim 擋掉空白字串
  if (typeof status.error === "string" && status.error.trim() !== "") {
    return { type: "serverError", message: status.error };
  }
  return { type: "unknown" };
}

/** 網址輸入與擷取流程的 store：送出網址、輪詢任務進度，完成後把照片整理成 FetchResult */
export const useBlogInputStore = create<BlogInputState>((set, get) => ({
  blogUrl: "",
  fetchPhase: "idle",
  error: null,
  fetchResult: null,
  jobId: null,

  setUrl: (url) => set({ blogUrl: url, error: null }),

  fetchPhotos: async (useAiPhotoParser = false) => {
    const { blogUrl } = get();
    const trimmed = blogUrl.trim();

    if (!trimmed) {
      set({ error: { type: "emptyUrl" }, fetchPhase: "error" });
      return;
    }
    if (!isValid(trimmed)) {
      set({ error: { type: "invalidUrl" }, fetchPhase: "error" });
      return;
    }

    const normalizedUrl = normalize(trimmed);
    set({ fetchPhase: "submitting", error: null, fetchResult: null });

    try {
      const jobId = useAiPhotoParser
        ? await submitAiPhotoJob(normalizedUrl)
        : await submitJob(normalizedUrl);
      set({ jobId, fetchPhase: "processing" });

      let attempts = 0;
      while (attempts < MAX_POLL_ATTEMPTS) {
        await new Promise((r) => setTimeout(r, POLL_INTERVAL));
        if (get().fetchPhase !== "processing" || get().jobId !== jobId) return;
        attempts++;

        const status = await checkJobStatus(jobId);
        if (status.status === ("completed" as JobStatus)) {
          const result = status.result;
          if (!result) break;

          const photos: PhotoEntity[] = result.image_urls.map((url, i) => {
            const match = url.match(/\/([^/?]+)\?/);
            let decoded: string;
            try {
              decoded = match ? decodeURIComponent(match[1]) : `${i + 1}.jpg`;
            } catch {
              // 不合法的 % 編碼，退回原始字串
              decoded = match ? match[1] : `${i + 1}.jpg`;
            }
            const filename = match ? `${i + 1}_${decoded}` : decoded;
            return { id: `${i}`, url, filename };
          });

          const id = await blogId(normalizedUrl);
          set({
            fetchPhase: "completed",
            fetchResult: {
              photos,
              blogId: id,
              blogUrl: normalizedUrl,
              totalImages: result.total_images,
              failureDownloads: result.failure_downloads,
            },
          });
          return;
        }

        if (status.status === ("failed" as JobStatus)) {
          set({ fetchPhase: "error", error: toFailedJobError(status) });
          return;
        }
      }

      set({ fetchPhase: "error", error: { type: "timeout" } });
    } catch (e) {
      set({ fetchPhase: "error", error: toFetchError(e) });
    }
  },

  reset: () =>
    set({
      blogUrl: "",
      fetchPhase: "idle",
      error: null,
      fetchResult: null,
      jobId: null,
    }),
}));
