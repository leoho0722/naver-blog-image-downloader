import { API_BASE_URL } from "../config/api";

/**
 * 請求失敗的類型。
 * 畫面依這個類型挑選「目前語系」的錯誤訊息，所以這裡只記錄「發生了哪一種狀況」，
 * 不放任何要直接顯示給使用者看的文字。
 */
export type ApiFailureType =
  /** 網路錯誤：連不上伺服器，例如斷線、DNS 失敗，或跨來源請求被瀏覽器擋下。 */
  | "network"
  /** 請求逾時：等了 30 秒，伺服器都沒有回應，或回應的內容一直沒傳完。 */
  | "timeout"
  /** 伺服器暫時無法使用：HTTP 502、503、504，而且自動重試後仍然失敗。 */
  | "serverUnavailable"
  /** 伺服器錯誤：HTTP 500，而且回應內容不是任務或打包的狀態。 */
  | "serverError"
  /** 其他：不屬於上面任何一種的失敗，例如 HTTP 400、404。 */
  | "other";

/** 建立 ApiError 時可以附帶的補充資料。 */
export interface ApiErrorOptions {
  /** 因為 HTTP 狀態碼而失敗時的狀態碼；網路錯誤與逾時不給，即使狀態碼已經收到、只是內容沒傳完也一樣。 */
  statusCode?: number;
  /** 後端回應 JSON 裡的 error 字串；回應沒有這個字串時不用給。 */
  serverMessage?: string;
  /** 造成這次失敗的原始錯誤（例如瀏覽器丟出的 TypeError），只用來除錯。 */
  cause?: unknown;
}

/** API 請求失敗時丟出的錯誤，帶有失敗類型與後端回傳的說明。 */
export class ApiError extends Error {
  /** 因為 HTTP 狀態碼而失敗時的狀態碼；網路錯誤與逾時一律為 undefined，即使狀態碼已經收到、只是內容沒傳完也一樣。 */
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
   * 只有唯讀的 GET 請求或帶 Idempotency-Key 的 POST 請求遇到這類錯誤才會自動重試，其他請求只送一次。
   */
  get isRetryable(): boolean {
    return (
      this.statusCode === 502 ||
      this.statusCode === 503 ||
      this.statusCode === 504
    );
  }
}

/** 單次請求的等待上限（毫秒），從送出算到內容讀完，超過就中止並視為逾時。 */
const TIMEOUT_MS = 30_000;
/** 單一請求最多嘗試的次數（含第一次）。 */
const MAX_RETRIES = 3;
/** 重試前退避等待的基準時間（毫秒），每次重試加倍。 */
const BACKOFF_BASE_MS = 1000;

/**
 * 重送去重用的請求標頭名稱。
 * 帶這個標頭的 POST 請求，apiPost 會在網路錯誤、逾時或 HTTP 502、503、504 後，用同一把鍵自動重送；
 * 沒帶這個標頭的 POST 請求只送一次。
 * 重送會不會多建立東西，要看後端的路由有沒有依這把鍵去重：
 * AI 路由 POST /api/photos/agent 由 Go 依這把鍵去重，同一把鍵的重送不會再開第二個（付費）任務；
 * 一般任務的 POST /api/photos 由任務服務依這把鍵去重（後端 3.0.0 起，#69），同一把鍵的重送不會再建立第二個任務。
 */
export const IDEMPOTENCY_KEY_HEADER = "Idempotency-Key";

/** apiPost 的選用設定。 */
export interface ApiPostOptions {
  /**
   * 額外要帶上的請求標頭，例如 Idempotency-Key。
   * POST 只有帶 Idempotency-Key 才會自動重送，帶其他標頭不影響重送；
   * 沒有任何選項可以把 POST 標成唯讀，唯讀的查詢一律改用 apiGet。
   */
  headers?: HeadersInit;
}

/** sendRequest 要送出的請求內容；中止訊號不在這裡，每次嘗試的中止訊號由 sendRequest 自己產生。 */
interface RequestSpec {
  /** HTTP 方法：唯讀的查詢用 GET，會建立東西的請求用 POST。 */
  method: "GET" | "POST";
  /** 要帶上的請求標頭；GET 不給，瀏覽器才會把它當成不需要預檢的簡單請求。 */
  headers?: Headers;
  /** 已經序列化的請求內容；GET 不給。 */
  body?: string;
}

/** 等待指定的毫秒數，用在重試前的退避。 */
async function sleep(ms: number): Promise<void> {
  return new Promise((resolve) => setTimeout(resolve, ms));
}

