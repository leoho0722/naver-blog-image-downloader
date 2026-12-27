// 瀏覽器實測用的假 API：依文章編號決定情境，不連 AWS，也不讀 Naver。
// 只用 Node 內建模組；由 web-env.sh 在容器裡啟動，不會進到網站的建置結果。
import { createServer } from "node:http";

/** 假 API 監聽的連接埠。 */
const PORT = 4174;

/** 假 API 對瀏覽器的網址，用來組照片與 ZIP 的網址。 */
const ORIGIN = `http://localhost:${PORT}`;

/** 文章編號對應的情境；不在表裡的編號一律當成 1。說明見 SKILL.md 的情境表。 */
const SCENARIOS = {
  1: { photos: 12 },
  2: { photos: 120 },
  3: { photos: 10, failures: 2 },
  4: { jobError: "找不到這篇文章，請確認網址是否正確。" },
  5: { submitStatus: 500 },
  6: { submitStatus: 503 },
  7: { neverFinishes: true },
  8: { photos: 12, packageError: "照片打包失敗，請稍後再試。" },
  9: { photos: 0 },
  10: { photos: 12, brokenImages: true },
};

/** 沒有任何檔案的合法 ZIP（只有 22 位元組的結尾紀錄）。 */
const EMPTY_ZIP = Buffer.from(`504b0506${"00".repeat(18)}`, "hex");

/** 每個任務與打包編號被查詢過幾次；第一次回報處理中，之後才完成。 */
const pollCounts = new Map();

/** 取得編號（job-<情境>-<序號>）對應的情境。 */
function scenarioOf(identifier) {
  return SCENARIOS[identifier.split("-")[1]] ?? SCENARIOS[1];
}

/** 這個編號是不是第一次被查詢。 */
function isFirstPoll(identifier) {
  const count = (pollCounts.get(identifier) ?? 0) + 1;
  pollCounts.set(identifier, count);
  return count === 1;
}

/** 組出任務完成時的結果，欄位和 apps/web/src/lib/api/types.ts 的 PhotoDownloadResponse 相同。 */
function resultOf({ photos, failures = 0, brokenImages = false }) {
  const folder = brokenImages ? "missing" : "images";
  return {
    total_images: photos + failures,
    successful_downloads: photos,
    failure_downloads: failures,
    image_urls: Array.from(
      { length: photos },
      (_, index) => `${ORIGIN}/${folder}/photo-${index + 1}.svg?type=w966`,
    ),
    errors: [],
    elapsed_time: 1.2,
  };
}

/** 畫一張帶編號的圖，橫式與直式交錯，方便看出順序與裁切。 */
function imageOf(number) {
  const [width, height] = number % 2 === 0 ? [600, 900] : [900, 600];
  return `<svg xmlns="http://www.w3.org/2000/svg" width="${width}" height="${height}"><rect width="100%" height="100%" fill="hsl(${(number * 47) % 360} 45% 60%)"/><text x="50%" y="50%" font-size="220" fill="#fff" text-anchor="middle" dominant-baseline="central">${number}</text></svg>`;
}

/** 讀完請求內容並解析成物件；內容不是 JSON 時回傳空物件。 */
async function readBody(request) {
  let text = "";
  for await (const chunk of request) text += chunk;
  try {
    return JSON.parse(text);
  } catch {
    return {};
  }
}

let sequence = 0;

createServer(async (request, response) => {
  const { pathname } = new URL(request.url, ORIGIN);
  const send = (status, body, headers = {}) => {
    response.writeHead(status, {
      "Access-Control-Allow-Origin": "*",
      "Access-Control-Allow-Headers": "content-type,idempotency-key",
      "Cache-Control": "no-store",
      ...headers,
    });
    response.end(body);
    console.log(request.method, pathname, status);
  };
  const sendJson = (status, value) =>
    send(status, JSON.stringify(value), { "Content-Type": "application/json" });

  if (request.method === "OPTIONS") return send(204);

  if (
    request.method === "POST" &&
    ["/api/photos", "/api/photos/agent"].includes(pathname)
  ) {
    const { blog_url: blogUrl = "" } = await readBody(request);
    const articleNumber = Number(/(\d+)\/?$/.exec(blogUrl)?.[1]);
    const key = articleNumber in SCENARIOS ? articleNumber : 1;
    const { submitStatus } = SCENARIOS[key];
    if (submitStatus) return sendJson(submitStatus, {});
    return sendJson(202, { job_id: `job-${key}-${++sequence}` });
  }

  if (request.method === "POST" && pathname === "/api/packages") {
    const { job_id: jobId = "", indices } = await readBody(request);
    const count = indices?.length ?? scenarioOf(jobId).photos;
    const packageId = `package-${jobId.split("-")[1]}-${++sequence}-${count}`;
    return sendJson(202, { package_id: packageId, status: "processing" });
  }

  const [, area, kind, identifier = ""] = pathname.split("/");

  if (area === "api" && kind === "jobs") {
    const scenario = scenarioOf(identifier);
    if (isFirstPoll(identifier) || scenario.neverFinishes)
      return sendJson(200, { job_id: identifier, status: "processing" });
    if (scenario.jobError)
      return sendJson(200, {
        job_id: identifier,
        status: "failed",
        error: scenario.jobError,
      });
    return sendJson(200, {
      job_id: identifier,
      status: "completed",
      result: resultOf(scenario),
    });
  }

  if (area === "api" && kind === "packages") {
    const { packageError } = scenarioOf(identifier);
    if (isFirstPoll(identifier))
      return sendJson(200, { package_id: identifier, status: "processing" });
    if (packageError)
      return sendJson(200, {
        package_id: identifier,
        status: "failed",
        error: packageError,
      });
    return sendJson(200, {
      package_id: identifier,
      status: "completed",
      download_url: `${ORIGIN}/downloads/photos.zip`,
      file_count: Number(identifier.split("-")[3]),
      file_size: EMPTY_ZIP.length,
    });
  }

  if (area === "images")
    return send(200, imageOf(Number(/\d+/.exec(kind)?.[0] ?? 1)), {
      "Content-Type": "image/svg+xml",
    });

  if (pathname === "/downloads/photos.zip")
    return send(200, EMPTY_ZIP, {
      "Content-Type": "application/zip",
      "Content-Disposition": 'attachment; filename="photos.zip"',
    });

  return sendJson(404, {});
}).listen(PORT, "0.0.0.0", () => console.log(`假 API 已啟動：${ORIGIN}`));
