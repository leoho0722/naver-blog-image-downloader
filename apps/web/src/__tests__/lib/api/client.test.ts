import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import {
  checkJobStatus,
  checkPackageStatus,
  requestPackage,
  submitAiPhotoJob,
  submitJob,
} from "../../../lib/api/photos";
import { apiGet, apiPost, ApiError } from "../../../lib/api/client";
import type { PackageResponse } from "../../../lib/api/types";
import { API_BASE_URL } from "../../../lib/config/api";
import en from "../../../lib/i18n/messages/en.json";
import ja from "../../../lib/i18n/messages/ja.json";
import ko from "../../../lib/i18n/messages/ko.json";
import zhTW from "../../../lib/i18n/messages/zh-TW.json";
import {
  useBlogInputStore,
  type FetchError,
  type FetchPhase,
} from "../../../lib/stores/use-blog-input-store";
import { useDownloadStore } from "../../../lib/stores/use-download-store";

/** 測試用的文章網址（與規格範例相同）。 */
const ARTICLE_URL = "https://blog.naver.com/user/12345";

/** 規格範例中，後端回 HTTP 400 時帶的 error 字串。 */
const REJECTED_URL_MESSAGE = "請貼上單篇 Naver 部落格文章的網址。";

/** 輪詢狀態的間隔（毫秒），獨立於 store 內部的設定。 */
const POLL_INTERVAL_MS = 3000;

/** 輪詢次數上限，獨立於 store 內部的設定。 */
const MAX_POLL_ATTEMPTS = 200;

/** 擷取情境中，送出任務後後端回傳的任務編號。 */
const JOB_ID = "job-001";

/** 規格「Successful fetch with navigation」的照片張數。 */
const PHOTO_COUNT = 10;

/** 路徑段含 URL 編碼字元的照片網址（解碼後是「사진.jpg」）。 */
const ENCODED_PHOTO_URL =
  "https://img.example/%EC%82%AC%EC%A7%84.jpg?type=w3840";

/** 上面那張照片在相簿中的預期檔名：第 1 張，所以前面加「1_」。 */
const DECODED_FILENAME = "1_사진.jpg";

/** 後端對尚未完成的 AI 任務打包時回的 error 字串，用來確認它只存在 serverMessage。 */
const NOT_READY_MESSAGE = "AI 解析尚未完成，請稍後再試";

/** 瀏覽器在網路錯誤時丟出的原文，畫面上不應該出現。 */
const BROWSER_NETWORK_ERROR_TEXT = "Failed to fetch";

/** 取得回應後處理內容時拋出的 TypeError 訊息；用來確認原錯誤被原樣丟出，沒有被換成別的錯誤。 */
const RESPONSE_PROCESSING_ERROR_TEXT = "response body stream failed";

/** 規格「Show the top-level error of a failed job」中，失敗任務以頂層 error 回報的字串。 */
const FAILED_JOB_ERROR = "任務失敗";

/** 失敗任務同時帶有 result.errors 時，其中的說明文字，用來確認 result.errors 優先於頂層 error。 */
const RESULT_ERROR_MESSAGE = "無法讀取文章";

/** 單次請求的等待上限（毫秒），規格是 30 秒，獨立於 client 內部的設定。 */
const REQUEST_TIMEOUT_MS = 30_000;

/** 第一次失敗後、重試前要等待的時間（毫秒），規格是 1 秒，獨立於 client 內部的設定。 */
const FIRST_BACKOFF_MS = 1000;

/** 第二次失敗後、重試前要等待的時間（毫秒），規格是 2 秒，獨立於 client 內部的設定。 */
const SECOND_BACKOFF_MS = 2000;

/** 重送規則的範例中，帶鍵 POST 請求所帶的 Idempotency-Key。 */
const RETRY_TEST_KEY = "00000000-0000-4000-8000-000000000020";

/** 打包情境中，後端回傳的打包編號。 */
const PACKAGE_ID = "pkg-001";

/** 打包情境中，打包完成時的狀態查詢回應。 */
const PACKAGE_COMPLETED: PackageResponse = {
  package_id: PACKAGE_ID,
  status: "completed",
  download_url: "https://download.example/pkg-001.zip",
  file_count: 3,
};

/** 四個語系的翻譯，用來確認每種失敗類型在各語系都有對應的訊息。 */
const LOCALE_MESSAGES: Record<string, Record<string, unknown>> = {
  "zh-TW": zhTW,
  en,
  ja,
  ko,
};

beforeEach(() => {
  vi.stubEnv("VITE_API_BASE_URL", "https://test.example.com");
  vi.stubEnv("VITE_API_STAGE", "stage");
});

afterEach(() => {
  vi.useRealTimers();
  vi.unstubAllEnvs();
  vi.restoreAllMocks();
  useBlogInputStore.getState().reset();
  useDownloadStore.getState().reset();
});

/** 模擬 fetch 一直沒有回應，直到請求被中止（30 秒逾時）才以 AbortError 失敗。 */
function failWhenAborted(init?: RequestInit): Promise<Response> {
  return new Promise((_resolve, reject) => {
    init?.signal?.addEventListener("abort", () => {
      reject(new DOMException("The operation was aborted.", "AbortError"));
    });
  });
}

/** 取出每次 fetch 呼叫所帶的 Idempotency-Key，用來確認重試沿用同一把鍵。 */
function idempotencyKeysOf(
  calls: Parameters<typeof fetch>[],
): (string | null)[] {
  return calls.map(([, init]) =>
    new Headers(init?.headers).get("Idempotency-Key"),
  );
}

/** 一次 fetch 呼叫的摘要，用來斷言每個請求的方法、路由、內容與標頭。 */
interface RequestSummary {
  /** HTTP 方法。 */
  method: string | undefined;
  /** 請求路徑，已去掉基底網址與 stage，例如 /api/photos 或 /api/jobs/job-001。 */
  route: string;
  /** JSON 請求內容；沒有內容（GET）時為 null。 */
  body: Record<string, unknown> | null;
  /** Idempotency-Key 標頭的值；沒帶這個標頭時為 null。 */
  idempotencyKey: string | null;
  /** 請求帶的所有標頭名稱（小寫、排序後）；完全沒有標頭時是空陣列。 */
  headerNames: string[];
}

/** 把每次 fetch 呼叫整理成 RequestSummary。 */
function summarizeRequests(
  calls: Parameters<typeof fetch>[],
): RequestSummary[] {
  return calls.map(([input, init]) => {
    const headers = new Headers(init?.headers);
    const headerNames: string[] = [];
    headers.forEach((_value, name) => headerNames.push(name));
    return {
      method: init?.method,
      route: String(input).slice(API_BASE_URL.length),
      body: init?.body ? JSON.parse(String(init.body)) : null,
      idempotencyKey: headers.get("Idempotency-Key"),
      headerNames: headerNames.sort(),
    };
  });
}

/** 預期的一次提交請求：POST，內容只有文章網址，標頭只有 Content-Type 與指定的 Idempotency-Key。 */
function expectedSubmission(
  route: string,
  blogUrl: string,
  key: string,
): RequestSummary {
  return {
    method: "POST",
    route,
    body: { blog_url: blogUrl },
    idempotencyKey: key,
    headerNames: ["content-type", "idempotency-key"],
  };
}

/** 預期的一次打包請求：POST /api/packages，不帶 Idempotency-Key，標頭只有 Content-Type。 */
function expectedPackageRequest(body: Record<string, unknown>): RequestSummary {
  return {
    method: "POST",
    route: "/api/packages",
    body,
    idempotencyKey: null,
    headerNames: ["content-type"],
  };
}

/** 預期的一次輪詢請求：GET，沒有請求內容，也沒有任何請求標頭。 */
function expectedPoll(route: string): RequestSummary {
  return {
    method: "GET",
    route,
    body: null,
    idempotencyKey: null,
    headerNames: [],
  };
}

/**
 * 模擬「fetch 已經取得回應，但讀取內容時失敗」：
 * 回應的狀態是 200，但 json() 與 text() 都會以指定的錯誤失敗（例如內容串流中途出錯）。
 */
function responseWithBrokenBody(error: Error): Response {
  return {
    ok: true,
    status: 200,
    json: () => Promise.reject(error),
    text: () => Promise.reject(error),
  } as unknown as Response;
}

/** 結果不確定時可以安全重送的請求種類：GET，以及帶 Idempotency-Key 的 POST。 */
interface RetryableRequestCase {
  /** 情況名稱，同時是測試案例名稱的開頭。 */
  label: string;
  /** 送出這種請求；路徑是測試用的假路徑。 */
  send: () => Promise<unknown>;
  /** 這種請求每次嘗試應該帶的 Idempotency-Key；GET 不帶，所以是 null。 */
  expectedKey: string | null;
}

/** 重送規則適用的兩種請求，用來確認規則對它們一視同仁，而且重送沿用同一份標頭。 */
const RETRYABLE_REQUESTS: RetryableRequestCase[] = [
  {
    label: "GET 請求",
    send: () => apiGet("/api/test"),
    expectedKey: null,
  },
  {
    label: "帶 Idempotency-Key 的 POST 請求",
    send: () =>
      apiPost(
        "/api/test",
        {},
        { headers: { "Idempotency-Key": RETRY_TEST_KEY } },
      ),
    expectedKey: RETRY_TEST_KEY,
  },
];

