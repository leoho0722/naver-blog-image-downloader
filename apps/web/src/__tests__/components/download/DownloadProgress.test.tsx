import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import DownloadProgress from "../../../components/download/DownloadProgress";
import en from "../../../lib/i18n/messages/en.json";
import ja from "../../../lib/i18n/messages/ja.json";
import type * as DownloadStoreModule from "../../../lib/stores/use-download-store";
import {
  useDownloadStore,
  type DownloadError,
  type DownloadPhase,
} from "../../../lib/stores/use-download-store";
import { forceCloseByEscape, pressEscapeOn } from "../../test-utils/dialog";

/** 模擬 react-i18next 時用的設定；各測試可以直接改它 */
const mockI18n = vi.hoisted(() => ({
  // 目前模擬的語系；null 表示直接回傳翻譯鍵名（多數測試只關心畫面用了哪個翻譯鍵）
  locale: null as "en" | "ja" | null,
}));

vi.mock("react-i18next", () => ({
  useTranslation: () => ({
    t: (key: string, options?: Record<string, unknown>) => {
      // 指定了語系：回傳該語系的真實翻譯，用來確認畫面顯示的是對應語系的文字
      if (mockI18n.locale) {
        const translated = LOCALE_MESSAGES[mockI18n.locale][key];
        if (typeof translated === "string") return translated;
      }
      return options && "count" in options
        ? `${key}:${String(options.count)}`
        : key;
    },
  }),
}));

/** 元件從下載 store 讀到的狀態；每個測試在渲染前設定 */
let mockState: {
  /** 目前的下載階段 */
  downloadPhase: DownloadPhase;
  /** 打包失敗時的錯誤；沒有錯誤時是 null */
  error: DownloadError | null;
  /** 打包完成時的檔案數 */
  fileCount: number;
};

vi.mock("../../../lib/stores/use-download-store", async (importOriginal) => {
  const actual = await importOriginal<typeof DownloadStoreModule>();
  return {
    ...actual,
    // 元件讀到的是 mockState；getState 仍指向真正的 store，讓測試可以驅動真實的打包流程
    useDownloadStore: Object.assign(() => mockState, {
      getState: actual.useDownloadStore.getState,
    }),
  };
});

/** 英文與日文的真實翻譯，用在指定語系的測試。 */
const LOCALE_MESSAGES: Record<"en" | "ja", Record<string, unknown>> = {
  en,
  ja,
};

/** 瀏覽器在網路錯誤時丟出的原文，畫面上不應該出現。 */
const BROWSER_NETWORK_ERROR_TEXT = "Failed to fetch";

/** 測試中打包任務的編號。 */
const PACKAGE_ID = "pkg-1";

/** 打包請求與狀態查詢回「還在處理中」的回應內容。 */
const PROCESSING_BODY = { package_id: PACKAGE_ID, status: "processing" };

/** 打包完成後的 ZIP 下載網址。 */
const DOWNLOAD_URL = "https://download.example/package.zip";

/** 打包完成時回報的照片張數。 */
const PACKAGED_COUNT = 12;

/** 打包完成時狀態查詢的回應內容：帶下載網址與照片張數。 */
const COMPLETED_BODY = {
  package_id: PACKAGE_ID,
  status: "completed",
  download_url: DOWNLOAD_URL,
  file_count: PACKAGED_COUNT,
};

/** 後端在打包失敗時回報的說明（語言由後端決定）。 */
const PACKAGING_FAILED_MESSAGE = "原始任務不存在或無結果";

/** 打包失敗時狀態查詢的回應內容：帶後端的失敗說明。 */
const FAILED_BODY = {
  package_id: PACKAGE_ID,
  status: "failed",
  error: PACKAGING_FAILED_MESSAGE,
};

/** 輪詢打包狀態的間隔（毫秒），與 store 的設定一致。 */
const POLL_INTERVAL_MS = 3000;

/** 輪詢次數上限，與 store 的設定一致。 */
const MAX_POLL_ATTEMPTS = 200;