/**
 * 對後端送出唯讀的 GET 請求（例如查詢任務或打包的進度），並解開 Lambda proxy 的外層回應。
 * 失敗時一律丟出 ApiError（或程式本身的例外），畫面不需要也不應該讀它的 message 來顯示。
 * 它不帶請求內容，也不設定任何請求標頭（包括 Content-Type），瀏覽器就會把它當成不需要預檢的簡單請求。
 * 它也不設定 fetch 的 cache 選項：後端已經對 GET 路由的每個回應（含錯誤回應）回 Cache-Control: no-store，
 * 而 no-store 模式可能讓瀏覽器自己加上 Cache-Control、Pragma 請求標頭，重複做後端已經做的事，還可能觸發預檢。
 * 重送 GET 不會改變伺服器上的任何狀態，所以遇到網路錯誤、逾時或 HTTP 502、503、504 時一律自動重送。
 * 只有 fetch() 本身失敗（逾時、斷線），以及內容讀到一半滿 30 秒，才會包成連線層的 ApiError 並依規則重試；
 * 取得回應後處理內容時拋出的其他例外（例如 TypeError）會原樣丟出，不歸為網路錯誤、也不重送。
 */
export async function apiGet<T>(path: string): Promise<T> {
  return sendRequest<T>(path, { method: "GET" }, true);
}

/**
 * 對後端送出 POST 請求，並解開 Lambda proxy 的外層回應。
 * 失敗時一律丟出 ApiError（或程式本身的例外），畫面不需要也不應該讀它的 message 來顯示。
 * 只有帶 Idempotency-Key 的請求才會在結果不確定時自動重送，其他 POST 請求只送一次。
 * 只有 fetch() 本身失敗（逾時、斷線），以及內容讀到一半滿 30 秒，才會包成連線層的 ApiError 並依規則重試；
 * 取得回應後處理內容時拋出的其他例外（例如 TypeError）會原樣丟出，不歸為網路錯誤、也不重送。
 */
export async function apiPost<T>(
  path: string,
  body: Record<string, unknown>,
  options?: ApiPostOptions,
): Promise<T> {
  const headers = new Headers({ "Content-Type": "application/json" });
  new Headers(options?.headers).forEach((value, name) => {
    headers.set(name, value);
  });
  // 網路錯誤、逾時、HTTP 502、503 與 504 時，無法確定後端有沒有處理請求，重送可能造成重複建立任務或打包：
  // 502 可能是 Lambda 已經執行完才回了格式錯誤的回應，504 是 API Gateway 等不到 Lambda 回應就先逾時，
  // HTTP API 在整合逾時時也可能回 503。
  // POST 只有一種情況重送才安全：帶 Idempotency-Key 的請求（後端用同一把鍵去重）。
  // 唯讀的查詢一律走 apiGet，POST 沒有「標示為唯讀」的選項，所以不會有呼叫端把建立東西的請求誤標成可重送。
  // 帶鍵的請求直接依標頭判斷，不另設開關：
  // 呼叫端不會「送了鍵卻忘了開重試」，也不會「開了重試卻沒帶鍵」。
  const retryWhenOutcomeUncertain = headers.has(IDEMPOTENCY_KEY_HEADER);
  // 序列化放在重試迴圈外：它若失敗是程式錯誤，不該被當成網路錯誤重試
  const requestBody = JSON.stringify(body);
  return sendRequest<T>(
    path,
    { method: "POST", headers, body: requestBody },
    retryWhenOutcomeUncertain,
  );
}

/**
 * apiGet 與 apiPost 共用的請求流程：30 秒逾時、依規則重試、錯誤分類、解開 Lambda proxy 的外層回應，
 * 以及 HTTP 500 帶任務或打包 status 時把內容回給呼叫端。
 * @param path API 路徑（不含基底網址與 stage）。
 * @param request 要送出的方法、標頭與內容；每次重試都沿用同一份，所以 Idempotency-Key 不會改變。
 * @param retryWhenOutcomeUncertain 結果不確定（網路錯誤、逾時、HTTP 502、503、504）時，重送是否安全；
 *   只有唯讀的 GET 與帶 Idempotency-Key 的 POST 才能傳 true。
 */