describe("apiPost", () => {
  // spectra-scenario: web-app-foundation / Successful API call with dual-layer JSON
  // spectra-scenario: web-unit-tests / Dual-layer JSON parsing test
  it("parses dual-layer JSON response", async () => {
    vi.spyOn(globalThis, "fetch").mockResolvedValueOnce(
      new Response(
        JSON.stringify({
          statusCode: 200,
          body: JSON.stringify({ job_id: "abc123" }),
        }),
        { status: 200 },
      ),
    );

    const { apiPost: freshPost } = await import("../../../lib/api/client");
    const result = await freshPost<{ job_id: string }>("/api/test", {});
    expect(result.job_id).toBe("abc123");
  });

  it("parses flat JSON response", async () => {
    vi.spyOn(globalThis, "fetch").mockResolvedValueOnce(
      new Response(JSON.stringify({ data: "flat" }), { status: 200 }),
    );

    const result = await apiPost<{ data: string }>("/api/test", {});
    expect(result.data).toBe("flat");
  });

  it("throws ApiError on non-retryable error", async () => {
    vi.spyOn(globalThis, "fetch").mockResolvedValueOnce(
      new Response("Bad Request", { status: 400 }),
    );

    await expect(apiPost("/api/test", {})).rejects.toThrow(ApiError);
  });

  // spectra-scenario: web-blog-input / Display the server's error message / Show a rejected article URL message
  it("400 回應的 error 字串存進 ApiError 的 serverMessage，失敗類型為 other", async () => {
    vi.spyOn(globalThis, "fetch").mockResolvedValueOnce(
      new Response(JSON.stringify({ error: REJECTED_URL_MESSAGE }), {
        status: 400,
      }),
    );

    const failure = await apiPost("/api/test", {}).catch((e: unknown) => e);

    expect(failure).toBeInstanceOf(ApiError);
    expect((failure as ApiError).serverMessage).toBe(REJECTED_URL_MESSAGE);
    expect((failure as ApiError).failureType).toBe("other");
    expect((failure as ApiError).statusCode).toBe(400);
  });

  it("message 只是除錯用的固定說明：不沿用後端的 error 字串，也不含回應原文", async () => {
    vi.spyOn(globalThis, "fetch")
      .mockResolvedValueOnce(
        new Response(JSON.stringify({ error: NOT_READY_MESSAGE }), {
          status: 409,
        }),
      )
      .mockResolvedValueOnce(new Response("Not Found", { status: 404 }));

    const first = await apiPost("/api/test", {}).catch((e: unknown) => e);
    expect((first as ApiError).serverMessage).toBe(NOT_READY_MESSAGE);
    expect((first as ApiError).message).not.toContain(NOT_READY_MESSAGE);
    expect((first as ApiError).message).toContain("409");

    const second = await apiPost("/api/test", {}).catch((e: unknown) => e);
    expect((second as ApiError).serverMessage).toBeUndefined();
    expect((second as ApiError).message).not.toContain("Not Found");
    expect((second as ApiError).message).toContain("404");
  });

  // spectra-scenario: web-blog-input / Display the server's error message
  it("unwraps a Lambda proxy error response to read the error field", async () => {
    vi.spyOn(globalThis, "fetch").mockResolvedValueOnce(
      new Response(
        JSON.stringify({
          statusCode: 400,
          body: JSON.stringify({ error: REJECTED_URL_MESSAGE }),
        }),
        { status: 400 },
      ),
    );

    const failure = await apiPost("/api/test", {}).catch((e: unknown) => e);

    expect(failure).toBeInstanceOf(ApiError);
    expect((failure as ApiError).serverMessage).toBe(REJECTED_URL_MESSAGE);
    expect((failure as ApiError).statusCode).toBe(400);
  });

  // spectra-scenario: web-blog-input / Display the server's error message
  it("shows the server error string in the form state instead of the raw JSON text", async () => {
    vi.spyOn(crypto, "randomUUID").mockReturnValue(
      "00000000-0000-4000-8000-000000000004",
    );
    vi.spyOn(globalThis, "fetch").mockResolvedValueOnce(
      new Response(JSON.stringify({ error: REJECTED_URL_MESSAGE }), {
        status: 400,
      }),
    );

    useBlogInputStore.getState().setUrl("https://blog.naver.com/user/12345");
    await useBlogInputStore.getState().fetchPhotos(true);

    const state = useBlogInputStore.getState();
    expect(state.fetchPhase).toBe("error");
    expect(state.error).toEqual({
      type: "unknown",
      message: REJECTED_URL_MESSAGE,
    });
  });

  it("keeps returning the job state when a 500 response carries a status", async () => {
    vi.spyOn(globalThis, "fetch")
      .mockResolvedValueOnce(
        new Response(
          JSON.stringify({
            job_id: "job-1",
            status: "failed",
            result: { errors: ["解析失敗"] },
          }),
          { status: 500 },
        ),
      )
      .mockResolvedValueOnce(
        new Response(
          JSON.stringify({
            statusCode: 500,
            body: JSON.stringify({
              job_id: "job-2",
              status: "failed",
              error: "任務失敗",
            }),
          }),
          { status: 500 },
        ),
      );

    await expect(apiPost("/api/test", {})).resolves.toEqual({
      job_id: "job-1",
      status: "failed",
      result: { errors: ["解析失敗"] },
    });
    await expect(apiPost("/api/test", {})).resolves.toEqual({
      job_id: "job-2",
      status: "failed",
      error: "任務失敗",
    });
  });

  it("throws the error field of a 500 response that has no status", async () => {
    const fetchSpy = vi
      .spyOn(globalThis, "fetch")
      .mockResolvedValueOnce(
        new Response('{"error":"解析任務失敗，請重新提交文章。"}', {
          status: 500,
        }),
      )
      .mockResolvedValueOnce(
        new Response(
          JSON.stringify({
            statusCode: 500,
            body: JSON.stringify({
              error: "解析任務派送遭拒，請稍後重新提交。",
            }),
          }),
          { status: 500 },
        ),
      );

    const first = await apiPost("/api/test", {}).catch((e: unknown) => e);
    expect(first).toBeInstanceOf(ApiError);
    expect((first as ApiError).serverMessage).toBe(
      "解析任務失敗，請重新提交文章。",
    );
    expect((first as ApiError).failureType).toBe("serverError");
    expect((first as ApiError).statusCode).toBe(500);

    const second = await apiPost("/api/test", {}).catch((e: unknown) => e);
    expect(second).toBeInstanceOf(ApiError);
    expect((second as ApiError).serverMessage).toBe(
      "解析任務派送遭拒，請稍後重新提交。",
    );
    expect((second as ApiError).failureType).toBe("serverError");
    expect((second as ApiError).statusCode).toBe(500);
    // 500 不屬於自動重試的狀態，每次呼叫只送出一次請求
    expect(fetchSpy).toHaveBeenCalledTimes(2);
  });

  it("500 回應不是 JSON 時沒有後端字串，失敗類型為 serverError", async () => {
    vi.spyOn(globalThis, "fetch").mockResolvedValueOnce(
      new Response("Internal Server Error", { status: 500 }),
    );

    const failure = await apiPost("/api/test", {}).catch((e: unknown) => e);

    expect(failure).toBeInstanceOf(ApiError);
    expect((failure as ApiError).serverMessage).toBeUndefined();
    expect((failure as ApiError).failureType).toBe("serverError");
    expect((failure as ApiError).statusCode).toBe(500);
  });

  it("不可重試的錯誤沒有字串型別的 error 時不留後端字串，也不把回應原文當成後端字串", async () => {
    vi.spyOn(globalThis, "fetch")
      .mockResolvedValueOnce(new Response("Bad Request", { status: 400 }))
      .mockResolvedValueOnce(
        new Response('{"error":{"code":1}}', { status: 400 }),
      )
      .mockResolvedValueOnce(new Response("", { status: 404 }));

    const plainText = await apiPost("/api/test", {}).catch((e: unknown) => e);
    expect((plainText as ApiError).serverMessage).toBeUndefined();
    expect((plainText as ApiError).failureType).toBe("other");
    expect((plainText as ApiError).statusCode).toBe(400);

    const nonStringError = await apiPost("/api/test", {}).catch(
      (e: unknown) => e,
    );
    expect((nonStringError as ApiError).serverMessage).toBeUndefined();
    expect((nonStringError as ApiError).failureType).toBe("other");

    const emptyBody = await apiPost("/api/test", {}).catch((e: unknown) => e);
    expect((emptyBody as ApiError).serverMessage).toBeUndefined();
    expect((emptyBody as ApiError).failureType).toBe("other");
    expect((emptyBody as ApiError).statusCode).toBe(404);
  });

  // spectra-scenario: web-app-foundation / Send an unkeyed submission once on 504
  it.each([
    {
      label: "沒有 Idempotency-Key 的 POST 遇到 504",
      status: 504,
      send: (): Promise<unknown> => apiPost("/api/test", {}),
    },
    {
      label: "沒有 Idempotency-Key 的 POST 遇到 503",
      status: 503,
      send: (): Promise<unknown> => apiPost("/api/test", {}),
    },
    {
      label: "沒有 Idempotency-Key 的 POST 遇到 502",
      status: 502,
      send: (): Promise<unknown> => apiPost("/api/test", {}),
    },
    {
      // 帶了標頭但不是 Idempotency-Key：不能因此被當成可重送
      label: "只帶其他標頭的 POST 遇到 504",
      status: 504,
      send: (): Promise<unknown> =>
        apiPost("/api/test", {}, { headers: { "X-Custom": "1" } }),
    },
    {
      label: "打包請求遇到 504",
      status: 504,
      send: (): Promise<unknown> => requestPackage("job-1", [0, 2]),
    },
    {
      label: "打包請求遇到 503",
      status: 503,
      send: (): Promise<unknown> => requestPackage("job-1", [0, 2]),
    },
  ])(
    "$label：只送出一次請求就丟出帶狀態碼的 ApiError",
    async ({ status, send }) => {
      vi.useFakeTimers();
      // 後端回應中的說明，用來確認丟出的錯誤保留了它
      const serverMessage = "服務暫時無法使用";
      const fetchSpy = vi.spyOn(globalThis, "fetch");
      fetchSpy.mockImplementation(() =>
        Promise.resolve(
          new Response(JSON.stringify({ error: serverMessage }), { status }),
        ),
      );

      const failurePromise = send().catch((e: unknown) => e);
      // 推進超過全部退避時間，確認沒有第二次請求
      await vi.advanceTimersByTimeAsync(
        FIRST_BACKOFF_MS + SECOND_BACKOFF_MS + 10_000,
      );
      const failure = await failurePromise;

      expect(failure).toBeInstanceOf(ApiError);
      expect((failure as ApiError).statusCode).toBe(status);
      expect((failure as ApiError).failureType).toBe("serverUnavailable");
      expect((failure as ApiError).serverMessage).toBe(serverMessage);
      expect(fetchSpy).toHaveBeenCalledTimes(1);
    },
  );

  // spectra-scenario: web-app-foundation / Request timeout after 30 seconds
  it("沒有回應滿 30 秒就中止請求並丟出 timeout 的 ApiError，沒有 Idempotency-Key 的 POST 請求不重試", async () => {
    vi.useFakeTimers();
    // 記下每次 fetch 收到的中止訊號，用來確認請求真的被中止
    const signals: (AbortSignal | null | undefined)[] = [];
    const fetchSpy = vi.spyOn(globalThis, "fetch");
    fetchSpy.mockImplementation((_input, init) => {
      signals.push(init?.signal);
      return failWhenAborted(init);
    });

    const failurePromise = apiPost("/api/test", {}).catch((e: unknown) => e);
    // 差 1 秒滿 30 秒時，請求還沒被中止
    await vi.advanceTimersByTimeAsync(REQUEST_TIMEOUT_MS - 1000);
    expect(signals[0]?.aborted).toBe(false);
    // 滿 30 秒時請求被中止
    await vi.advanceTimersByTimeAsync(1000);
    const failure = await failurePromise;

    expect(signals[0]?.aborted).toBe(true);
    expect(failure).toBeInstanceOf(ApiError);
    expect((failure as ApiError).failureType).toBe("timeout");
    // 沒有 Idempotency-Key，所以只送出一次請求
    expect(fetchSpy).toHaveBeenCalledTimes(1);
  });

  // spectra-scenario: web-app-foundation / Record the failure type of a thrown error
  it("404 且內容不是 JSON 時，丟出失敗類型為 other 的 ApiError：狀態碼 404、沒有後端字串", async () => {
    const fetchSpy = vi.spyOn(globalThis, "fetch");
    fetchSpy.mockResolvedValueOnce(
      new Response("<html><body>Not Found</body></html>", { status: 404 }),
    );

    const failure = await apiPost("/api/test", {}).catch((e: unknown) => e);

    expect(failure).toBeInstanceOf(ApiError);
    expect((failure as ApiError).failureType).toBe("other");
    expect((failure as ApiError).statusCode).toBe(404);
    expect((failure as ApiError).serverMessage).toBeUndefined();
    // 404 不是會自動重試的狀態，只送出一次請求
    expect(fetchSpy).toHaveBeenCalledTimes(1);
  });

  // spectra-scenario: web-blog-input / Reuse the request key during an HTTP retry
  it("reuses an AI request key for HTTP retries and creates a new key for a later submission", async () => {
    vi.useFakeTimers();
    const firstKey = "00000000-0000-4000-8000-000000000001";
    const nextKey = "00000000-0000-4000-8000-000000000002";
    vi.spyOn(crypto, "randomUUID")
      .mockReturnValueOnce(firstKey)
      .mockReturnValueOnce(nextKey);
    const fetchSpy = vi
      .spyOn(globalThis, "fetch")
      .mockResolvedValueOnce(new Response("", { status: 504 }))
      .mockResolvedValueOnce(
        new Response(JSON.stringify({ job_id: "ai-job-first" }), {
          status: 200,
        }),
      )
      .mockResolvedValueOnce(
        new Response(JSON.stringify({ job_id: "ai-job-second" }), {
          status: 200,
        }),
      );

    const firstSubmission = submitAiPhotoJob(
      "https://blog.naver.com/user/12345",
    );
    await vi.advanceTimersByTimeAsync(1000);
    await expect(firstSubmission).resolves.toBe("ai-job-first");
    await expect(
      submitAiPhotoJob("https://blog.naver.com/user/12345"),
    ).resolves.toBe("ai-job-second");

    const keys = fetchSpy.mock.calls.map(([, init]) =>
      new Headers(init?.headers).get("Idempotency-Key"),
    );
    expect(keys).toEqual([firstKey, firstKey, nextKey]);
  });

  // spectra-scenario: web-blog-input / Change the extraction route for the next submission
  it("uses each selected extraction route and polls with that response's job ID", async () => {
    vi.useFakeTimers();
    const pythonKey = "00000000-0000-4000-8000-000000000003";
    const aiKey = "00000000-0000-4000-8000-000000000013";
    vi.spyOn(crypto, "randomUUID")
      .mockReturnValueOnce(pythonKey)
      .mockReturnValueOnce(aiKey);
    const fetchSpy = vi
      .spyOn(globalThis, "fetch")
      .mockResolvedValueOnce(
        new Response(JSON.stringify({ job_id: "python-job" }), {
          status: 200,
        }),
      )
      .mockResolvedValueOnce(
        new Response(
          JSON.stringify({
            job_id: "python-job",
            status: "failed",
            result: { errors: ["Python extraction failed"] },
          }),
          { status: 200 },
        ),
      )
      .mockResolvedValueOnce(
        new Response(JSON.stringify({ job_id: "ai-job" }), { status: 200 }),
      )
      .mockResolvedValueOnce(
        new Response(JSON.stringify({ job_id: "ai-job", status: "failed" }), {
          status: 200,
        }),
      );

    const store = useBlogInputStore.getState();
    store.setUrl(ARTICLE_URL);
    const pythonSubmission = store.fetchPhotos(false);
    await vi.advanceTimersByTimeAsync(3000);
    await pythonSubmission;

    const aiSubmission = useBlogInputStore.getState().fetchPhotos(true);
    await vi.advanceTimersByTimeAsync(3000);
    await aiSubmission;

    // 第一次走 Python 路徑、第二次走 AI 路徑，各自以自己回傳的任務編號輪詢
    expect(summarizeRequests(fetchSpy.mock.calls)).toEqual([
      expectedSubmission("/api/photos", ARTICLE_URL, pythonKey),
      expectedPoll("/api/jobs/python-job"),
      expectedSubmission("/api/photos/agent", ARTICLE_URL, aiKey),
      expectedPoll("/api/jobs/ai-job"),
    ]);
    expect(useBlogInputStore.getState().error).toEqual({ type: "unknown" });
  });

  // spectra-scenario: web-blog-input / Use production photo extraction
  // spectra-scenario: web-blog-input / Use production photo extraction / Production submission uses the Python route
  it("sends the Python request shape in production when the AI switch is left off", async () => {
    vi.useFakeTimers();
    // 正式網站和其他建置一樣沒有任何 AI 建置設定；使用者沒開開關，表單就以 fetchPhotos(false) 送出
    const key = "00000000-0000-4000-8000-000000000014";
    vi.spyOn(crypto, "randomUUID").mockReturnValue(key);
    const fetchSpy = vi
      .spyOn(globalThis, "fetch")
      .mockResolvedValueOnce(
        new Response(JSON.stringify({ job_id: "production-job" }), {
          status: 200,
        }),
      )
      .mockResolvedValueOnce(
        new Response(
          JSON.stringify({ job_id: "production-job", status: "failed" }),
          { status: 200 },
        ),
      );

    useBlogInputStore.getState().setUrl(ARTICLE_URL);
    const submission = useBlogInputStore.getState().fetchPhotos(false);
    await vi.advanceTimersByTimeAsync(3000);
    await submission;

    // 提交是 POST /api/photos，內容只有文章網址、沒有 action，並帶這次提交新產生的鍵；
    // 之後用回傳的任務編號，以 GET /api/jobs/{job_id} 查詢狀態，沒有內容也沒有標頭
    expect(summarizeRequests(fetchSpy.mock.calls)).toEqual([
      expectedSubmission("/api/photos", ARTICLE_URL, key),
      expectedPoll("/api/jobs/production-job"),
    ]);
  });

  // spectra-scenario: web-blog-input / Use AI extraction in production
  it("sends the production AI route with a new key and polls the returned job ID through GET /api/jobs/{job_id}", async () => {
    vi.useFakeTimers();
    const key = "00000000-0000-4000-8000-000000000012";
    vi.spyOn(crypto, "randomUUID").mockReturnValue(key);
    const fetchSpy = vi
      .spyOn(globalThis, "fetch")
      .mockResolvedValueOnce(
        new Response(JSON.stringify({ job_id: "production-ai-job" }), {
          status: 200,
        }),
      )
      .mockResolvedValueOnce(
        new Response(
          JSON.stringify({ job_id: "production-ai-job", status: "failed" }),
          { status: 200 },
        ),
      );

    // 使用者開啟開關後送出，表單以 fetchPhotos(true) 呼叫
    useBlogInputStore.getState().setUrl(ARTICLE_URL);
    const submission = useBlogInputStore.getState().fetchPhotos(true);
    await vi.advanceTimersByTimeAsync(3000);
    await submission;

    // 第一個請求送到 AI 路徑，帶這次提交新產生的鍵，內容只有文章網址；
    // 第二個請求用回傳的任務編號，以 GET /api/jobs/{job_id} 查詢，沒有內容也沒有標頭（含 Idempotency-Key）
    expect(summarizeRequests(fetchSpy.mock.calls)).toEqual([
      expectedSubmission("/api/photos/agent", ARTICLE_URL, key),
      expectedPoll("/api/jobs/production-ai-job"),
    ]);
    expect(useBlogInputStore.getState().jobId).toBe("production-ai-job");
  });

  // 沒有指定解析路徑（fetchPhotos 不帶參數）時，store 預設走 Python 路徑；
  // 沒有任何建置設定會把預設改成 AI 路徑，只有使用者開啟開關（fetchPhotos(true)）才會走 AI 路徑
  // spectra-scenario: web-blog-input / Use production photo extraction
  it("uses the Python request shape when fetchPhotos is called without a route choice", async () => {
    vi.useFakeTimers();
    const key = "00000000-0000-4000-8000-000000000015";
    vi.spyOn(crypto, "randomUUID").mockReturnValue(key);
    const fetchSpy = vi
      .spyOn(globalThis, "fetch")
      .mockResolvedValueOnce(
        new Response(JSON.stringify({ job_id: "production-job" }), {
          status: 200,
        }),
      )
      .mockResolvedValueOnce(
        new Response(
          JSON.stringify({ job_id: "production-job", status: "failed" }),
          { status: 200 },
        ),
      );

    useBlogInputStore.getState().setUrl(ARTICLE_URL);
    const submission = useBlogInputStore.getState().fetchPhotos();
    await vi.advanceTimersByTimeAsync(3000);
    await submission;

    expect(summarizeRequests(fetchSpy.mock.calls)).toEqual([
      expectedSubmission("/api/photos", ARTICLE_URL, key),
      expectedPoll("/api/jobs/production-job"),
    ]);
  });

  // spectra-scenario: web-blog-input / Show an error for a server crash
  it("throws a server error for a 500 response that has neither status nor error", async () => {
    vi.spyOn(globalThis, "fetch")
      .mockResolvedValueOnce(
        new Response('{"message":"Internal Server Error"}', { status: 500 }),
      )
      .mockResolvedValueOnce(
        new Response(
          JSON.stringify({
            statusCode: 500,
            body: JSON.stringify({ message: "Internal Server Error" }),
          }),
          { status: 500 },
        ),
      )
      .mockResolvedValueOnce(new Response("{}", { status: 500 }));

    for (let i = 0; i < 3; i++) {
      const failure = await apiPost("/api/test", {}).catch((e: unknown) => e);

      expect(failure).toBeInstanceOf(ApiError);
      expect((failure as ApiError).serverMessage).toBeUndefined();
      expect((failure as ApiError).failureType).toBe("serverError");
      expect((failure as ApiError).statusCode).toBe(500);
    }
  });

  // spectra-scenario: web-blog-input / Show an error for a server crash
  it("shows a server error and never polls a job status after a 500 crash response", async () => {
    vi.useFakeTimers();
    vi.spyOn(crypto, "randomUUID").mockReturnValue(
      "00000000-0000-4000-8000-000000000005",
    );
    const fetchSpy = vi.spyOn(globalThis, "fetch");
    fetchSpy.mockResolvedValueOnce(
      new Response('{"message":"Internal Server Error"}', { status: 500 }),
    );

    useBlogInputStore.getState().setUrl("https://blog.naver.com/user/12345");
    await useBlogInputStore.getState().fetchPhotos(true);
    // 再推進一個輪詢週期，確認之後沒有任何狀態查詢被送出
    await vi.advanceTimersByTimeAsync(3000);

    const state = useBlogInputStore.getState();
    expect(state.fetchPhase).toBe("error");
    // 沒有後端字串，也沒有任務狀態：只留錯誤類型，畫面顯示 errorServerError
    expect(state.error).toStrictEqual({ type: "serverError" });
    expect(state.jobId).toBeNull();
    expect(fetchSpy).toHaveBeenCalledTimes(1);
  });

  // spectra-scenario: web-blog-input / Retry an AI submission after a network error
  it("retries an AI submission with the same key after a network error", async () => {
    vi.useFakeTimers();
    const key = "00000000-0000-4000-8000-000000000006";
    vi.spyOn(crypto, "randomUUID").mockReturnValue(key);
    const fetchSpy = vi
      .spyOn(globalThis, "fetch")
      .mockRejectedValueOnce(new TypeError("Failed to fetch"))
      .mockResolvedValueOnce(
        new Response(JSON.stringify({ job_id: "ai-job" }), { status: 200 }),
      );

    const submission = submitAiPhotoJob("https://blog.naver.com/user/12345");
    await vi.advanceTimersByTimeAsync(1000);

    await expect(submission).resolves.toBe("ai-job");
    expect(fetchSpy).toHaveBeenCalledTimes(2);
    expect(idempotencyKeysOf(fetchSpy.mock.calls)).toEqual([key, key]);
  });

  // spectra-scenario: web-blog-input / Retry an AI submission after a network error
  it("retries an AI submission with the same key after a request timeout", async () => {
    vi.useFakeTimers();
    const key = "00000000-0000-4000-8000-000000000007";
    vi.spyOn(crypto, "randomUUID").mockReturnValue(key);
    const fetchSpy = vi
      .spyOn(globalThis, "fetch")
      .mockImplementationOnce((_input, init) => failWhenAborted(init))
      .mockResolvedValueOnce(
        new Response(JSON.stringify({ job_id: "ai-job" }), { status: 200 }),
      );

    const submission = submitAiPhotoJob("https://blog.naver.com/user/12345");
    // 30 秒逾時，再加第一次重試前的 1 秒退避
    await vi.advanceTimersByTimeAsync(31_000);

    await expect(submission).resolves.toBe("ai-job");
    expect(fetchSpy).toHaveBeenCalledTimes(2);
    expect(idempotencyKeysOf(fetchSpy.mock.calls)).toEqual([key, key]);
  });

  // spectra-scenario: web-blog-input / Retry an AI submission after a network error
  it("每次重試都遇到網路錯誤時，丟出失敗類型為 network 的 ApiError（cause 是原始錯誤），且每次都用同一把鍵", async () => {
    vi.useFakeTimers();
    const key = "00000000-0000-4000-8000-000000000008";
    vi.spyOn(crypto, "randomUUID").mockReturnValue(key);
    const networkError = new TypeError("Failed to fetch");
    const fetchSpy = vi.spyOn(globalThis, "fetch");
    fetchSpy.mockRejectedValue(networkError);

    const failurePromise = submitAiPhotoJob(
      "https://blog.naver.com/user/12345",
    ).catch((e: unknown) => e);
    // 退避 1 秒 + 2 秒，共 3 次請求
    await vi.advanceTimersByTimeAsync(3000);
    const failure = await failurePromise;

    expect(failure).toBeInstanceOf(ApiError);
    expect((failure as ApiError).failureType).toBe("network");
    expect((failure as ApiError).cause).toBe(networkError);
    expect(fetchSpy).toHaveBeenCalledTimes(3);
    expect(idempotencyKeysOf(fetchSpy.mock.calls)).toEqual([key, key, key]);
  });

  // spectra-scenario: web-blog-input / Retry an AI submission after a network error
  it("每次重試都逾時時，丟出失敗類型為 timeout 的 ApiError，且每次都用同一把鍵", async () => {
    vi.useFakeTimers();
    const key = "00000000-0000-4000-8000-000000000009";
    vi.spyOn(crypto, "randomUUID").mockReturnValue(key);
    const fetchSpy = vi.spyOn(globalThis, "fetch");
    fetchSpy.mockImplementation((_input, init) => failWhenAborted(init));

    const failurePromise = submitAiPhotoJob(
      "https://blog.naver.com/user/12345",
    ).catch((e: unknown) => e);
    // 3 次各 30 秒逾時，加上退避 1 秒 + 2 秒
    await vi.advanceTimersByTimeAsync(93_000);
    const failure = await failurePromise;

    expect(failure).toBeInstanceOf(ApiError);
    expect((failure as ApiError).failureType).toBe("timeout");
    expect(fetchSpy).toHaveBeenCalledTimes(3);
    expect(idempotencyKeysOf(fetchSpy.mock.calls)).toEqual([key, key, key]);
  });

  it("does not retry a network error or a timeout when a POST request has no Idempotency-Key", async () => {
    vi.useFakeTimers();
    const networkError = new TypeError("Failed to fetch");
    const fetchSpy = vi
      .spyOn(globalThis, "fetch")
      .mockRejectedValueOnce(networkError)
      .mockImplementationOnce((_input, init) => failWhenAborted(init));

    const networkFailure = await apiPost("/api/test", {}).catch(
      (e: unknown) => e,
    );
    expect(networkFailure).toBeInstanceOf(ApiError);
    expect((networkFailure as ApiError).failureType).toBe("network");
    expect((networkFailure as ApiError).cause).toBe(networkError);

    const timeoutPromise = apiPost("/api/test", {}).catch((e: unknown) => e);
    await vi.advanceTimersByTimeAsync(30_000);
    const timeoutFailure = await timeoutPromise;

    expect(timeoutFailure).toBeInstanceOf(ApiError);
    expect((timeoutFailure as ApiError).failureType).toBe("timeout");
    // 兩次呼叫各只送出一次請求
    expect(fetchSpy).toHaveBeenCalledTimes(2);
  });

  it("POST 請求帶 JSON 內容與 Content-Type，沒有 Idempotency-Key 時不自己加上鍵", async () => {
    const fetchSpy = vi.spyOn(globalThis, "fetch");
    fetchSpy.mockResolvedValueOnce(
      new Response(JSON.stringify({ ok: true }), { status: 200 }),
    );

    await apiPost("/api/test", { blog_url: ARTICLE_URL });

    const [input, init] = fetchSpy.mock.calls[0];
    expect(new URL(String(input)).pathname.endsWith("/api/test")).toBe(true);
    expect(init?.method).toBe("POST");
    expect(JSON.parse(String(init?.body))).toEqual({ blog_url: ARTICLE_URL });
    const headers = new Headers(init?.headers);
    expect(headers.get("Content-Type")).toBe("application/json");
    expect(headers.has("Idempotency-Key")).toBe(false);
  });

  it("只帶其他標頭、沒有 Idempotency-Key 的 POST 請求遇到網路錯誤或逾時時不重試，標頭照常送出", async () => {
    vi.useFakeTimers();
    const fetchSpy = vi
      .spyOn(globalThis, "fetch")
      .mockRejectedValueOnce(new TypeError("Failed to fetch"))
      .mockImplementationOnce((_input, init) => failWhenAborted(init));
    // 呼叫端帶的其他標頭；它不是 Idempotency-Key，不能讓請求被當成可重送
    const options = { headers: { "X-Custom": "1" } };

    const networkFailure = await apiPost("/api/test", {}, options).catch(
      (e: unknown) => e,
    );
    expect(networkFailure).toBeInstanceOf(ApiError);
    expect((networkFailure as ApiError).failureType).toBe("network");

    const timeoutPromise = apiPost("/api/test", {}, options).catch(
      (e: unknown) => e,
    );
    await vi.advanceTimersByTimeAsync(REQUEST_TIMEOUT_MS);
    const timeoutFailure = await timeoutPromise;

    expect(timeoutFailure).toBeInstanceOf(ApiError);
    expect((timeoutFailure as ApiError).failureType).toBe("timeout");
    // 兩次呼叫各只送出一次請求，而且都帶著呼叫端給的標頭
    expect(fetchSpy).toHaveBeenCalledTimes(2);
    for (const [, init] of fetchSpy.mock.calls) {
      expect(new Headers(init?.headers).get("X-Custom")).toBe("1");
    }
  });

  // spectra-scenario: web-photo-gallery / Show a failed read on the blog input / Display the failed task error
  // spectra-scenario: web-blog-input / Fetch failure from server
  // spectra-scenario: web-blog-input / Show the errors of a failed job returned with HTTP 500
  it.each([
    { label: "Python", useAi: false },
    { label: "AI", useAi: true },
  ])(
    "displays the failed task error carried by an HTTP 500 status response of a $label job",
    async ({ useAi }) => {
      vi.useFakeTimers();
      vi.spyOn(crypto, "randomUUID").mockReturnValue(
        "00000000-0000-4000-8000-000000000010",
      );
      const fetchSpy = vi
        .spyOn(globalThis, "fetch")
        .mockResolvedValueOnce(
          new Response(JSON.stringify({ job_id: "j1" }), { status: 200 }),
        )
        .mockResolvedValueOnce(
          new Response(
            JSON.stringify({
              job_id: "j1",
              status: "failed",
              result: { errors: ["照片擷取逾時，請重新提交文章。"] },
            }),
            { status: 500 },
          ),
        );

      useBlogInputStore.getState().setUrl(ARTICLE_URL);
      const submission = useBlogInputStore.getState().fetchPhotos(useAi);
      await vi.advanceTimersByTimeAsync(3000);
      await submission;

      const state = useBlogInputStore.getState();
      expect(state.fetchPhase).toBe("error");
      expect(state.error).toEqual({
        type: "serverError",
        message: "照片擷取逾時，請重新提交文章。",
      });
      // 輪詢是 GET /api/jobs/j1，只送出一次：回 HTTP 500 帶 failed 狀態時輪詢就停止
      const requests = summarizeRequests(fetchSpy.mock.calls);
      expect(requests).toHaveLength(2);
      expect(requests[1]).toEqual(expectedPoll("/api/jobs/j1"));
    },
  );
});

