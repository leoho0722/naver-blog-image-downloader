import { API_BASE_URL } from "../config/api";

/**
 * 請求失敗的類型。
 * 畫面依這個類型挑選「目前語系」的錯誤訊息，所以這裡只記錄「發生了哪一種狀況」，
 * 不放任何要直接顯示給使用者看的文字。
 */
export type ApiFailureType =
  /** 網路錯誤：連不上伺服器，例如斷線、DNS 失敗，或跨來源請求被瀏覽器擋下。 */
  | "network"
  /** 請求逾時：等了 30 秒，伺服器都沒有回應。 */
  | "timeout"
  /** 伺服器暫時無法使用：HTTP 502、503、504，而且自動重試後仍然失敗。 */
  | "serverUnavailable"
  /** 伺服器錯誤：HTTP 500，而且回應內容不是任務狀態。 */
  | "serverError"
  /** 其他：不屬於上面任何一種的失敗，例如 HTTP 400、404。 */
  | "other";

/** 建立 ApiError 時可以附帶的補充資料。 */
export interface ApiErrorOptions {
  /** HTTP 狀態碼；沒有收到 HTTP 回應（網路錯誤、逾時）時不用給。 */
  statusCode?: number;
  /** 後端回應 JSON 裡的 error 字串；回應沒有這個字串時不用給。 */
  serverMessage?: string;
  /** 造成這次失敗的原始錯誤（例如瀏覽器丟出的 TypeError），只用來除錯。 */
  cause?: unknown;
}

/** API 請求失敗時丟出的錯誤，帶有失敗類型與後端回傳的說明。 */
export class ApiError extends Error {
  /** HTTP 狀態碼；沒有收到 HTTP 回應（網路錯誤、逾時）時為 undefined。 */
  statusCode?: number;
  /** 後端回應 JSON 裡的 error 字串（語言由後端決定）；回應沒有這個字串時為 undefined。 */
  serverMessage?: string;
  /** 失敗類型，畫面依它挑選目前語系的錯誤訊息。 */
  failureType: ApiFailureType;

  /**
   * @param message 除錯用的固定說明（可含狀態碼），不含回應原文，也不沿用後端的 error 字串；
   *   畫面一律不顯示它，後端字串請讀 serverMessage，沒有字串時依失敗類型顯示翻譯。
   * @param failureType 失敗類型。
   * @param options 狀態碼、後端 error 字串與原始錯誤。
   */
  constructor(
    message: string,
    failureType: ApiFailureType,
    options: ApiErrorOptions = {},
  ) {
    super(message);
    this.name = "ApiError";
    this.failureType = failureType;
    this.statusCode = options.statusCode;
    this.serverMessage = options.serverMessage;
    if (options.cause !== undefined) {
      this.cause = options.cause;
    }
  }

  /**
   * 是否為暫時性的伺服器錯誤（HTTP 502、503、504）。
   * 503 對任何請求都會自動重試；502、504 只對帶 Idempotency-Key 或唯讀的請求自動重試。
   */
  get isRetryable(): boolean {
    return (
      this.statusCode === 502 ||
      this.statusCode === 503 ||
      this.statusCode === 504
    );
  }
}

/** 單次請求的等待上限（毫秒），超過就中止並視為逾時。 */
const TIMEOUT_MS = 30_000;
/** 單一請求最多嘗試的次數（含第一次）。 */
const MAX_RETRIES = 3;
/** 重試前退避等待的基準時間（毫秒），每次重試加倍。 */
const BACKOFF_BASE_MS = 1000;

/**
 * 重送去重用的請求標頭名稱。
 * 帶這個標頭的請求，後端會把「同一把鍵」的重送當成同一件事，不會再開第二個（付費）任務；
 * 所以 apiPost 對帶有這個標頭的請求，會在網路錯誤或逾時後自動重送。
 */
export const IDEMPOTENCY_KEY_HEADER = "Idempotency-Key";

/** apiPost 的選用設定。 */
export interface ApiPostOptions {
  /** 額外要帶上的請求標頭，例如 Idempotency-Key。 */
  headers?: HeadersInit;
  /**
   * 是否為唯讀請求：重送這個請求不會改變伺服器上的任何狀態（例如查詢任務或打包的進度）。
   * 標示為唯讀的請求，遇到網路錯誤或逾時時，和帶 Idempotency-Key 的請求一樣會自動重送；
   * 沒有標示（預設）也沒有帶鍵的請求，遇到網路錯誤或逾時時不重送，因為重送可能重複建立任務或打包。
   */
  readOnly?: boolean;
}

/** 等待指定的毫秒數，用在重試前的退避。 */
async function sleep(ms: number): Promise<void> {
  return new Promise((resolve) => setTimeout(resolve, ms));
}