async function sendRequest<T>(
  path: string,
  request: RequestSpec,
  retryWhenOutcomeUncertain: boolean,
): Promise<T> {
  const url = `${API_BASE_URL}${path}`;
  let lastError: ApiError | null = null;

  for (let attempt = 0; attempt < MAX_RETRIES; attempt++) {
    const controller = new AbortController();
    const timeoutId = setTimeout(() => controller.abort(), TIMEOUT_MS);

    // 取得的回應；只有 fetch() 成功回來後才會有值
    let response: Response;
    // 只有 fetch() 本身失敗（逾時或斷線）才算連線層的失敗，所以 try 區塊只包這一個呼叫。
    // 取得回應之後（讀取內容、解析 JSON、解開 Lambda proxy）才拋出的例外，除了下方另外處理的內容逾時，
    // 代表伺服器已經回應了，不是連線問題，不能被歸類成網路錯誤，更不能因此重送請求，
    // 否則帶 Idempotency-Key 的提交可能因為回應處理失敗而被重送。
    try {
      // 方法、標頭與內容原樣交給 fetch，GET 沒有標頭與內容就不會多帶任何欄位（包括 cache）
      response = await fetch(url, { ...request, signal: controller.signal });
    } catch (error) {
      clearTimeout(timeoutId);
      // 連線層的失敗（逾時或網路錯誤）：包成 ApiError 並保留原始錯誤；
      // 只有唯讀的 GET 與帶 Idempotency-Key 的 POST（用同一把鍵）才會自動重試，其他請求直接丟錯。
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
    // 取得回應時只收到狀態碼與標頭，內容還在傳，所以逾時計時器要留到內容讀完才停；
    // 太早停的話，內容傳到一半停住時會一直等下去，畫面就卡在處理中。
    // 以下是取得回應後的處理：除了 502、503、504 與內容逾時對可安全重送的請求會重試之外，
    // 其餘例外（含 TypeError）一律原樣往外丟，不包成 network 類型，也不重送請求
    if (!response.ok) {
      const statusCode = response.status;
      // 先讀出回應文字，若是 JSON 且帶有字串型別的 error，就記錄成後端說明
      // 內容讀不完（包括滿 30 秒被中止）時當成沒有內容，仍依狀態碼處理
      const text = await response.text().catch(() => "");
      clearTimeout(timeoutId);
      const payload = parseErrorPayload(text);
      const serverMessage = extractServerError(payload?.value);

      if (statusCode === 502 || statusCode === 503 || statusCode === 504) {
        lastError = buildHttpError(statusCode, serverMessage);
        // 502、503、504 時後端都可能已經處理了請求（HTTP API 的整合逾時也可能以 503 回報），
        // 只有唯讀的 GET 與帶鍵的 POST 才重送，其他請求只送一次，避免重複建立任務或打包
        if (retryWhenOutcomeUncertain && attempt < MAX_RETRIES - 1) {
          await sleep(BACKOFF_BASE_MS * Math.pow(2, attempt));
          continue;
        }
        throw lastError;
      }
      // HTTP 500：後端對失敗的任務或打包回傳結構化 JSON，只有帶 status 時才交給 store 處理；
      // 其他內容（例如 API Gateway 的 {"message":"Internal Server Error"}）一律視為錯誤，
      // 失敗類型為 serverError，由 store 決定要顯示後端字串還是對應語系的訊息
      if (statusCode === 500) {
        if (payload && hasStatusField(payload.value)) {
          return payload.value as T;
        }
        throw buildHttpError(statusCode, serverMessage);
      }
      throw buildHttpError(statusCode, serverMessage);
    }

    // 成功回應解析後的內容；讀取期間逾時計時器仍在計時
    let json: unknown;
    try {
      json = await response.json();
    } catch (error) {
      // 只有自己的計時器中止的讀取算逾時；內容壞掉、傳到一半斷線等其他例外原樣丟出。
      // 看中止訊號，不看例外的名稱：各瀏覽器中止讀取時丟出的例外不一定相同
      if (!controller.signal.aborted) throw error;
      lastError = new ApiError("請求逾時", "timeout", { cause: error });
      if (retryWhenOutcomeUncertain && attempt < MAX_RETRIES - 1) {
        await sleep(BACKOFF_BASE_MS * Math.pow(2, attempt));
        continue;
      }
      throw lastError;
    } finally {
      clearTimeout(timeoutId);
    }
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

/** fetch() 本身拋出的錯誤是否為 30 秒逾時（自己的計時器呼叫 abort 所造成的 AbortError）。 */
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

/** 回應是否帶有任務或打包的狀態（後端對失敗的任務或打包回 HTTP 500 並帶 status）。 */
function hasStatusField(payload: unknown): boolean {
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