describe("apiGet", () => {
  // spectra-scenario: web-app-foundation / Send a status query as a simple GET request
  it("送出 GET 請求：沒有請求內容，也不帶 Content-Type、Idempotency-Key 等任何請求標頭，也不設定 cache", async () => {
    const fetchSpy = vi.spyOn(globalThis, "fetch");
    fetchSpy.mockResolvedValueOnce(
      new Response(JSON.stringify({ job_id: "abc" }), { status: 200 }),
    );

    await apiGet("/api/jobs/abc");

    expect(fetchSpy).toHaveBeenCalledTimes(1);
    const [input, init] = fetchSpy.mock.calls[0];
    const path = new URL(String(input)).pathname;
    expect(path.endsWith("/api/jobs/abc")).toBe(true);
    expect(init?.method).toBe("GET");
    expect(init?.body).toBeUndefined();
    const headers = new Headers(init?.headers);
    expect(headers.has("Content-Type")).toBe(false);
    expect(headers.has("Idempotency-Key")).toBe(false);
    // 完全沒有請求標頭，瀏覽器才會把它當成不需要預檢的簡單請求
    const sentHeaderNames: string[] = [];
    headers.forEach((_value, name) => sentHeaderNames.push(name));
    expect(sentHeaderNames).toEqual([]);
    // 傳給 fetch 的設定只有方法與中止訊號，沒有 headers、body、cache 這些欄位
    expect(Object.keys(init ?? {}).sort()).toEqual(["method", "signal"]);
  });

  // spectra-scenario: web-app-foundation / Successful API call with dual-layer JSON
  it("GET 請求會解開 Lambda proxy 的雙層 JSON，也接受沒有外層的 JSON", async () => {
    vi.spyOn(globalThis, "fetch")
      .mockResolvedValueOnce(
        new Response(
          JSON.stringify({
            statusCode: 200,
            body: JSON.stringify({ job_id: "abc" }),
          }),
          { status: 200 },
        ),
      )
      .mockResolvedValueOnce(
        new Response(JSON.stringify({ job_id: "flat" }), { status: 200 }),
      );

    await expect(apiGet("/api/jobs/abc")).resolves.toEqual({ job_id: "abc" });
    await expect(apiGet("/api/jobs/flat")).resolves.toEqual({ job_id: "flat" });
  });

  // spectra-scenario: web-app-foundation / Return a failed status carried by HTTP 500 from a GET request
  it("GET 請求收到 HTTP 500 且內容帶 status 時，回傳該內容而不是丟錯，也不重送", async () => {
    const fetchSpy = vi
      .spyOn(globalThis, "fetch")
      .mockResolvedValueOnce(
        new Response(
          JSON.stringify({
            package_id: "p1",
            status: "failed",
            error: "打包失敗",
          }),
          { status: 500 },
        ),
      )
      .mockResolvedValueOnce(
        new Response(
          JSON.stringify({
            statusCode: 500,
            body: JSON.stringify({
              job_id: "j1",
              status: "failed",
              result: { errors: ["解析失敗"] },
            }),
          }),
          { status: 500 },
        ),
      );

    await expect(apiGet("/api/packages/p1")).resolves.toEqual({
      package_id: "p1",
      status: "failed",
      error: "打包失敗",
    });
    await expect(apiGet("/api/jobs/j1")).resolves.toEqual({
      job_id: "j1",
      status: "failed",
      result: { errors: ["解析失敗"] },
    });
    // 500 不屬於自動重送的狀態，每次呼叫只送出一次請求
    expect(fetchSpy).toHaveBeenCalledTimes(2);
  });

  it.each([
    {
      name: "內容沒有 status",
      body: '{"message":"Internal Server Error"}',
      serverMessage: undefined,
    },
    {
      name: "內容只有 error 字串",
      body: '{"error":"後端發生錯誤"}',
      serverMessage: "後端發生錯誤",
    },
    {
      name: "status 不是字串",
      body: '{"status":500}',
      serverMessage: undefined,
    },
    {
      name: "內容不是 JSON",
      body: "Internal Server Error",
      serverMessage: undefined,
    },
  ])(
    "GET 請求收到 HTTP 500 且$name時，丟出失敗類型為 serverError 的 ApiError，只送出一次請求",
    async ({ body, serverMessage }) => {
      const fetchSpy = vi.spyOn(globalThis, "fetch");
      fetchSpy.mockResolvedValueOnce(new Response(body, { status: 500 }));

      const failure = await apiGet("/api/jobs/abc").catch((e: unknown) => e);

      expect(failure).toBeInstanceOf(ApiError);
      expect((failure as ApiError).failureType).toBe("serverError");
      expect((failure as ApiError).statusCode).toBe(500);
      expect((failure as ApiError).serverMessage).toBe(serverMessage);
      expect(fetchSpy).toHaveBeenCalledTimes(1);
    },
  );

  // spectra-scenario: web-app-foundation / Record the failure type of a thrown error
  it.each([
    {
      name: "帶 error 字串",
      body: JSON.stringify({ error: "找不到這個任務" }),
      serverMessage: "找不到這個任務",
    },
    {
      name: "內容不是 JSON",
      body: "<html><body>Not Found</body></html>",
      serverMessage: undefined,
    },
  ])(
    "GET 請求收到 404 且$name時，丟出失敗類型為 other 的 ApiError，帶狀態碼 404，只送出一次請求",
    async ({ body, serverMessage }) => {
      const fetchSpy = vi.spyOn(globalThis, "fetch");
      fetchSpy.mockResolvedValueOnce(new Response(body, { status: 404 }));

      const failure = await apiGet("/api/jobs/abc").catch((e: unknown) => e);

      expect(failure).toBeInstanceOf(ApiError);
      expect((failure as ApiError).failureType).toBe("other");
      expect((failure as ApiError).statusCode).toBe(404);
      expect((failure as ApiError).serverMessage).toBe(serverMessage);
      // 404 不是會自動重送的狀態
      expect(fetchSpy).toHaveBeenCalledTimes(1);
    },
  );
});

