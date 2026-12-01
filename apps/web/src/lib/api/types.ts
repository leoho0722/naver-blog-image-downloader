export interface PhotoEntity {
  id: string;
  url: string;
  filename: string;
  width?: number;
  height?: number;
}

export interface PhotoDownloadResponse {
  total_images: number;
  successful_downloads: number;
  failure_downloads: number;
  image_urls: string[];
  errors: string[];
  elapsed_time: number;
}

export type JobStatus = "processing" | "completed" | "failed";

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

export type PackageStatus = "processing" | "completed" | "failed";

export interface PackageResponse {
  package_id: string;
  status: PackageStatus;
  download_url?: string;
  file_count?: number;
  file_size?: number;
  error?: string;
}

export interface FetchResult {
  photos: PhotoEntity[];
  blogId: string;
  blogUrl: string;
  totalImages: number;
  failureDownloads: number;
}