/** 替身 location 一開始的網址；沒有被導向時 href 應該一直維持這個值。 */
const INITIAL_HREF = "";

/** 重設後的舊回應帶的後端失敗說明；重設後的畫面不該出現這段文字。 */
const STALE_FAILURE_MESSAGE = "重設前的舊打包失敗說明";

/** 重設後 store 預期的狀態：每個欄位都回到初始值。 */
const RESET_DOWNLOAD_STATE = {
  /** 打包任務編號：沒有進行中的任務。 */
  packageId: null,
  /** 打包階段：閒置。 */
  downloadPhase: "idle",
  /** 下載網址：沒有。 */
  downloadUrl: null,
  /** 錯誤內容：沒有。 */
  error: null,
  /** 照片張數：0。 */
  fileCount: 0,
};

/** 「打包失敗」視窗的一種錯誤內容與預期顯示的文字（翻譯以鍵名代替）。 */
interface ErrorCase {
  /** 情況名稱，同時是測試案例名稱的一部分。 */
  name: string;
  /** store 保存的錯誤內容。 */
  error: DownloadError | null;
  /** 視窗預期顯示的文字。 */
  expectedText: string;
}

/** 錯誤內容的三種形態：有後端字串、只有翻譯鍵、兩者都沒有。 */
const ERROR_CASES: ErrorCase[] = [
  {
    name: "有後端字串時顯示字串",
    error: { message: "後端說明" },
    expectedText: "後端說明",
  },
  {
    name: "沒有後端字串時依翻譯鍵顯示",
    error: { key: "packagingTimeout" },
    expectedText: "packagingTimeout",
  },
  {
    name: "字串與翻譯鍵都沒有時退回 packagingFailed",
    error: null,
    expectedText: "packagingFailed",
  },
];

/** 把真實 store 目前的狀態複製給畫面使用的 mockState。 */
function showRealStoreState() {
  const { downloadPhase, error, fileCount } = useDownloadStore.getState();
  mockState = { downloadPhase, error, fileCount };
}

/** 模擬打包 API 回應 HTTP 200，內容為指定的資料。 */
function packageResponse(body: Record<string, unknown>): Response {
  return new Response(JSON.stringify(body), { status: 200 });
}

/** 預設的假 fetch：多出來的請求一律失敗，讓「輪詢沒有停止」能被次數斷言抓到。 */
function rejectUnexpectedRequest(): Promise<Response> {
  return Promise.reject(new Error("輪詢應該已經停止，不該再有請求"));
}

/** 可以由測試決定「何時」才回應的假請求。 */
interface DeferredFetch {
  /** 交給假 fetch 回傳的 Promise；在 respond 被呼叫之前一直處於等待中。 */
  promise: Promise<Response>;
  /** 放行這個請求，讓它回應指定的內容。 */
  respond: (response: Response) => void;
}

/** 建立一個要等測試放行才會回應的假請求，用來模擬「回應還在路上」。 */
function deferFetch(): DeferredFetch {
  let respond!: (response: Response) => void;
  const promise = new Promise<Response>((resolve) => {
    respond = resolve;
  });
  return { promise, respond };
}

/** 模擬後端回 HTTP 400 並帶失敗說明（不會被自動重送，錯誤會直接寫進 store）。 */
function staleFailureResponse(): Response {
  return new Response(JSON.stringify({ error: STALE_FAILURE_MESSAGE }), {
    status: 400,
  });
}

/** 取得畫面上的打包進度對話框 */
function getDialog() {
  return screen.getByRole("dialog") as HTMLDialogElement;
}

afterEach(() => {
  vi.useRealTimers();
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
  useDownloadStore.getState().reset();
  mockI18n.locale = null;
});