describe("可安全重送的請求（GET 與帶 Idempotency-Key 的 POST）", () => {
  // spectra-scenario: web-app-foundation / Retry on 503 with exponential backoff
  // spectra-scenario: web-unit-tests / API client retry test
  it.each(RETRYABLE_REQUESTS)(
    "$label遇到 503 連續失敗兩次後，分別等 1 秒與 2 秒再重試，第三次成功就回傳結果",
    async ({ send, expectedKey }) => {
      vi.useFakeTimers();
      const startedAt = Date.now();
      // 每次 fetch 被呼叫時，距離起點經過的毫秒數
      const callTimes: number[] = [];
      // 三次請求依序收到的回應：兩次 503，第三次成功
      const responses = [
        new Response("", { status: 503 }),
        new Response("", { status: 503 }),
        new Response(JSON.stringify({ ok: true }), { status: 200 }),
      ];
      const fetchSpy = vi.spyOn(globalThis, "fetch");
      fetchSpy.mockImplementation(() => {
        callTimes.push(Date.now() - startedAt);
        return Promise.resolve(responses[callTimes.length - 1]);
      });

      const resultPromise = send();
      await vi.advanceTimersByTimeAsync(FIRST_BACKOFF_MS + SECOND_BACKOFF_MS);

      await expect(resultPromise).resolves.toEqual({ ok: true });
      expect(fetchSpy).toHaveBeenCalledTimes(3);
      // 第 2 次請求在第 1 秒，第 3 次請求再等 2 秒，也就是第 3 秒
      expect(callTimes).toEqual([
        0,
        FIRST_BACKOFF_MS,
        FIRST_BACKOFF_MS + SECOND_BACKOFF_MS,
      ]);
      // 每次重試都沿用同一份標頭：GET 一直沒有鍵，POST 一直是同一把鍵
      const keys = idempotencyKeysOf(fetchSpy.mock.calls);
      expect(keys).toEqual([expectedKey, expectedKey, expectedKey]);
    },
  );

  it.each(RETRYABLE_REQUESTS)(
    "$label遇到帶 error 訊息的 503 仍會重試，用完次數後保留該訊息",
    async ({ send }) => {
      vi.useFakeTimers();
      const fetchSpy = vi.spyOn(globalThis, "fetch");
      fetchSpy.mockImplementation(() =>
        Promise.resolve(
          new Response('{"error":"服務暫時無法使用，請稍後再試。"}', {
            status: 503,
          }),
        ),
      );

      const failurePromise = send().catch((e: unknown) => e);
      await vi.advanceTimersByTimeAsync(3000);
      const failure = await failurePromise;

      expect(fetchSpy).toHaveBeenCalledTimes(3);
      expect(failure).toBeInstanceOf(ApiError);
      expect((failure as ApiError).serverMessage).toBe(
        "服務暫時無法使用，請稍後再試。",
      );
      expect((failure as ApiError).failureType).toBe("serverUnavailable");
      expect((failure as ApiError).statusCode).toBe(503);
    },
  );

  // spectra-scenario: web-app-foundation / Exhaust retries on persistent 502
  it.each(RETRYABLE_REQUESTS)(
    "$label遇到 502 連續失敗三次後丟出 ApiError，不會再送第四次請求",
    async ({ send, expectedKey }) => {
      vi.useFakeTimers();
      const fetchSpy = vi.spyOn(globalThis, "fetch");
      fetchSpy.mockImplementation(() =>
        Promise.resolve(new Response("", { status: 502 })),
      );

      const failurePromise = send().catch((e: unknown) => e);
      // 退避 1 秒 + 2 秒，共 3 次請求
      await vi.advanceTimersByTimeAsync(FIRST_BACKOFF_MS + SECOND_BACKOFF_MS);
      // 再多推進一段時間，確認第三次失敗後沒有第四次請求
      await vi.advanceTimersByTimeAsync(10_000);
      const failure = await failurePromise;

      expect(failure).toBeInstanceOf(ApiError);
      expect((failure as ApiError).statusCode).toBe(502);
      expect((failure as ApiError).failureType).toBe("serverUnavailable");
      expect(fetchSpy).toHaveBeenCalledTimes(3);
      const keys = idempotencyKeysOf(fetchSpy.mock.calls);
      expect(keys).toEqual([expectedKey, expectedKey, expectedKey]);
    },
  );

  it.each(RETRYABLE_REQUESTS)(
    "$label每次都遇到網路錯誤時，用完 3 次嘗試後丟出失敗類型為 network 的 ApiError（cause 是原始錯誤）",
    async ({ send }) => {
      vi.useFakeTimers();
      const networkError = new TypeError(BROWSER_NETWORK_ERROR_TEXT);
      const fetchSpy = vi.spyOn(globalThis, "fetch");
      fetchSpy.mockRejectedValue(networkError);

      const failurePromise = send().catch((e: unknown) => e);
      // 退避 1 秒 + 2 秒，共 3 次請求
      await vi.advanceTimersByTimeAsync(FIRST_BACKOFF_MS + SECOND_BACKOFF_MS);
      // 再多推進一段時間，確認第三次失敗後沒有第四次請求
      await vi.advanceTimersByTimeAsync(10_000);
      const failure = await failurePromise;

      expect(failure).toBeInstanceOf(ApiError);
      expect((failure as ApiError).failureType).toBe("network");
      expect((failure as ApiError).cause).toBe(networkError);
      expect(fetchSpy).toHaveBeenCalledTimes(3);
    },
  );

  it.each(RETRYABLE_REQUESTS)(
    "$label每次都逾時時，用完 3 次嘗試後丟出失敗類型為 timeout 的 ApiError",
    async ({ send }) => {
      vi.useFakeTimers();
      const fetchSpy = vi.spyOn(globalThis, "fetch");
      fetchSpy.mockImplementation((_input, init) => failWhenAborted(init));

      const failurePromise = send().catch((e: unknown) => e);
      // 3 次各 30 秒逾時，加上退避 1 秒 + 2 秒
      await vi.advanceTimersByTimeAsync(
        3 * REQUEST_TIMEOUT_MS + FIRST_BACKOFF_MS + SECOND_BACKOFF_MS,
      );
      const failure = await failurePromise;

      expect(failure).toBeInstanceOf(ApiError);
      expect((failure as ApiError).failureType).toBe("timeout");
      expect(fetchSpy).toHaveBeenCalledTimes(3);
    },
  );
});

