import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

beforeEach(() => {
  // API 設定在載入模組時就決定，每個案例都要重新載入
  vi.resetModules();
});

afterEach(() => {
  vi.unstubAllEnvs();
  vi.unstubAllGlobals();
});

describe("API 位址的設定", () => {
  // spectra-scenario: web-app-foundation / API client uses environment variables
  // spectra-scenario: web-app-foundation / API client uses environment variables / API 位址的組合
  it.each([
    {
      baseUrl: "https://example.com",
      stage: "prod",
      expected: "https://example.com/prod/api/photos",
    },
    {
      baseUrl: "https://example.com",
      stage: undefined,
      expected: "https://example.com/api/photos",
    },
    { baseUrl: "/", stage: undefined, expected: "/api/photos" },
    // 從 .env.example 複製的 .env 會把選填的 stage 留空，要和沒有設定一樣
    { baseUrl: "/", stage: "", expected: "/api/photos" },
  ])(
    "VITE_API_BASE_URL=$baseUrl、VITE_API_STAGE=$stage 時，擷取請求送到 $expected",
    async ({ baseUrl, stage, expected }) => {
      vi.stubEnv("VITE_API_BASE_URL", baseUrl);
      vi.stubEnv("VITE_API_STAGE", stage);
      const mockFetch = vi
        .fn<typeof fetch>()
        .mockResolvedValue(Response.json({ job_id: "job-001" }));
      vi.stubGlobal("fetch", mockFetch);

      const { submitJob } = await import("../../../lib/api/photos");
      await submitJob("https://blog.naver.com/user/12345");

      expect(mockFetch.mock.calls.map(([url]) => url)).toEqual([expected]);
    },
  );

  // spectra-scenario: web-app-foundation / 缺少 API 位址
  it.each([undefined, ""])(
    "VITE_API_BASE_URL 是 %o 時丟出指出它的錯誤",
    async (baseUrl) => {
      vi.stubEnv("VITE_API_BASE_URL", baseUrl);
      vi.stubEnv("VITE_API_STAGE", "prod");

      await expect(import("../../../lib/config/api")).rejects.toThrow(
        "VITE_API_BASE_URL",
      );
    },
  );
});