/**
 * 對後端送出 POST 請求，並解開 Lambda proxy 的外層回應。
 * 失敗時一律丟出 ApiError（或程式本身的例外），畫面不需要也不應該讀它的 message 來顯示。
 * 只有 fetch() 本身失敗（逾時、斷線）才會包成連線層的 ApiError 並依規則重試；
 * 取得回應後處理內容時拋出的例外（例如 TypeError）會原樣丟出，不歸為網路錯誤、也不重送。
 */
export async function apiPost<T>(
  path: string,
  body: Record<string, unknown>,
  options?: ApiPostOptions,
): Promise<T> {
  const url = `${API_BASE_URL}${path}`;
  const headers = new Headers({ "Content-Type": "application/json" });
  new Headers(options?.headers).forEach((value, name) => {
    headers.set(name, value);
  });
  // 網路錯誤、逾時、HTTP 502 與 504 時，無法確定後端有沒有處理請求，重送可能造成重複建立任務或打包：
  // 502 可能是 Lambda 已經執行完才回了格式錯誤的回應，504 是 API Gateway 等不到 Lambda 回應就先逾時。
  // 只有兩種請求重送才安全：帶 Idempotency-Key 的請求（後端用同一把鍵去重），
  // 以及呼叫端標示為唯讀的請求（重送不會改變伺服器狀態，例如查詢進度）。
  // 帶鍵的請求直接依標頭判斷，不另設開關：
  // 呼叫端不會「送了鍵卻忘了開重試」，也不會「開了重試卻沒帶鍵」。
  const retryWhenOutcomeUncertain =
    headers.has(IDEMPOTENCY_KEY_HEADER) || options?.readOnly === true;
  // 序列化放在重試迴圈外：它若失敗是程式錯誤，不該被當成網路錯誤重試
  const requestBody = JSON.stringify(body);
  let lastError: ApiError | null = null;

  for (let attempt = 0; attempt < MAX_RETRIES; attempt++) {
    const controller = new AbortController();
    const timeoutId = setTimeout(() => controller.abort(), TIMEOUT_MS);

    // 取得的回應；只有 fetch() 成功回來後才會有值
    let response: Response;
    // 只有 fetch() 本身失敗（逾時或斷線）才算連線層的失敗，所以 try 區塊只包這一個呼叫。
    // 取得回應之後（讀取內容、解析 JSON、解開 Lambda proxy）才拋出的例外，
    // 代表伺服器已經回應了，不是連線問題，不能被歸類成網路錯誤，更不能因此重送請求，
    // 否則帶 Idempotency-Key 的提交可能因為回應處理失敗而被重送。
    try {
      // 每次重試都沿用同一份 headers，所以 Idempotency-Key 不會改變
      response = await fetch(url, {
        method: "POST",
        headers,
        body: requestBody,
        signal: controller.signal,
      });
    } catch (error) {
      clearTimeout(timeoutId);
      // 連線層的失敗（逾時或網路錯誤）：包成 ApiError 並保留原始錯誤；
      // 只有帶 Idempotency-Key 的請求（用同一把鍵）與唯讀請求才會自動重試，其他請求直接丟錯。
      // 重試仍失敗時，丟出的錯誤與不重試時相同
      const transportError = toTransportError(error);
      if (!transportError) {
        // 不是逾時也不是網路錯誤（例如程式本身的例外）：原樣丟出，不包裝、不重試
        throw error;
      }
      if (retryWhenOutcomeUncertain && attempt < MAX_RETRIES - 1) {
        lastError = transportError;
        await sleep(BACKOFF_BASE_MS * Math.pow(2, attempt));
        continue;
      }
      throw transportError;
    }
    // 已取得回應，逾時計時器不再需要；在這之後的任何例外都不會經過上面的 catch
    clearTimeout(timeoutId);

    // 以下是取得回應後的處理：除了 502、503、504 會依下方規則重試之外，
    // 其餘例外（含 TypeError）一律原樣往外丟，不包成 network 類型，也不重送請求
    if (!response.ok) {
      const statusCode = response.status;
      // 先讀出回應文字，若是 JSON 且帶有字串型別的 error，就記錄成後端說明
      const text = await response.text().catch(() => "");
      const payload = parseErrorPayload(text);
      const serverMessage = extractServerError(payload?.value);

      if (statusCode === 502 || statusCode === 503 || statusCode === 504) {
        lastError = buildHttpError(statusCode, serverMessage);
        // 503 代表服務暫時無法接受請求、請求沒有被處理，任何請求都可以安全重送；
        // 502、504 時後端可能已經處理了請求，只有帶鍵或唯讀的請求才重送，其他請求只送一次
        const canRetry = statusCode === 503 || retryWhenOutcomeUncertain;
        if (canRetry && attempt < MAX_RETRIES - 1) {
          await sleep(BACKOFF_BASE_MS * Math.pow(2, attempt));
          continue;
        }
        throw lastError;
      }
      // HTTP 500：後端 failed 狀態回傳結構化 JSON，只有帶任務 status 時才交給 store 處理；
      // 其他內容（例如 API Gateway 的 {"message":"Internal Server Error"}）一律視為錯誤，
      // 失敗類型為 serverError，由 store 決定要顯示後端字串還是對應語系的訊息
      if (statusCode === 500) {
        if (payload && hasJobStatus(payload.value)) {
          return payload.value as T;
        }
        throw buildHttpError(statusCode, serverMessage);
      }
      throw buildHttpError(statusCode, serverMessage);
    }

    const json = await response.json();
    return parseLambdaProxyResponse<T>(json);
  }

  throw lastError ?? new ApiError("請求失敗，已用完重試次數", "other");
}