/** 「失敗類型對應畫面訊息」範例表中的一種情況。 */
interface FailureCase {
  /** 情況名稱，同時是測試案例名稱。 */
  name: string;
  /** 模擬 fetch 的回應；init 帶有逾時用的中止訊號。 */
  respond: (init?: RequestInit) => Promise<Response>;
  /** 要推進的假時間（毫秒），要涵蓋逾時等待與重試前的退避。 */
  advanceMs: number;
  /** 預期這次提交共送出幾次請求：提交帶 Idempotency-Key，結果不確定時最多送 3 次，其他失敗只送 1 次。 */
  requestCount: number;
  /** 預期 store 保存的錯誤。 */
  expectedError: FetchError;
  /** 沒有後端字串時，畫面使用的翻譯鍵；有後端字串時不需要。 */
  translationKey?: string;
}

/** 範例表的六種情況（規格「Failure type to displayed message」）。 */
const FAILURE_CASES: FailureCase[] = [
  {
    name: "網路錯誤：顯示 errorNetworkError，不帶瀏覽器原文",
    respond: () => Promise.reject(new TypeError(BROWSER_NETWORK_ERROR_TEXT)),
    // 提交帶 Idempotency-Key，網路錯誤時以同一把鍵重送：退避 1 秒 + 2 秒，共 3 次請求
    advanceMs: 3000,
    requestCount: 3,
    expectedError: { type: "networkError" },
    translationKey: "errorNetworkError",
  },
  {
    name: "請求逾時：顯示 errorTimeout",
    respond: (init) => failWhenAborted(init),
    // 提交帶 Idempotency-Key，逾時後以同一把鍵重送：3 次各 30 秒逾時，加上退避 1 秒 + 2 秒
    advanceMs: 93_000,
    requestCount: 3,
    expectedError: { type: "timeout" },
    translationKey: "errorTimeout",
  },
  {
    name: "HTTP 503 且沒有 error 字串：顯示 errorServerUnavailable",
    respond: () => Promise.resolve(new Response("", { status: 503 })),
    // 提交帶 Idempotency-Key，遇到 503 以同一把鍵重送：退避 1 秒 + 2 秒，共 3 次請求
    advanceMs: 3000,
    requestCount: 3,
    expectedError: { type: "serverUnavailable" },
    translationKey: "errorServerUnavailable",
  },
  {
    name: "HTTP 500 沒有任務狀態也沒有 error 字串：顯示 errorServerError",
    respond: () =>
      Promise.resolve(
        new Response('{"message":"Internal Server Error"}', { status: 500 }),
      ),
    // HTTP 500 不屬於自動重送的狀態，只送一次，不需要等待退避
    advanceMs: 0,
    requestCount: 1,
    expectedError: { type: "serverError" },
    translationKey: "errorServerError",
  },
  {
    name: "HTTP 404 且內容不是 JSON：顯示 errorGeneric，不顯示回應原文",
    respond: () => Promise.resolve(new Response("Not Found", { status: 404 })),
    advanceMs: 0,
    requestCount: 1,
    expectedError: { type: "unknown" },
    translationKey: "errorGeneric",
  },
  {
    name: "HTTP 400 帶 error 字串：顯示後端字串",
    respond: () =>
      Promise.resolve(
        new Response(JSON.stringify({ error: REJECTED_URL_MESSAGE }), {
          status: 400,
        }),
      ),
    advanceMs: 0,
    requestCount: 1,
    expectedError: { type: "unknown", message: REJECTED_URL_MESSAGE },
  },
];

describe("失敗訊息套用多語系", () => {
  // spectra-scenario: web-blog-input / Show a localized network error
  it("網路錯誤時 store 只留 networkError、不帶瀏覽器原文，畫面才能顯示目前語系的 errorNetworkError", async () => {
    vi.useFakeTimers();
    vi.spyOn(globalThis, "fetch").mockRejectedValue(
      new TypeError(BROWSER_NETWORK_ERROR_TEXT),
    );

    useBlogInputStore.getState().setUrl(ARTICLE_URL);
    const submission = useBlogInputStore.getState().fetchPhotos(false);
    // 提交帶 Idempotency-Key，網路錯誤時會重送：退避 1 秒 + 2 秒後才丟出錯誤
    await vi.advanceTimersByTimeAsync(FIRST_BACKOFF_MS + SECOND_BACKOFF_MS);
    await submission;

    const state = useBlogInputStore.getState();
    expect(state.fetchPhase).toBe("error");
    // toStrictEqual：連「message 為 undefined」的欄位也不能有
    expect(state.error).toStrictEqual({ type: "networkError" });
    expect(JSON.stringify(state.error)).not.toContain(
      BROWSER_NETWORK_ERROR_TEXT,
    );
    // 英文語系有對應的翻譯，且不是瀏覽器原文
    expect(typeof en.errorNetworkError).toBe("string");
    expect(en.errorNetworkError).not.toContain(BROWSER_NETWORK_ERROR_TEXT);
  });

  // spectra-scenario: web-blog-input / Show a localized network error / Failure type to displayed message
  // spectra-scenario: web-blog-input / Display the server's error message / Show a rejected article URL message
  it.each(FAILURE_CASES)(
    "$name",
    async ({
      respond,
      advanceMs,
      requestCount,
      expectedError,
      translationKey,
    }) => {
      vi.useFakeTimers();
      const fetchSpy = vi.spyOn(globalThis, "fetch");
      fetchSpy.mockImplementation((_input, init) => respond(init));

      useBlogInputStore.getState().setUrl(ARTICLE_URL);
      const submission = useBlogInputStore.getState().fetchPhotos(false);
      await vi.advanceTimersByTimeAsync(advanceMs);
      await submission;

      const state = useBlogInputStore.getState();
      expect(state.fetchPhase).toBe("error");
      expect(state.error).toStrictEqual(expectedError);
      // 提交帶鍵，所以網路錯誤、逾時與 503 會重送到用完 3 次；其他失敗只送一次
      expect(fetchSpy).toHaveBeenCalledTimes(requestCount);
      // 沒有後端字串時畫面用翻譯鍵顯示：四個語系都必須有這個鍵的訊息
      if (translationKey) {
        for (const messages of Object.values(LOCALE_MESSAGES)) {
          expect(typeof messages[translationKey]).toBe("string");
          expect(messages[translationKey]).not.toBe("");
        }
      }
    },
  );

  it("不是 ApiError 的未知例外只留 unknown，不帶例外本身的文字", async () => {
    // 回應是 200 但內容不是合法 JSON：response.json() 會丟出 SyntaxError，不是 ApiError
    vi.spyOn(globalThis, "fetch").mockResolvedValueOnce(
      new Response("not json", { status: 200 }),
    );

    useBlogInputStore.getState().setUrl(ARTICLE_URL);
    await useBlogInputStore.getState().fetchPhotos(false);

    const state = useBlogInputStore.getState();
    expect(state.fetchPhase).toBe("error");
    expect(state.error).toStrictEqual({ type: "unknown" });
  });
});