describe("DownloadProgress", () => {
  beforeEach(() => {
    mockState = { downloadPhase: "packaging", error: null, fileCount: 0 };
  });

  // spectra-scenario: web-download-flow / Show packaging progress
  it("打包中顯示以標題命名、不確定進度的原生 <progress>", () => {
    render(<DownloadProgress onClose={vi.fn()} />);

    const dialog = getDialog();
    expect(dialog.tagName).toBe("DIALOG");
    expect(dialog).toHaveAttribute("open");
    expect(screen.getByRole("dialog", { name: "packaging" })).toBe(dialog);

    const progress = screen.getByRole("progressbar", { name: "packaging" });
    expect(progress.tagName).toBe("PROGRESS");
    expect(progress).not.toHaveAttribute("value");
  });

  // spectra-scenario: web-download-flow / Escape is ignored while packaging
  it("打包中按 Esc 不會關閉，也不接受原生關閉請求", () => {
    const onClose = vi.fn();
    render(<DownloadProgress onClose={onClose} />);

    const dialog = getDialog();
    expect(dialog).toHaveAttribute("closedby", "none");

    pressEscapeOn(dialog);

    expect(dialog).toHaveAttribute("open");
    expect(onClose).not.toHaveBeenCalled();
  });

  // spectra-scenario: web-download-flow / 打包中連按 Escape 不會中斷打包
  it("打包中即使瀏覽器強制關閉對話框，也會立刻重新打開，不通知 onClose", () => {
    const onClose = vi.fn();
    const { rerender } = render(<DownloadProgress onClose={onClose} />);
    const dialog = getDialog();

    forceCloseByEscape(dialog);
    forceCloseByEscape(dialog);

    expect(dialog).toHaveAttribute("open");
    expect(onClose).not.toHaveBeenCalled();

    // 打包結束後同樣的關閉就會真的關掉，並通知一次
    mockState = { downloadPhase: "completed", error: null, fileCount: 1 };
    rerender(<DownloadProgress onClose={onClose} />);
    forceCloseByEscape(dialog);

    expect(dialog).not.toHaveAttribute("open");
    expect(onClose).toHaveBeenCalledTimes(1);
  });

  // spectra-scenario: web-download-flow / Completion triggers the download and shows a summary
  it("打包完成後，在播報區顯示 12 張照片的成功摘要與確定按鈕", async () => {
    const onClose = vi.fn();
    const { rerender } = render(<DownloadProgress onClose={onClose} />);
    const status = screen.getByRole("status");

    mockState = { downloadPhase: "completed", error: null, fileCount: 12 };
    rerender(<DownloadProgress onClose={onClose} />);

    // 播報區是同一個元素，內容換成結果，螢幕報讀器才會唸出來
    expect(screen.getByRole("status")).toBe(status);
    expect(status).toHaveTextContent("packagingDone");
    expect(status).toHaveTextContent("packagingComplete:12");
    expect(getDialog()).toHaveAttribute("closedby", "closerequest");

    await userEvent.click(screen.getByRole("button", { name: "commonOk" }));
    expect(onClose).toHaveBeenCalledTimes(1);
  });

  // spectra-scenario: web-download-flow / Show error with close button
  it.each(ERROR_CASES)(
    "打包失敗時在播報區顯示錯誤訊息與關閉按鈕：$name",
    ({ error, expectedText }) => {
      mockState = { downloadPhase: "error", error, fileCount: 0 };
      render(<DownloadProgress onClose={vi.fn()} />);

      expect(screen.getByRole("status")).toHaveTextContent(expectedText);
      expect(
        screen.getByRole("button", { name: "viewerClose" }),
      ).toBeInTheDocument();
    },
  );

  // spectra-scenario: web-download-flow / Escape closes after completion or failure
  it.each(["completed", "error"] as const)(
    "%s 狀態下按 Esc 會關閉並通知 onClose",
    (phase) => {
      mockState = { downloadPhase: phase, error: null, fileCount: 3 };
      const onClose = vi.fn();
      render(<DownloadProgress onClose={onClose} />);
      // 關閉後的對話框會從無障礙樹中隱藏，先取得元素再按 Esc
      const dialog = getDialog();

      pressEscapeOn(dialog);

      expect(dialog).not.toHaveAttribute("open");
      expect(onClose).toHaveBeenCalledTimes(1);
    },
  );
});