/**
 * 依 HTTP 狀態碼決定失敗類型：502、503、504 是伺服器暫時無法使用，500 是伺服器錯誤，
 * 其餘都歸為其他。有沒有後端 error 字串不影響失敗類型。
 */
function failureTypeOfStatus(statusCode: number): ApiFailureType {
  if (statusCode === 502 || statusCode === 503 || statusCode === 504) {
    return "serverUnavailable";
  }
  if (statusCode === 500) {
    return "serverError";
  }
  return "other";
}

/**
 * 把非成功的 HTTP 回應包成 ApiError。
 * message 是固定的除錯說明（只含狀態碼，不含回應原文，也不沿用後端字串）；
 * 後端的 error 字串另外存進 serverMessage。
 */
function buildHttpError(statusCode: number, serverMessage?: string): ApiError {
  const failureType = failureTypeOfStatus(statusCode);
  const message = `請求失敗（HTTP ${statusCode}）`;
  return new ApiError(message, failureType, { statusCode, serverMessage });
}

/**
 * 把 fetch() 本身拋出的連線層失敗包成 ApiError 並保留原始錯誤：逾時為 timeout，網路錯誤為 network。
 * 只能用在 fetch() 的 catch 區塊；取得回應後處理內容的例外不可傳進來，否則會被誤判成網路錯誤。
 * 不是這兩種連線層失敗時回傳 null，由呼叫端照原樣處理。
 */
function toTransportError(error: unknown): ApiError | null {
  if (isTimeoutError(error)) {
    return new ApiError("請求逾時", "timeout", { cause: error });
  }
  if (isNetworkError(error)) {
    return new ApiError("網路連線失敗", "network", { cause: error });
  }
  return null;
}

/**
 * 把非成功回應的文字解析成 JSON（含 Lambda proxy 外層 body 的解開）。
 * 不是 JSON 時回傳 null；包成物件是為了區分「解析失敗」與「JSON 內容本身是 null」。
 */
function parseErrorPayload(text: string): { value: unknown } | null {
  try {
    return { value: parseLambdaProxyResponse<unknown>(JSON.parse(text)) };
  } catch {
    return null;
  }
}

/** 是否為 30 秒逾時（自己的計時器呼叫 abort 所造成的 AbortError）。 */
function isTimeoutError(error: unknown): boolean {
  return error instanceof DOMException && error.name === "AbortError";
}

/**
 * 是否為網路錯誤：fetch 在斷線、DNS 失敗等連線層問題時，瀏覽器會丟出 TypeError。
 * 只用來判斷 fetch() 本身拋出的錯誤，不用來判斷取得回應後的處理錯誤。
 */
function isNetworkError(error: unknown): error is TypeError {
  return error instanceof TypeError;
}

/** 是否為一般物件（排除 null 與陣列）。 */
function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === "object" && value !== null && !Array.isArray(value);
}

/** 只接受非空白的字串型別 error，其他型別一律視為沒有後端說明（回傳 undefined）。 */
function extractServerError(payload: unknown): string | undefined {
  if (!isRecord(payload)) return undefined;
  const message = payload.error;
  return typeof message === "string" && message.trim() !== ""
    ? message
    : undefined;
}

/** 回應是否帶有任務狀態（Python 對失敗任務回 HTTP 500 並帶 status）。 */
function hasJobStatus(payload: unknown): boolean {
  return isRecord(payload) && typeof payload.status === "string";
}

/** 解開 Lambda proxy 的外層回應：外層有字串 body 就解析 body，否則視為已是內容本身。 */
function parseLambdaProxyResponse<T>(json: unknown): T {
  if (
    typeof json === "object" &&
    json !== null &&
    "body" in json &&
    typeof (json as Record<string, unknown>).body === "string"
  ) {
    return JSON.parse((json as Record<string, unknown>).body as string) as T;
  }
  return json as T;
}