/** 模擬任務送出成功，回傳指定的任務編號。 */
function submitResponse(jobId: string): Response {
  return new Response(JSON.stringify({ job_id: jobId }), { status: 200 });
}

/** 模擬狀態查詢回「處理中」。 */
function processingResponse(jobId: string): Response {
  const body = { job_id: jobId, status: "processing" };
  return new Response(JSON.stringify(body), { status: 200 });
}

/** 模擬狀態查詢回「已完成」，結果帶指定的照片網址。 */
function completedResponse(jobId: string, imageUrls: string[]): Response {
  return new Response(
    JSON.stringify({
      job_id: jobId,
      status: "completed",
      result: {
        total_images: imageUrls.length,
        successful_downloads: imageUrls.length,
        failure_downloads: 0,
        image_urls: imageUrls,
        errors: [],
        elapsed_time: 1,
      },
    }),
    { status: 200 },
  );
}

/** 產生指定張數、路徑段不含編碼字元的照片網址。 */
function photoUrls(count: number): string[] {
  const urls: string[] = [];
  for (let i = 1; i <= count; i++) {
    urls.push(`https://img.example/photo-${i}.jpg?type=w3840`);
  }
  return urls;
}

/** 驅動一次成功的擷取：送出任務後，第一次輪詢就回「已完成」並帶指定的照片網址。 */
async function fetchCompletedJob(imageUrls: string[]): Promise<void> {
  vi.useFakeTimers();
  vi.spyOn(globalThis, "fetch")
    .mockResolvedValueOnce(submitResponse(JOB_ID))
    .mockResolvedValueOnce(completedResponse(JOB_ID, imageUrls));

  useBlogInputStore.getState().setUrl(ARTICLE_URL);
  const submission = useBlogInputStore.getState().fetchPhotos(false);
  await vi.advanceTimersByTimeAsync(POLL_INTERVAL_MS);
  await submission;
}

describe("擷取流程的既有情境", () => {
  // spectra-scenario: web-blog-input / Successful fetch with navigation
  it("擷取成功時階段依序為 submitting、processing、completed，並帶回 10 張照片", async () => {
    // 記錄每次階段變化，連續相同的階段只記一次
    const phases: FetchPhase[] = [useBlogInputStore.getState().fetchPhase];
    const unsubscribe = useBlogInputStore.subscribe((state) => {
      if (phases[phases.length - 1] !== state.fetchPhase) {
        phases.push(state.fetchPhase);
      }
    });

    await fetchCompletedJob(photoUrls(PHOTO_COUNT));
    unsubscribe();

    const state = useBlogInputStore.getState();
    expect(phases).toEqual(["idle", "submitting", "processing", "completed"]);
    expect(state.jobId).toBe(JOB_ID);
    expect(state.fetchResult?.photos).toHaveLength(PHOTO_COUNT);
    expect(state.fetchResult?.totalImages).toBe(PHOTO_COUNT);
    expect(state.fetchResult?.blogUrl).toBe(ARTICLE_URL);
  });

  // spectra-scenario: web-blog-input / Encoded filename decoding
  it("網址路徑段含 URL 編碼字元時，照片檔名存成解碼後的字串", async () => {
    await fetchCompletedJob([ENCODED_PHOTO_URL]);

    const photos = useBlogInputStore.getState().fetchResult?.photos;
    expect(photos).toHaveLength(1);
    expect(photos?.[0].filename).toBe(DECODED_FILENAME);
  });

  // spectra-scenario: web-blog-input / Fetch timeout after max attempts
  it("輪詢 200 次仍是處理中時，階段為 error 且錯誤為 timeout", async () => {
    vi.useFakeTimers();
    const fetchSpy = vi
      .spyOn(globalThis, "fetch")
      .mockResolvedValueOnce(submitResponse(JOB_ID))
      .mockImplementation(() => Promise.resolve(processingResponse(JOB_ID)));

    useBlogInputStore.getState().setUrl(ARTICLE_URL);
    const submission = useBlogInputStore.getState().fetchPhotos(false);
    await vi.advanceTimersByTimeAsync(POLL_INTERVAL_MS * MAX_POLL_ATTEMPTS);
    await submission;

    const state = useBlogInputStore.getState();
    expect(state.fetchPhase).toBe("error");
    expect(state.error).toStrictEqual({ type: "timeout" });
    // 1 次送出任務 + 200 次狀態查詢
    expect(fetchSpy).toHaveBeenCalledTimes(1 + MAX_POLL_ATTEMPTS);
  });
});

describe("唯讀請求的連線重試", () => {
  // spectra-scenario: web-app-foundation / Keep polling through a brief network error
  it("任務狀態查詢遇到一次網路錯誤時，用同一份請求重試成功，畫面不顯示錯誤並輪詢到完成", async () => {
    vi.useFakeTimers();
    const imageUrls = photoUrls(PHOTO_COUNT);
    // 五次請求依序收到的回應：
    // 送出任務、第 1 次狀態查詢（處理中）、第 2 次狀態查詢的第一次請求（網路錯誤）、
    // 這次查詢的重試（處理中）、第 3 次狀態查詢（已完成）
    const fetchSpy = vi.spyOn(globalThis, "fetch");
    fetchSpy
      .mockResolvedValueOnce(submitResponse(JOB_ID))
      .mockResolvedValueOnce(processingResponse(JOB_ID))
      .mockRejectedValueOnce(new TypeError(BROWSER_NETWORK_ERROR_TEXT))
      .mockResolvedValueOnce(processingResponse(JOB_ID))
      .mockResolvedValueOnce(completedResponse(JOB_ID, imageUrls));
    // 記錄每次階段變化，連續相同的階段只記一次
    const phases: FetchPhase[] = [useBlogInputStore.getState().fetchPhase];
    const unsubscribe = useBlogInputStore.subscribe((state) => {
      if (phases[phases.length - 1] !== state.fetchPhase) {
        phases.push(state.fetchPhase);
      }
    });

    useBlogInputStore.getState().setUrl(ARTICLE_URL);
    const submission = useBlogInputStore.getState().fetchPhotos(false);
    // 3 次輪詢間隔，加上第 2 次查詢失敗後、重試前的 1 秒退避
    const totalMs = POLL_INTERVAL_MS * 3 + FIRST_BACKOFF_MS;
    await vi.advanceTimersByTimeAsync(totalMs);
    await submission;
    unsubscribe();

    const state = useBlogInputStore.getState();
    // 階段一路走到 completed，過程中從沒變成 error
    expect(phases).toEqual(["idle", "submitting", "processing", "completed"]);
    expect(state.error).toBeNull();
    expect(state.fetchResult?.photos).toHaveLength(PHOTO_COUNT);
    // 1 次送出任務 + 3 次狀態查詢 + 1 次網路錯誤後的重試
    expect(fetchSpy).toHaveBeenCalledTimes(5);
    // 失敗的那次狀態查詢與它的重試，都是同一個 GET /api/jobs/{job_id}，沒有請求內容也沒有標頭；
    // 送出任務之後的四次請求（3 次狀態查詢加 1 次重試）全是這個請求
    const requests = summarizeRequests(fetchSpy.mock.calls);
    const poll = expectedPoll(`/api/jobs/${JOB_ID}`);
    expect(requests.slice(1)).toEqual([poll, poll, poll, poll]);
  });

  it("GET 請求遇到網路錯誤時會重試，沒有 Idempotency-Key 也一樣，重試成功就回傳結果", async () => {
    vi.useFakeTimers();
    const fetchSpy = vi.spyOn(globalThis, "fetch");
    fetchSpy
      .mockRejectedValueOnce(new TypeError(BROWSER_NETWORK_ERROR_TEXT))
      .mockResolvedValueOnce(
        new Response(JSON.stringify({ ok: true }), { status: 200 }),
      );

    const resultPromise = apiGet<{ ok: boolean }>("/api/test");
    await vi.advanceTimersByTimeAsync(FIRST_BACKOFF_MS);

    await expect(resultPromise).resolves.toEqual({ ok: true });
    expect(fetchSpy).toHaveBeenCalledTimes(2);
    // GET 請求不靠鍵去重，所以兩次請求都沒有帶 Idempotency-Key
    expect(idempotencyKeysOf(fetchSpy.mock.calls)).toEqual([null, null]);
  });

  it("GET 請求逾時時也會重試，重試成功就回傳結果", async () => {
    vi.useFakeTimers();
    const fetchSpy = vi.spyOn(globalThis, "fetch");
    fetchSpy
      .mockImplementationOnce((_input, init) => failWhenAborted(init))
      .mockResolvedValueOnce(
        new Response(JSON.stringify({ ok: true }), { status: 200 }),
      );

    const resultPromise = apiGet<{ ok: boolean }>("/api/test");
    // 30 秒逾時，再加第一次重試前的 1 秒退避
    await vi.advanceTimersByTimeAsync(REQUEST_TIMEOUT_MS + FIRST_BACKOFF_MS);

    await expect(resultPromise).resolves.toEqual({ ok: true });
    expect(fetchSpy).toHaveBeenCalledTimes(2);
  });

  it("任務狀態查詢每次都遇到網路錯誤時，用完 3 次嘗試後丟出失敗類型為 network 的 ApiError", async () => {
    vi.useFakeTimers();
    const networkError = new TypeError(BROWSER_NETWORK_ERROR_TEXT);
    const fetchSpy = vi.spyOn(globalThis, "fetch");
    fetchSpy.mockRejectedValue(networkError);

    const failurePromise = checkJobStatus(JOB_ID).catch((e: unknown) => e);
    // 退避 1 秒 + 2 秒，共 3 次請求
    await vi.advanceTimersByTimeAsync(FIRST_BACKOFF_MS + SECOND_BACKOFF_MS);
    // 再多推進一段時間，確認第三次失敗後沒有第四次請求
    await vi.advanceTimersByTimeAsync(10_000);
    const failure = await failurePromise;

    expect(failure).toBeInstanceOf(ApiError);
    expect((failure as ApiError).failureType).toBe("network");
    expect((failure as ApiError).cause).toBe(networkError);
    expect(fetchSpy).toHaveBeenCalledTimes(3);
  });

  it("打包狀態查詢遇到網路錯誤時用同一份請求重試，成功就回傳打包狀態", async () => {
    vi.useFakeTimers();
    const fetchSpy = vi.spyOn(globalThis, "fetch");
    fetchSpy
      .mockRejectedValueOnce(new TypeError(BROWSER_NETWORK_ERROR_TEXT))
      .mockResolvedValueOnce(
        new Response(JSON.stringify(PACKAGE_COMPLETED), { status: 200 }),
      );

    const statusPromise = checkPackageStatus(PACKAGE_ID);
    await vi.advanceTimersByTimeAsync(FIRST_BACKOFF_MS);

    await expect(statusPromise).resolves.toEqual(PACKAGE_COMPLETED);
    expect(fetchSpy).toHaveBeenCalledTimes(2);
    // 兩次都是同一個 GET /api/packages/{package_id}，沒有請求內容也沒有標頭
    const poll = expectedPoll(`/api/packages/${PACKAGE_ID}`);
    expect(summarizeRequests(fetchSpy.mock.calls)).toEqual([poll, poll]);
  });

  // spectra-scenario: web-download-flow / Send a package request once after a network error
  it("建立打包的請求遇到網路錯誤時不重試，只送出一次 POST /api/packages，也不帶 Idempotency-Key", async () => {
    vi.useFakeTimers();
    const fetchSpy = vi.spyOn(globalThis, "fetch");
    fetchSpy.mockRejectedValue(new TypeError(BROWSER_NETWORK_ERROR_TEXT));

    const failurePromise = requestPackage(JOB_ID).catch((e: unknown) => e);
    // 推進超過全部退避時間，確認不會有第二次請求
    await vi.advanceTimersByTimeAsync(10_000);
    const failure = await failurePromise;

    expect(failure).toBeInstanceOf(ApiError);
    expect((failure as ApiError).failureType).toBe("network");
    expect(summarizeRequests(fetchSpy.mock.calls)).toEqual([
      expectedPackageRequest({ job_id: JOB_ID }),
    ]);
  });

  // spectra-scenario: web-blog-input / Retry a Python submission with its key
  it("Python 路徑的任務提交遇到網路錯誤時，以同一把鍵重送，下一次主動送出換新鍵", async () => {
    vi.useFakeTimers();
    const firstKey = "00000000-0000-4000-8000-000000000030";
    const nextKey = "00000000-0000-4000-8000-000000000031";
    vi.spyOn(crypto, "randomUUID")
      .mockReturnValueOnce(firstKey)
      .mockReturnValueOnce(nextKey);
    const fetchSpy = vi.spyOn(globalThis, "fetch");
    // 三次請求依序收到的回應：第一次提交的第一次請求網路錯誤、它的重送成功、下一次提交成功
    fetchSpy
      .mockRejectedValueOnce(new TypeError(BROWSER_NETWORK_ERROR_TEXT))
      .mockResolvedValueOnce(submitResponse("python-job-1"))
      .mockResolvedValueOnce(submitResponse("python-job-2"));

    const firstSubmission = submitJob(ARTICLE_URL);
    await vi.advanceTimersByTimeAsync(FIRST_BACKOFF_MS);
    await expect(firstSubmission).resolves.toBe("python-job-1");
    await expect(submitJob(ARTICLE_URL)).resolves.toBe("python-job-2");

    // 重送沿用第一把鍵，下一次主動送出是新的鍵；三次都是內容只有文章網址的 POST /api/photos
    expect(summarizeRequests(fetchSpy.mock.calls)).toEqual([
      expectedSubmission("/api/photos", ARTICLE_URL, firstKey),
      expectedSubmission("/api/photos", ARTICLE_URL, firstKey),
      expectedSubmission("/api/photos", ARTICLE_URL, nextKey),
    ]);
  });

  it("Python 路徑的任務提交每次都遇到網路錯誤時，以同一把鍵送出 3 次後丟出失敗類型為 network 的 ApiError", async () => {
    vi.useFakeTimers();
    const key = "00000000-0000-4000-8000-000000000032";
    vi.spyOn(crypto, "randomUUID").mockReturnValue(key);
    const networkError = new TypeError(BROWSER_NETWORK_ERROR_TEXT);
    const fetchSpy = vi.spyOn(globalThis, "fetch");
    fetchSpy.mockRejectedValue(networkError);

    const failurePromise = submitJob(ARTICLE_URL).catch((e: unknown) => e);
    // 退避 1 秒 + 2 秒，共 3 次請求；再多推進一段時間，確認沒有第四次
    await vi.advanceTimersByTimeAsync(FIRST_BACKOFF_MS + SECOND_BACKOFF_MS);
    await vi.advanceTimersByTimeAsync(10_000);
    const failure = await failurePromise;

    expect(failure).toBeInstanceOf(ApiError);
    expect((failure as ApiError).failureType).toBe("network");
    expect((failure as ApiError).cause).toBe(networkError);
    expect(idempotencyKeysOf(fetchSpy.mock.calls)).toEqual([key, key, key]);
  });
});