describe("DownloadProgress 錯誤訊息套用多語系", () => {
  // spectra-scenario: web-download-flow / Show a localized packaging network error
  it("英文語系下打包請求網路失敗時，視窗顯示 errorNetworkError 的英文，不出現 Failed to fetch", async () => {
    mockI18n.locale = "en";
    vi.spyOn(globalThis, "fetch").mockRejectedValue(
      new TypeError(BROWSER_NETWORK_ERROR_TEXT),
    );

    await useDownloadStore.getState().startPackaging("job-1");
    showRealStoreState();
    render(<DownloadProgress onClose={vi.fn()} />);

    // store 只留翻譯鍵，不帶瀏覽器原文
    expect(useDownloadStore.getState().error).toStrictEqual({
      key: "errorNetworkError",
    });
    const status = screen.getByRole("status");
    expect(status).toHaveTextContent(en.errorNetworkError);
    expect(status).not.toHaveTextContent(BROWSER_NETWORK_ERROR_TEXT);
  });

  // spectra-scenario: web-download-flow / Localize the packaging timeout
  // spectra-scenario: web-download-flow / Packaging times out
  it("日文語系下輪詢 200 次用完時，視窗顯示 packagingTimeout 的日文", async () => {
    mockI18n.locale = "ja";
    vi.useFakeTimers();
    // 每次都回「處理中」，輪詢永遠不會完成
    const fetchSpy = vi
      .spyOn(globalThis, "fetch")
      .mockImplementation(() =>
        Promise.resolve(
          new Response(JSON.stringify(PROCESSING_BODY), { status: 200 }),
        ),
      );

    const packaging = useDownloadStore.getState().startPackaging("job-1");
    await vi.advanceTimersByTimeAsync(POLL_INTERVAL_MS * MAX_POLL_ATTEMPTS);
    await packaging;
    vi.useRealTimers();

    // 1 次打包請求 + 200 次狀態查詢
    expect(fetchSpy).toHaveBeenCalledTimes(1 + MAX_POLL_ATTEMPTS);
    expect(useDownloadStore.getState().error).toStrictEqual({
      key: "packagingTimeout",
    });
    showRealStoreState();
    render(<DownloadProgress onClose={vi.fn()} />);

    expect(screen.getByRole("status")).toHaveTextContent(ja.packagingTimeout);
  });
});

