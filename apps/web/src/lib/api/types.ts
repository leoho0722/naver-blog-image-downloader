/** 畫面上的一張照片：由任務結果的照片網址整理而來。 */
export interface PhotoEntity {
  /** 照片在任務結果裡的位置（從 0 起算），以字串表示。 */
  id: string;
  /** 照片的網址。 */
  url: string;
  /** 下載時使用的檔名，前面加上照片的順序（例如 1_photo.jpg）。 */
  filename: string;
  /** 照片的寬度（像素）；不知道時沒有這個欄位。 */
  width?: number;
  /** 照片的高度（像素）；不知道時沒有這個欄位。 */
  height?: number;
}

/** 任務完成時後端回傳的擷取結果。 */
export interface PhotoDownloadResponse {
  /** 文章裡找到的照片總數（成功加失敗）。 */
  total_images: number;
  /** 成功取得網址的照片數。 */
  successful_downloads: number;
  /** 讀不到可用網址的照片數。 */
  failure_downloads: number;
  /** 成功取得的照片網址，依文章裡的順序排列。 */
  image_urls: string[];
  /** 擷取過程中的錯誤訊息。 */
  errors: string[];
  /** 擷取花費的時間（秒）。 */
  elapsed_time: number;
}

/** 任務的狀態：處理中、已完成或已失敗。 */
export type JobStatus = "processing" | "completed" | "failed";

/** 查詢任務進度（GET /api/jobs/{job_id}）的回應。 */
export interface JobStatusResponse {
  /** 任務編號。 */
  job_id: string;
  /** 任務目前的狀態：處理中、已完成或已失敗。 */
  status: JobStatus;
  /** 任務的結果；處理中時沒有，失敗時可能只帶 errors 而沒有照片。 */
  result?: PhotoDownloadResponse;
  /**
   * 任務失敗時，後端以頂層欄位回報的失敗原因（語言由後端決定）。
   * 只有後端用頂層字串回報失敗時才會有；失敗原因放在 result.errors 時沒有這個欄位。
   */
  error?: string;
}

/** 打包的狀態：處理中、已完成或已失敗。 */
export type PackageStatus = "processing" | "completed" | "failed";

/** 建立打包（POST /api/packages）與查詢打包進度（GET /api/packages/{package_id}）的回應。 */
export interface PackageResponse {
  /** 打包編號。 */
  package_id: string;
  /** 打包目前的狀態。 */
  status: PackageStatus;
  /** 打包完成後的 ZIP 下載網址；還沒完成時沒有。 */
  download_url?: string;
  /** ZIP 裡的照片數；還沒完成時沒有。 */
  file_count?: number;
  /** ZIP 的大小（位元組）；還沒完成時沒有。 */
  file_size?: number;
  /** 打包失敗的原因；沒有失敗時沒有。 */
  error?: string;
}

/** 一次擷取完成後，畫面要用的結果。 */
export interface FetchResult {
  /** 擷取到的照片。 */
  photos: PhotoEntity[];
  /** 由文章網址算出的識別碼（SHA-256 的前 16 個十六進位字元），用在相簿頁的網址。 */
  blogId: string;
  /** 正規化之後的文章網址。 */
  blogUrl: string;
  /** 文章裡找到的照片總數（成功加失敗）。 */
  totalImages: number;
  /** 讀不到可用網址的照片數。 */
  failureDownloads: number;
}