/** 打包請求與輪詢經過的路由；測試以 store 的 startPackaging 驅動，和畫面按下載按鈕的流程相同。 */
describe("打包請求與輪詢的路由", () => {
  // spectra-scenario: web-download-flow / Trigger download all
  // spectra-scenario: web-download-flow / Trigger download selected
  it.each([
    { label: "全部下載", indices: undefined, body: { job_id: JOB_ID } },
    {
      label: "選取序號 0、3、7 的下載",
      indices: [0, 3, 7],
      body: { job_id: JOB_ID, indices: [0, 3, 7] },
    },
    {
      label: "單張下載（序號 5）",
      indices: [5],
      body: { job_id: JOB_ID, indices: [5] },
    },
  ])(
    "$label送出 POST /api/packages，內容符合預期，不帶 Idempotency-Key",
    async ({ indices, body }) => {
      // 打包請求一收到 HTTP 400 就結束，測試只關心送出去的請求
      const fetchSpy = vi.spyOn(globalThis, "fetch");
      fetchSpy.mockResolvedValueOnce(
        new Response(JSON.stringify({ error: "測試用打包拒絕" }), {
          status: 400,
        }),
      );

      await useDownloadStore.getState().startPackaging(JOB_ID, indices);

      expect(summarizeRequests(fetchSpy.mock.calls)).toEqual([
        expectedPackageRequest(body),
      ]);
    },
  );

  // spectra-scenario: web-download-flow / Send a package request once after a network error
  it("打包請求遇到網路錯誤時只送出一次，store 只留 errorNetworkError 的翻譯鍵，不帶瀏覽器原文", async () => {
    vi.useFakeTimers();
    const fetchSpy = vi.spyOn(globalThis, "fetch");
    fetchSpy.mockRejectedValue(new TypeError(BROWSER_NETWORK_ERROR_TEXT));

    const packaging = useDownloadStore.getState().startPackaging(JOB_ID);
    // 推進超過全部退避時間，確認不會有第二次打包請求
    await vi.advanceTimersByTimeAsync(10_000);
    await packaging;

    expect(fetchSpy).toHaveBeenCalledTimes(1);
    expect(useDownloadStore.getState().error).toStrictEqual({
      key: "errorNetworkError",
    });
  });

  // spectra-scenario: web-download-flow / Poll the package with a GET request
  it("打包請求回 HTTP 202 帶 package_id 後，下一次狀態查詢是沒有請求內容的 GET /api/packages/p1", async () => {
    vi.useFakeTimers();
    const fetchSpy = vi.spyOn(globalThis, "fetch");
    // 兩次請求依序收到的回應：打包請求（HTTP 202、處理中）、第一次狀態查詢（失敗，讓輪詢結束）
    fetchSpy
      .mockResolvedValueOnce(
        new Response(
          JSON.stringify({ package_id: "p1", status: "processing" }),
          { status: 202 },
        ),
      )
      .mockResolvedValueOnce(
        new Response(JSON.stringify({ package_id: "p1", status: "failed" }), {
          status: 200,
        }),
      );

    const packaging = useDownloadStore.getState().startPackaging(JOB_ID);
    await vi.advanceTimersByTimeAsync(POLL_INTERVAL_MS);
    await packaging;

    expect(summarizeRequests(fetchSpy.mock.calls)).toEqual([
      expectedPackageRequest({ job_id: JOB_ID }),
      expectedPoll("/api/packages/p1"),
    ]);
  });

  // spectra-scenario: web-download-flow / Packaging fails / Failed package returned with HTTP 500
  it("GET /api/packages/p1 回 HTTP 500 帶 status 為 failed 與 error 時，輪詢停止並顯示該 error", async () => {
    vi.useFakeTimers();
    const fetchSpy = vi.spyOn(globalThis, "fetch");
    fetchSpy
      .mockResolvedValueOnce(
        new Response(
          JSON.stringify({ package_id: "p1", status: "processing" }),
          { status: 202 },
        ),
      )
      .mockResolvedValueOnce(
        new Response(
          JSON.stringify({
            package_id: "p1",
            status: "failed",
            error: "打包服務忙碌中，請稍後再試。",
          }),
          { status: 500 },
        ),
      )
      .mockImplementation(() =>
        Promise.reject(new Error("輪詢應該已經停止，不該再有請求")),
      );

    const packaging = useDownloadStore.getState().startPackaging(JOB_ID);
    await vi.advanceTimersByTimeAsync(POLL_INTERVAL_MS);
    await packaging;
    // 失敗後再推進很久，確認輪詢已經停止、沒有新的請求
    await vi.advanceTimersByTimeAsync(POLL_INTERVAL_MS * 10);

    const state = useDownloadStore.getState();
    expect(state.downloadPhase).toBe("error");
    expect(state.error).toStrictEqual({
      message: "打包服務忙碌中，請稍後再試。",
    });
    // 1 次打包請求 + 1 次狀態查詢
    expect(fetchSpy).toHaveBeenCalledTimes(2);
  });

  it("GET /api/packages/p1 回 HTTP 500 但內容沒有 status 時，輪詢停止並顯示 errorServerError 的翻譯鍵", async () => {
    vi.useFakeTimers();
    const fetchSpy = vi.spyOn(globalThis, "fetch");
    fetchSpy
      .mockResolvedValueOnce(
        new Response(
          JSON.stringify({ package_id: "p1", status: "processing" }),
          { status: 202 },
        ),
      )
      .mockResolvedValueOnce(
        new Response('{"message":"Internal Server Error"}', { status: 500 }),
      );

    const packaging = useDownloadStore.getState().startPackaging(JOB_ID);
    await vi.advanceTimersByTimeAsync(POLL_INTERVAL_MS);
    await packaging;
    await vi.advanceTimersByTimeAsync(POLL_INTERVAL_MS * 10);

    const state = useDownloadStore.getState();
    expect(state.downloadPhase).toBe("error");
    expect(state.error).toStrictEqual({ key: "errorServerError" });
    // 1 次打包請求 + 1 次狀態查詢，之後沒有再輪詢
    expect(fetchSpy).toHaveBeenCalledTimes(2);
  });

  it("任務編號與打包編號放進路徑前會先編碼，特殊字元不會改變路徑結構", async () => {
    const fetchSpy = vi.spyOn(globalThis, "fetch");
    fetchSpy.mockImplementation(() =>
      Promise.resolve(
        new Response(JSON.stringify({ ok: true }), { status: 200 }),
      ),
    );

    await checkJobStatus("a/b c?d#e");
    await checkPackageStatus("../x");

    expect(
      summarizeRequests(fetchSpy.mock.calls).map((request) => request.route),
    ).toEqual(["/api/jobs/a%2Fb%20c%3Fd%23e", "/api/packages/..%2Fx"]);
  });

  // spectra-scenario: web-app-foundation / 識別碼會改變請求路徑時不送出請求
  it.each(["", ".", ".."])(
    "識別碼是「%s」時直接丟錯，不送出任何請求（放進路徑之後會指到別的路徑）",
    async (identifier) => {
      const fetchSpy = vi.spyOn(globalThis, "fetch");

      await expect(checkJobStatus(identifier)).rejects.toMatchObject({
        name: "ApiError",
        failureType: "other",
      });
      await expect(checkPackageStatus(identifier)).rejects.toMatchObject({
        name: "ApiError",
        failureType: "other",
      });

      expect(fetchSpy).not.toHaveBeenCalled();
    },
  );
});