describe("打包輪詢流程的既有情境", () => {
  // spectra-scenario: web-download-flow / Packaging completes successfully
  it("打包狀態從處理中變成完成後停止輪詢，並取得下載網址", async () => {
    vi.useFakeTimers();
    // 完成時 store 會把 window.location.href 指向下載網址；用替身攔住，避免 jsdom 真的導航
    const fakeLocation = { href: "" };
    vi.stubGlobal("location", fakeLocation);
    // 依序回應：打包請求（處理中）、第一次狀態查詢（處理中）、第二次狀態查詢（完成）
    const fetchSpy = vi
      .spyOn(globalThis, "fetch")
      .mockResolvedValueOnce(packageResponse(PROCESSING_BODY))
      .mockResolvedValueOnce(packageResponse(PROCESSING_BODY))
      .mockResolvedValueOnce(packageResponse(COMPLETED_BODY))
      .mockImplementation(rejectUnexpectedRequest);

    const packaging = useDownloadStore.getState().startPackaging("job-1");
    await vi.advanceTimersByTimeAsync(POLL_INTERVAL_MS * 2);
    await packaging;
    // 完成後再推進很久，確認輪詢已經停止、沒有新的請求
    await vi.advanceTimersByTimeAsync(POLL_INTERVAL_MS * 10);
    vi.useRealTimers();
    vi.unstubAllGlobals();

    // 1 次打包請求 + 2 次狀態查詢，之後不再有請求
    expect(fetchSpy).toHaveBeenCalledTimes(3);
    const state = useDownloadStore.getState();
    expect(state.downloadPhase).toBe("completed");
    expect(state.downloadUrl).toBe(DOWNLOAD_URL);
    expect(state.fileCount).toBe(PACKAGED_COUNT);
    expect(state.error).toBeNull();
    expect(fakeLocation.href).toBe(DOWNLOAD_URL);

    showRealStoreState();
    render(<DownloadProgress onClose={vi.fn()} />);
    expect(screen.getByRole("status")).toHaveTextContent(
      `packagingComplete:${PACKAGED_COUNT}`,
    );
  });

  // spectra-scenario: web-download-flow / Packaging fails
  it("打包狀態變成失敗後停止輪詢，視窗顯示後端的失敗說明", async () => {
    vi.useFakeTimers();
    // 依序回應：打包請求（處理中）、第一次狀態查詢（失敗並帶說明）
    const fetchSpy = vi
      .spyOn(globalThis, "fetch")
      .mockResolvedValueOnce(packageResponse(PROCESSING_BODY))
      .mockResolvedValueOnce(packageResponse(FAILED_BODY))
      .mockImplementation(rejectUnexpectedRequest);

    const packaging = useDownloadStore.getState().startPackaging("job-1");
    await vi.advanceTimersByTimeAsync(POLL_INTERVAL_MS);
    await packaging;
    // 失敗後再推進很久，確認輪詢已經停止、沒有新的請求
    await vi.advanceTimersByTimeAsync(POLL_INTERVAL_MS * 10);
    vi.useRealTimers();

    // 1 次打包請求 + 1 次狀態查詢，之後不再有請求
    expect(fetchSpy).toHaveBeenCalledTimes(2);
    const state = useDownloadStore.getState();
    expect(state.downloadPhase).toBe("error");
    expect(state.error).toStrictEqual({ message: PACKAGING_FAILED_MESSAGE });

    showRealStoreState();
    render(<DownloadProgress onClose={vi.fn()} />);
    expect(screen.getByRole("status")).toHaveTextContent(
      PACKAGING_FAILED_MESSAGE,
    );
  });
});

