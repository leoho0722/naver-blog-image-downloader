/**
 * 擷取照片與打包下載用的五個請求函式。每個函式對應的路由與負責回應的服務如下：
 *
 * - submitJob：POST /api/photos，由任務服務建立一般任務。
 * - submitAiPhotoJob：POST /api/photos/agent，由 Go 函式建立 AI 任務。
 * - checkJobStatus：GET /api/jobs/{job_id}，由任務服務回報任務進度。
 * - requestPackage：POST /api/packages，由打包服務建立打包工作。
 * - checkPackageStatus：GET /api/packages/{package_id}，由打包服務回報打包進度。
 *
 * 兩個 POST 提交與打包請求都會建立東西：提交帶 Idempotency-Key，結果不確定時以同一把鍵重送；
 * 打包請求不帶鍵，只送一次。兩個 GET 查詢不會改變伺服器狀態，結果不確定時一律自動重送。
 */
import { ApiError, apiGet, apiPost, IDEMPOTENCY_KEY_HEADER } from "./client";
import type { JobStatusResponse, PackageResponse } from "./types";

/** 提交一般任務的路徑，由任務服務處理。 */
const PHOTOS_PATH = "/api/photos";

/** 提交 AI 任務的路徑，由 Go 函式處理。 */
const AI_PHOTOS_PATH = "/api/photos/agent";

/** 查詢任務進度的路徑前綴，後面要接上編碼過的任務編號，由任務服務處理。 */
const JOBS_PATH = "/api/jobs";

/** 建立打包的路徑，同時是查詢打包進度的路徑前綴（後面接上編碼過的打包編號），由打包服務處理。 */
const PACKAGES_PATH = "/api/packages";

/**
 * 把識別碼編碼成網址路徑的一段。
 *
 * 空字串、`.` 與 `..` 要直接丟錯，不能靠編碼處理，因為放進路徑之後會指到別的路徑：
 * 空字串讓那一段路徑空白；encodeURIComponent 不會動 `.`，而瀏覽器把 `.` 與 `..`
 * （包括編碼後的 `%2E`）當成同一層或上一層路徑。
 * 識別碼都由後端產生（UUID），正常不會遇到。
 * @param identifier 任務編號或打包編號。
 */
function encodePathSegment(identifier: string): string {
  if (identifier === "" || identifier === "." || identifier === "..") {
    throw new ApiError("識別碼不能是空字串、. 或 ..", "other");
  }
  return encodeURIComponent(identifier);
}

/**
 * 提交文章網址，建立一般任務並回傳任務編號。
 * 每次呼叫都產生一把新的 Idempotency-Key，網路錯誤、逾時或 HTTP 502、503、504 時，
 * apiPost 會用同一把鍵重送；之後使用者再次主動送出，則是另一次呼叫、另一把鍵。
 * 任務服務以這把鍵當任務編號（後端 3.0.0 起，#69），同一把鍵的重送不會再建立第二個一般任務。
 * @param blogUrl 已經檢查過、整理過的文章網址。
 */
export async function submitJob(blogUrl: string): Promise<string> {
  const idempotencyKey = crypto.randomUUID();
  const data = await apiPost<{ job_id: string }>(
    PHOTOS_PATH,
    { blog_url: blogUrl },
    // 帶上這把鍵，apiPost 在結果不確定時會用同一把鍵自動重送
    { headers: { [IDEMPOTENCY_KEY_HEADER]: idempotencyKey } },
  );
  return data.job_id;
}

/**
 * 提交文章網址，建立 AI 任務並回傳任務編號。
 * 每次呼叫都產生一把新的 Idempotency-Key，Go 函式依這把鍵去重，同一把鍵的重送不會再開第二個任務。
 * @param blogUrl 已經檢查過、整理過的文章網址。
 */
export async function submitAiPhotoJob(blogUrl: string): Promise<string> {
  const idempotencyKey = crypto.randomUUID();
  const data = await apiPost<{ job_id: string }>(
    AI_PHOTOS_PATH,
    { blog_url: blogUrl },
    // 帶上這把鍵，apiPost 在網路錯誤或逾時後會用同一把鍵自動重試，不會產生第二個任務
    { headers: { [IDEMPOTENCY_KEY_HEADER]: idempotencyKey } },
  );
  return data.job_id;
}

/**
 * 查詢任務的進度與結果。這是唯讀的 GET 請求，沒有請求內容也不帶任何請求標頭，
 * 遇到網路錯誤、逾時或 HTTP 502、503、504 時會自動重送。
 * @param jobId 任務編號；放進路徑前會先編碼。
 */
export async function checkJobStatus(
  jobId: string,
): Promise<JobStatusResponse> {
  return apiGet<JobStatusResponse>(`${JOBS_PATH}/${encodePathSegment(jobId)}`);
}

/**
 * 請求打包照片，回傳打包工作的狀態。
 * 每次請求都可能建立新的打包工作，所以不帶 Idempotency-Key，網路錯誤、逾時或 HTTP 502、503、504 時只送一次。
 * @param jobId 要打包的任務編號。
 * @param indices 要打包的照片序號；沒給就打包全部，請求內容也不會有 indices 欄位。
 */
export async function requestPackage(
  jobId: string,
  indices?: number[],
): Promise<PackageResponse> {
  const body: Record<string, unknown> = { job_id: jobId };
  if (indices !== undefined) {
    body.indices = indices;
  }
  return apiPost<PackageResponse>(PACKAGES_PATH, body);
}

/**
 * 查詢打包的進度與結果。這是唯讀的 GET 請求，沒有請求內容也不帶任何請求標頭，
 * 遇到網路錯誤、逾時或 HTTP 502、503、504 時會自動重送。
 * @param packageId 打包編號；放進路徑前會先編碼。
 */
export async function checkPackageStatus(
  packageId: string,
): Promise<PackageResponse> {
  return apiGet<PackageResponse>(
    `${PACKAGES_PATH}/${encodePathSegment(packageId)}`,
  );
}