/** 規格範例表「內容沒傳完時的結果」的一列：送出的請求、收到的狀態碼與預期的結果。 */
interface StalledBodyCase {
  /** 這一列的說明，用來當測試名稱。 */
  name: string;
  /** 送出這一列的請求。 */
  send: () => Promise<unknown>;
  /** 伺服器回的 HTTP 狀態碼。 */
  status: number;
  /** 預期每次送出的請求所帶的 Idempotency-Key，個數就是預期的送出次數；沒帶時為 null。 */
  idempotencyKeys: (string | null)[];
  /** 預期丟出的 ApiError 應有的欄位。 */
  failure: Pick<ApiError, "failureType" | "statusCode" | "serverMessage">;
}

/** 規格範例表「內容沒傳完時的結果」的五列。 */
const STALLED_BODY_CASES: StalledBodyCase[] = [
  {
    name: "GET 請求收到 200",
    send: () => apiGet("/api/packages/p1"),
    status: 200,
    idempotencyKeys: [null, null, null],
    failure: {
      failureType: "timeout",
      statusCode: undefined,
      serverMessage: undefined,
    },
  },
  {
    name: "帶 Idempotency-Key 的 POST 請求收到 202",
    send: () =>
      apiPost(
        "/api/photos",
        { blog_url: ARTICLE_URL },
        { headers: { "Idempotency-Key": RETRY_TEST_KEY } },
      ),
    status: 202,
    idempotencyKeys: [RETRY_TEST_KEY, RETRY_TEST_KEY, RETRY_TEST_KEY],
    failure: {
      failureType: "timeout",
      statusCode: undefined,
      serverMessage: undefined,
    },
  },
  {
    name: "沒有 Idempotency-Key 的 POST 請求收到 202",
    send: () => apiPost("/api/packages", { job_id: JOB_ID }),
    status: 202,
    idempotencyKeys: [null],
    failure: {
      failureType: "timeout",
      statusCode: undefined,
      serverMessage: undefined,
    },
  },
  {
    name: "GET 請求收到 503",
    send: () => apiGet("/api/packages/p1"),
    status: 503,
    idempotencyKeys: [null, null, null],
    failure: {
      failureType: "serverUnavailable",
      statusCode: 503,
      serverMessage: undefined,
    },
  },
  {
    name: "GET 請求收到 400",
    send: () => apiGet("/api/packages/p1"),
    status: 400,
    idempotencyKeys: [null],
    failure: {
      failureType: "other",
      statusCode: 400,
      serverMessage: undefined,
    },
  },
];

/**
 * 模擬「狀態碼和標頭都到了，內容卻一直沒傳完」的 fetch：讀取內容會一直等，
 * 直到請求的中止訊號觸發，才像瀏覽器一樣讓讀取失敗。
 * @param status 回應的 HTTP 狀態碼。
 * @param abortError 中止時讀取丟出的例外；各瀏覽器丟出的不一定相同，預設是最常見的 AbortError。
 */
function stalledBodyFetch(
  status: number,
  abortError: Error = new DOMException("aborted", "AbortError"),
): typeof fetch {
  return (_input, init) =>
    Promise.resolve(
      new Response(
        new ReadableStream({
          start(controller) {
            init?.signal?.addEventListener("abort", () =>
              controller.error(abortError),
            );
          },
        }),
        { status },
      ),
    );
}

describe("回應內容傳到一半停住", () => {
  beforeEach(() => {
    vi.useFakeTimers();
  });

  afterEach(() => {
    vi.useRealTimers();
  });

  // spectra-scenario: web-app-foundation / 回應內容一直沒傳完時視為逾時
  // spectra-scenario: web-app-foundation / 回應內容一直沒傳完時視為逾時 / 內容沒傳完時的結果
  it.each(STALLED_BODY_CASES)(
    "$name、內容一直沒傳完時，每次滿 30 秒就中止，送出次數與結果和規格相同",
    async ({ send, status, idempotencyKeys, failure }) => {
      const fetchSpy = vi
        .spyOn(globalThis, "fetch")
        .mockImplementation(stalledBodyFetch(status));
      const outcome = send().catch((error: unknown) => error);

      // 第一次滿 30 秒之前，不會提早放棄或重送
      await vi.advanceTimersByTimeAsync(REQUEST_TIMEOUT_MS - 1);
      expect(fetchSpy).toHaveBeenCalledTimes(1);

      await vi.advanceTimersByTimeAsync(
        1 + REQUEST_TIMEOUT_MS * 2 + FIRST_BACKOFF_MS + SECOND_BACKOFF_MS,
      );

      const error = await outcome;
      expect(error).toBeInstanceOf(ApiError);
      expect(error).toMatchObject(failure);
      expect(idempotencyKeysOf(fetchSpy.mock.calls)).toEqual(idempotencyKeys);
      expect(vi.getTimerCount()).toBe(0);
    },
  );

  it("中止讀取時丟出的不是 AbortError，也一樣算逾時（各瀏覽器丟出的例外不一定相同）", async () => {
    const abortError = new TypeError("Load failed");
    vi.spyOn(globalThis, "fetch").mockImplementation(
      stalledBodyFetch(202, abortError),
    );
    const outcome = apiPost("/api/packages", { job_id: JOB_ID }).catch(
      (error: unknown) => error,
    );

    await vi.advanceTimersByTimeAsync(REQUEST_TIMEOUT_MS);

    await expect(outcome).resolves.toMatchObject({
      name: "ApiError",
      failureType: "timeout",
      cause: abortError,
    });
  });

  it("內容順利讀完之後，不留下還在計時的逾時計時器", async () => {
    vi.spyOn(globalThis, "fetch").mockImplementation(() =>
      Promise.resolve(new Response(JSON.stringify({ ok: true }))),
    );

    await expect(apiGet("/api/packages/p1")).resolves.toEqual({ ok: true });

    expect(vi.getTimerCount()).toBe(0);
  });
});

describe("回應處理失敗不歸為連線錯誤", () => {
  // spectra-scenario: web-app-foundation / Keep response processing errors out of the network category
  it("GET 請求取得回應後處理內容丟出 TypeError 時，原樣丟出該錯誤、只送出一次請求，不歸為 network", async () => {
    vi.useFakeTimers();
    const processingError = new TypeError(RESPONSE_PROCESSING_ERROR_TEXT);
    const fetchSpy = vi
      .spyOn(globalThis, "fetch")
      .mockImplementation(() =>
        Promise.resolve(responseWithBrokenBody(processingError)),
      );

    const failurePromise = apiGet("/api/test").catch((e: unknown) => e);
    // 推進超過全部退避時間，確認不會有第二次請求
    await vi.advanceTimersByTimeAsync(10_000);
    const failure = await failurePromise;

    // 丟出的就是原本那個 TypeError，沒有被包成 ApiError（連失敗類型 network 都不存在）
    expect(failure).toBe(processingError);
    expect(failure).not.toBeInstanceOf(ApiError);
    expect(fetchSpy).toHaveBeenCalledTimes(1);
    // 取得回應後逾時計時器已清除，沒有殘留的計時器
    expect(vi.getTimerCount()).toBe(0);
  });

  it.each([
    { label: "AI", submit: submitAiPhotoJob },
    { label: "Python", submit: submitJob },
  ])(
    "帶 Idempotency-Key 的 $label 提交取得回應後處理內容丟出 TypeError 時，不會重送，避免重複建立任務",
    async ({ submit }) => {
      vi.useFakeTimers();
      const key = "00000000-0000-4000-8000-000000000011";
      vi.spyOn(crypto, "randomUUID").mockReturnValue(key);
      const processingError = new TypeError(RESPONSE_PROCESSING_ERROR_TEXT);
      const fetchSpy = vi
        .spyOn(globalThis, "fetch")
        .mockImplementation(() =>
          Promise.resolve(responseWithBrokenBody(processingError)),
        );

      const failurePromise = submit(ARTICLE_URL).catch((e: unknown) => e);
      // 推進超過全部退避時間，確認不會有第二次請求
      await vi.advanceTimersByTimeAsync(10_000);
      const failure = await failurePromise;

      expect(failure).toBe(processingError);
      expect(failure).not.toBeInstanceOf(ApiError);
      // 只送出一次，而且帶的是這次提交的鍵
      expect(fetchSpy).toHaveBeenCalledTimes(1);
      expect(idempotencyKeysOf(fetchSpy.mock.calls)).toEqual([key]);
      expect(vi.getTimerCount()).toBe(0);
    },
  );

  it("輪詢任務狀態時回應處理丟出 TypeError，畫面只顯示一般錯誤，不顯示網路錯誤，也不重送狀態查詢", async () => {
    vi.useFakeTimers();
    const processingError = new TypeError(RESPONSE_PROCESSING_ERROR_TEXT);
    // 兩次請求依序收到的回應：送出任務成功，第 1 次狀態查詢的回應內容讀取失敗
    const fetchSpy = vi
      .spyOn(globalThis, "fetch")
      .mockResolvedValueOnce(submitResponse(JOB_ID))
      .mockResolvedValueOnce(responseWithBrokenBody(processingError));

    useBlogInputStore.getState().setUrl(ARTICLE_URL);
    const submission = useBlogInputStore.getState().fetchPhotos(false);
    await vi.advanceTimersByTimeAsync(POLL_INTERVAL_MS);
    await submission;

    const state = useBlogInputStore.getState();
    expect(state.fetchPhase).toBe("error");
    // 不是 ApiError，所以只留 unknown，不帶例外本身的文字，也不是 networkError
    expect(state.error).toStrictEqual({ type: "unknown" });
    // 1 次送出任務 + 1 次狀態查詢，沒有因為被當成網路錯誤而重送
    expect(fetchSpy).toHaveBeenCalledTimes(2);
  });
});

/** 驅動一次「任務失敗」的擷取：送出任務後，第一次輪詢就回指定內容的失敗狀態。 */
async function fetchFailedJob(
  failedBody: Record<string, unknown>,
  httpStatus: number,
): Promise<void> {
  vi.useFakeTimers();
  vi.spyOn(globalThis, "fetch")
    .mockResolvedValueOnce(submitResponse(JOB_ID))
    .mockResolvedValueOnce(
      new Response(
        JSON.stringify({ job_id: JOB_ID, status: "failed", ...failedBody }),
        { status: httpStatus },
      ),
    );

  useBlogInputStore.getState().setUrl(ARTICLE_URL);
  const submission = useBlogInputStore.getState().fetchPhotos(false);
  await vi.advanceTimersByTimeAsync(POLL_INTERVAL_MS);
  await submission;
}

describe("失敗任務的頂層錯誤字串", () => {
  // spectra-scenario: web-blog-input / Show the top-level error of a failed job
  it.each([200, 500])(
    "狀態查詢回 failed 且只有頂層 error、沒有 result.errors 時（HTTP %i），錯誤為 serverError 並帶該字串",
    async (httpStatus) => {
      await fetchFailedJob({ error: FAILED_JOB_ERROR }, httpStatus);

      const state = useBlogInputStore.getState();
      expect(state.fetchPhase).toBe("error");
      expect(state.error).toStrictEqual({
        type: "serverError",
        message: FAILED_JOB_ERROR,
      });
    },
  );

  it.each(["", "   "])(
    "頂層 error 是空白字串（%j）時維持 unknown，不帶訊息",
    async (blankError) => {
      await fetchFailedJob({ error: blankError }, 200);

      const state = useBlogInputStore.getState();
      expect(state.fetchPhase).toBe("error");
      expect(state.error).toStrictEqual({ type: "unknown" });
    },
  );

  it("result.errors 有內容時，優先顯示它，不用頂層 error", async () => {
    await fetchFailedJob(
      { error: FAILED_JOB_ERROR, result: { errors: [RESULT_ERROR_MESSAGE] } },
      200,
    );

    const state = useBlogInputStore.getState();
    expect(state.fetchPhase).toBe("error");
    expect(state.error).toStrictEqual({
      type: "serverError",
      message: RESULT_ERROR_MESSAGE,
    });
  });
});