describe("重設後作廢舊的打包回應", () => {
  /** 打包流程用的替身 location；舊回應若在重設後仍導向 ZIP，href 就會被改成下載網址。 */
  let fakeLocation: { href: string };

  beforeEach(() => {
    vi.useFakeTimers();
    // 完成時 store 會把 window.location.href 指向下載網址；用替身攔住，避免 jsdom 真的導航，
    // 也讓測試可以檢查「有沒有被導向」。計時器與替身由最上層的 afterEach 還原
    fakeLocation = { href: INITIAL_HREF };
    vi.stubGlobal("location", fakeLocation);
  });

  // spectra-scenario: web-download-flow / Ignore a superseded packaging run
  it("狀態查詢等待中被重設，之後回來的完成回應不寫入狀態也不導向", async () => {
    const statusQuery = deferFetch();
    // 依序回應：打包請求（處理中）、第一次狀態查詢（等到測試放行才回應）
    const fetchSpy = vi
      .spyOn(globalThis, "fetch")
      .mockResolvedValueOnce(packageResponse(PROCESSING_BODY))
      .mockReturnValueOnce(statusQuery.promise)
      .mockImplementation(rejectUnexpectedRequest);

    const packaging = useDownloadStore.getState().startPackaging("job-1");
    await vi.advanceTimersByTimeAsync(POLL_INTERVAL_MS);
    // 確認此時真的卡在第一次狀態查詢的等待中：已送出 2 次請求，打包任務編號也已寫入
    expect(fetchSpy).toHaveBeenCalledTimes(2);
    expect(useDownloadStore.getState().packageId).toBe(PACKAGE_ID);
    expect(useDownloadStore.getState().downloadPhase).toBe("packaging");

    // 使用者在回應回來前切換結果，圖庫頁會重設下載狀態
    useDownloadStore.getState().reset();
    // 舊的狀態查詢這時才回來，而且內容是「已完成」
    statusQuery.respond(packageResponse(COMPLETED_BODY));
    await packaging;
    // 再推進很久，確認沒有新的輪詢
    await vi.advanceTimersByTimeAsync(POLL_INTERVAL_MS * 10);

    expect(useDownloadStore.getState()).toMatchObject(RESET_DOWNLOAD_STATE);
    expect(fakeLocation.href).toBe(INITIAL_HREF);
    expect(fetchSpy).toHaveBeenCalledTimes(2);
  });

  // spectra-scenario: web-download-flow / Ignore a superseded packaging run
  it.each([
    { name: "處理中", body: PROCESSING_BODY },
    { name: "已完成", body: COMPLETED_BODY },
  ])(
    "打包請求等待中被重設，之後回來的「$name」回應不寫入狀態、不導向也不開始輪詢",
    async ({ body }) => {
      const packageRequest = deferFetch();
      // 打包請求要等測試放行才回應；多出來的請求一律失敗
      const fetchSpy = vi
        .spyOn(globalThis, "fetch")
        .mockReturnValueOnce(packageRequest.promise)
        .mockImplementation(rejectUnexpectedRequest);

      const packaging = useDownloadStore.getState().startPackaging("job-1");
      // 確認此時真的卡在打包請求的等待中：請求已送出，階段為打包中
      expect(fetchSpy).toHaveBeenCalledTimes(1);
      expect(useDownloadStore.getState().downloadPhase).toBe("packaging");

      useDownloadStore.getState().reset();
      packageRequest.respond(packageResponse(body));
      await packaging;
      // 再推進很久，確認沒有開始輪詢
      await vi.advanceTimersByTimeAsync(POLL_INTERVAL_MS * 10);

      expect(useDownloadStore.getState()).toMatchObject(RESET_DOWNLOAD_STATE);
      expect(fakeLocation.href).toBe(INITIAL_HREF);
      // 只有最初那 1 次打包請求，沒有任何狀態查詢
      expect(fetchSpy).toHaveBeenCalledTimes(1);
    },
  );

  // spectra-scenario: web-download-flow / Ignore a superseded packaging run
  it("打包請求等待中被重設，之後回來的失敗回應不寫入錯誤", async () => {
    const packageRequest = deferFetch();
    const fetchSpy = vi
      .spyOn(globalThis, "fetch")
      .mockReturnValueOnce(packageRequest.promise)
      .mockImplementation(rejectUnexpectedRequest);

    const packaging = useDownloadStore.getState().startPackaging("job-1");
    expect(fetchSpy).toHaveBeenCalledTimes(1);

    useDownloadStore.getState().reset();
    // 舊的打包請求這時才回來，而且是帶後端說明的失敗
    packageRequest.respond(staleFailureResponse());
    await packaging;

    expect(useDownloadStore.getState()).toMatchObject(RESET_DOWNLOAD_STATE);
    expect(fetchSpy).toHaveBeenCalledTimes(1);
  });

  // spectra-scenario: web-download-flow / Ignore a superseded packaging run
  it("狀態查詢等待中被重設，之後回來的失敗回應不寫入錯誤", async () => {
    const statusQuery = deferFetch();
    const fetchSpy = vi
      .spyOn(globalThis, "fetch")
      .mockResolvedValueOnce(packageResponse(PROCESSING_BODY))
      .mockReturnValueOnce(statusQuery.promise)
      .mockImplementation(rejectUnexpectedRequest);

    const packaging = useDownloadStore.getState().startPackaging("job-1");
    await vi.advanceTimersByTimeAsync(POLL_INTERVAL_MS);
    expect(fetchSpy).toHaveBeenCalledTimes(2);

    useDownloadStore.getState().reset();
    // 舊的狀態查詢這時才回來，而且是帶後端說明的失敗
    statusQuery.respond(staleFailureResponse());
    await packaging;
    await vi.advanceTimersByTimeAsync(POLL_INTERVAL_MS * 10);

    expect(useDownloadStore.getState()).toMatchObject(RESET_DOWNLOAD_STATE);
    expect(fetchSpy).toHaveBeenCalledTimes(2);
  });
});
