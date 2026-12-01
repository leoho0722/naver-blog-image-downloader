import { apiPost, IDEMPOTENCY_KEY_HEADER } from "./client";
import type { JobStatusResponse, PackageResponse } from "./types";

const ENDPOINT = "/api/photos";

export async function submitJob(blogUrl: string): Promise<string> {
  // 提交會建立新任務，沒有鍵也不是唯讀請求，所以網路錯誤或逾時時不自動重送
  const data = await apiPost<{ job_id: string }>(ENDPOINT, {
    action: "download",
    blog_url: blogUrl,
  });
  return data.job_id;
}

export async function submitAiPhotoJob(blogUrl: string): Promise<string> {
  const idempotencyKey = crypto.randomUUID();
  const data = await apiPost<{ job_id: string }>(
    `${ENDPOINT}/agent`,
    { blog_url: blogUrl },
    // 帶上這把鍵，apiPost 在網路錯誤或逾時後會用同一把鍵自動重試，不會產生第二個任務
    { headers: { [IDEMPOTENCY_KEY_HEADER]: idempotencyKey } },
  );
  return data.job_id;
}

export async function checkJobStatus(
  jobId: string,
): Promise<JobStatusResponse> {
  return apiPost<JobStatusResponse>(
    ENDPOINT,
    {
      action: "status",
      job_id: jobId,
    },
    // 查詢任務進度不會改變伺服器狀態，遇到網路錯誤或逾時可以安全地自動重送
    { readOnly: true },
  );
}

export async function requestPackage(
  jobId: string,
  indices?: number[],
): Promise<PackageResponse> {
  const body: Record<string, unknown> = {
    action: "package",
    job_id: jobId,
  };
  if (indices !== undefined) {
    body.indices = indices;
  }
  // 打包會建立新的打包工作，不是唯讀請求，所以網路錯誤或逾時時不自動重送
  return apiPost<PackageResponse>(ENDPOINT, body);
}

export async function checkPackageStatus(
  packageId: string,
): Promise<PackageResponse> {
  return apiPost<PackageResponse>(
    ENDPOINT,
    {
      action: "package_status",
      package_id: packageId,
    },
    // 查詢打包進度不會改變伺服器狀態，遇到網路錯誤或逾時可以安全地自動重送
    { readOnly: true },
  );
}
