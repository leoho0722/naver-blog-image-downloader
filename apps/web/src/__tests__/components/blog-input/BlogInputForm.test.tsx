import { act, fireEvent, render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import BlogInputForm from "../../../components/blog-input/BlogInputForm";
import FetchProgress from "../../../components/blog-input/FetchProgress";
import { API_BASE_URL } from "../../../lib/config/api";
import en from "../../../lib/i18n/messages/en.json";
import zhTW from "../../../lib/i18n/messages/zh-TW.json";
import {
  useBlogInputStore,
  type FetchError,
} from "../../../lib/stores/use-blog-input-store";

/** 模擬 react-i18next 時用的設定：目前語系、要不要改讀真實翻譯，以及各語系的翻譯；各測試可以直接改它 */
const mockI18n = vi.hoisted(() => ({
  // 目前模擬的語系
  locale: "zh-TW" as "zh-TW" | "en" | "ja" | "ko",
  // 為 true 且語系是 en 時，labels 沒列出的鍵改讀 en.json 的真實英文翻譯，
  // 專門用來驗證錯誤訊息顯示的是英文翻譯；預設 false，其他測試仍直接回傳鍵名
  useRealEnglishMessages: false,
  // 為 true 且語系是 zh-TW 時，labels 沒列出的鍵改讀 zh-TW.json 的真實正體中文翻譯，
  // 專門用來驗證首頁網址的錯誤訊息顯示的是 zh-TW.json 的文字；預設 false，其他測試仍直接回傳鍵名
  useRealTraditionalChineseMessages: false,
  // 各語系的翻譯；沒列出的鍵直接回傳鍵名（useRealEnglishMessages 為 true 時 en 例外，
  // useRealTraditionalChineseMessages 為 true 時 zh-TW 例外）。
  // 只有 en 另外提供兩個按鈕的文字，專門用來驗證語系切換時按鈕文字會更新，
  // 其他測試仍用鍵名（例如 blogInputPaste）查詢按鈕
  labels: {
    "zh-TW": {
      blogInputUrlLabel: "Naver Blog 文章網址",
      blogInputAiPhotoParser: "使用 AI 解析",
    },
    en: {
      blogInputUrlLabel: "Naver Blog post URL",
      blogInputAiPhotoParser: "Use AI photo extraction",
      blogInputPaste: "Paste",
      blogInputFetchButton: "Fetch photos",
    },
    ja: {
      blogInputUrlLabel: "Naver Blog の記事 URL",
      blogInputAiPhotoParser: "AIで写真を解析",
    },
    ko: {
      blogInputUrlLabel: "Naver Blog 게시물 URL",
      blogInputAiPhotoParser: "AI로 사진 분석",
    },
  },
}));

vi.mock("react-i18next", () => ({
  useTranslation: () => ({
    t: (key: string) => {
      const labels: Record<string, string> = mockI18n.labels[mockI18n.locale];
      const label = labels[key];
      if (label !== undefined) return label;
      // 指定改讀真實英文翻譯時，labels 沒列出的鍵回傳 en.json 的英文值
      if (mockI18n.useRealEnglishMessages && mockI18n.locale === "en") {
        const english = (en as Record<string, unknown>)[key];
        if (typeof english === "string") return english;
      }
      // 指定改讀真實正體中文翻譯時，labels 沒列出的鍵回傳 zh-TW.json 的值
      if (
        mockI18n.useRealTraditionalChineseMessages &&
        mockI18n.locale === "zh-TW"
      ) {
        const traditionalChinese = (zhTW as Record<string, unknown>)[key];
        if (typeof traditionalChinese === "string") return traditionalChinese;
      }
      return key;
    },
  }),
}));

afterEach(() => {
  vi.useRealTimers();
  vi.unstubAllGlobals();
  vi.unstubAllEnvs();
  mockI18n.locale = "zh-TW";
  mockI18n.useRealEnglishMessages = false;
  mockI18n.useRealTraditionalChineseMessages = false;
});

/** 測試用的文章網址（與規格範例相同） */
const ARTICLE_URL = "https://blog.naver.com/user/12345";

/** 一般任務（Python 解析）提交的 API 路徑（相對於 API_BASE_URL） */
const PYTHON_ROUTE = "/api/photos";

/** 查詢任務狀態的 API 路徑前綴（相對於 API_BASE_URL），後面接任務編號 */
const JOB_STATUS_ROUTE = "/api/jobs";

/** 瀏覽器在網路錯誤時丟出的原文，畫面上不應該出現 */
const BROWSER_NETWORK_ERROR_TEXT = "Failed to fetch";

/** 後端回報的錯誤字串（與規格範例相同：被拒絕的文章網址） */
const SERVER_ERROR_MESSAGE = "請貼上單篇 Naver 部落格文章的網址。";

/** 一種失敗類型與它在 en 語系預期顯示的訊息 */
interface LocalizedErrorCase {
  /** 失敗類型（store 保存的錯誤類型），同時是測試案例名稱的一部分 */
  type: FetchError["type"];
  /** 警示區預期顯示的英文訊息（取自 en.json 的真實翻譯） */
  expectedMessage: string;
}

/**
 * 沒有後端字串時的五種失敗類型，與規格範例前五列的對應：
 * 網路錯誤、請求逾時、HTTP 503 重試後仍失敗、HTTP 500、其他失敗（如非 JSON 的 404）
 */
const LOCALIZED_ERROR_CASES: LocalizedErrorCase[] = [
  { type: "networkError", expectedMessage: en.errorNetworkError },
  { type: "timeout", expectedMessage: en.errorTimeout },
  { type: "serverUnavailable", expectedMessage: en.errorServerUnavailable },
  { type: "serverError", expectedMessage: en.errorServerError },
  { type: "unknown", expectedMessage: en.errorGeneric },
];

/** 取得網址輸入框 */
function getUrlInput() {
  return screen.getByRole("textbox");
}

/** 取得 LeoKit 的「使用 AI 解析」開關（每個建置都有） */
function getLeoKitToggle(name = "使用 AI 解析") {
  return screen.getByRole("switch", { name });
}

/** 假 fetch 記錄下來的一次請求 */
interface RecordedRequest {
  /** HTTP 方法：提交文章是 POST，輪詢任務狀態是 GET */
  method: string;
  /** 請求路徑（相對於 API_BASE_URL），例如 /api/photos、/api/photos/agent 或 /api/jobs/{job_id} */
  path: string;
  /** 請求內容（JSON）；GET 請求沒有內容，所以是 null */
  body: Record<string, unknown> | null;
  /** Idempotency-Key 標頭的值；請求沒有帶這個標頭時為 null */
  idempotencyKey: string | null;
}

/**
 * 建立會記錄每個請求的假 fetch。
 * 提交文章（POST，Python 或 AI 路徑）依路徑回不同的任務編號，
 * 輪詢任務狀態（GET）一律回「失敗」，讓表單輪詢一次就結束並解除鎖定
 */
function createRecordingFetch(requests: RecordedRequest[]) {
  return vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
    const path = String(input).slice(API_BASE_URL.length);
    const method = init?.method ?? "GET";
    const body: Record<string, unknown> | null = init?.body
      ? JSON.parse(String(init.body))
      : null;
    requests.push({
      method,
      path,
      body,
      idempotencyKey: new Headers(init?.headers).get("Idempotency-Key"),
    });
    const responseBody =
      method === "GET"
        ? { status: "failed", result: { errors: ["測試用讀取錯誤"] } }
        : {
            job_id: path.endsWith("/agent")
              ? "production-ai-job"
              : "production-python-job",
          };
    return {
      ok: true,
      status: 200,
      json: async () => responseBody,
    } as Response;
  });
}

/** 取出提交文章的請求（POST） */
function submissionsOf(requests: RecordedRequest[]) {
  return requests.filter((request) => request.method === "POST");
}

/** 取出輪詢任務狀態的請求（GET） */
function statusRequestsOf(requests: RecordedRequest[]) {
  return requests.filter((request) => request.method === "GET");
}

/** 按下「擷取圖片」並推進假時間，讓表單送出請求、輪詢一次後結束 */
async function submitAndPollOnce(
  fetchMock: ReturnType<typeof createRecordingFetch>,
) {
  vi.stubGlobal("fetch", fetchMock);
  vi.useFakeTimers();
  try {
    fireEvent.click(
      screen.getByRole("button", { name: "blogInputFetchButton" }),
    );
    await act(async () => {
      await vi.advanceTimersByTimeAsync(3000);
    });
  } finally {
    vi.useRealTimers();
  }
}

describe("BlogInputForm 無障礙", () => {
  beforeEach(() => {
    mockI18n.locale = "zh-TW";
    useBlogInputStore.getState().reset();
  });

  // spectra-scenario: web-blog-input / Input has a programmatic label
  it("網址輸入框以隱藏 label 命名，placeholder 只當格式提示", () => {
    render(<BlogInputForm />);

    const input = getUrlInput();
    expect(input).toHaveAccessibleName("Naver Blog 文章網址");
    expect(screen.getByLabelText("Naver Blog 文章網址")).toBe(input);
    expect(input).toHaveAttribute("placeholder", "blogInputUrlHint");
    expect(input).toHaveAttribute("name", "blogUrl");
    expect(input).toBeRequired();
    expect(input).toHaveAttribute("autocapitalize", "none");
    expect(input).toHaveAttribute("autocorrect", "off");
    expect(input).toHaveAttribute("spellcheck", "false");
    expect(input).toHaveAttribute("enterkeyhint", "go");
  });

  it("貼上按鈕不帶與可見文字重複的 aria-label", () => {
    render(<BlogInputForm />);

    const paste = screen.getByRole("button", { name: "blogInputPaste" });
    expect(paste).not.toHaveAttribute("aria-label");
  });

  // spectra-scenario: web-blog-input / Use LeoKit controls in every deployment
  // spectra-scenario: web-blog-input / Show the AI switch without a build setting
  it("每個建置都顯示 AI 開關，預設為關閉", () => {
    render(<BlogInputForm />);

    expect(getUrlInput()).toBeInTheDocument();
    expect(getLeoKitToggle()).toHaveAttribute("aria-checked", "false");
  });

  // spectra-scenario: web-blog-input / App validation replaces the native bubble
  it("送出不含 https:// 的網址時，顯示 App 的錯誤訊息而非瀏覽器原生提示", async () => {
    const user = userEvent.setup();
    const { container } = render(<BlogInputForm />);
    expect(container.querySelector("form")).toHaveAttribute("novalidate");

    await user.type(getUrlInput(), "blog.naver.com/user/1");
    await user.click(
      screen.getByRole("button", { name: "blogInputFetchButton" }),
    );

    const alert = screen.getByRole("alert");
    expect(alert).toHaveTextContent("errorInvalidUrl");
    const input = getUrlInput();
    expect(input).toHaveAttribute("aria-invalid", "true");
    expect(input).toHaveAttribute("aria-describedby", alert.id);
  });

  // spectra-scenario: web-blog-input / App validation replaces the native bubble / error type to input state
  it.each([
    ["emptyUrl", "true", true],
    ["invalidUrl", "true", true],
    ["networkError", null, true],
    [null, null, false],
  ] as const)(
    "錯誤類型 %s：aria-invalid=%s、是否以 aria-describedby 關聯訊息=%s",
    (type, ariaInvalid, described) => {
      render(<BlogInputForm />);
      act(() => {
        useBlogInputStore.setState({
          error: type ? ({ type } as FetchError) : null,
          fetchPhase: type ? "error" : "idle",
        });
      });

      const input = getUrlInput();
      if (ariaInvalid === null)
        expect(input).not.toHaveAttribute("aria-invalid");
      else expect(input).toHaveAttribute("aria-invalid", ariaInvalid);

      if (described) {
        expect(input).toHaveAttribute(
          "aria-describedby",
          screen.getByRole("alert").id,
        );
      } else {
        expect(input).not.toHaveAttribute("aria-describedby");
        expect(screen.queryByRole("alert")).toBeNull();
      }
    },
  );
});

describe("送出前檢查網址", () => {
  beforeEach(() => {
    mockI18n.locale = "zh-TW";
    useBlogInputStore.getState().reset();
  });

  // spectra-scenario: web-blog-input / Submit invalid URL
  it("送出 https://example.com 時不發出任何請求，警示區顯示 errorInvalidUrl", async () => {
    const user = userEvent.setup();
    const requests: RecordedRequest[] = [];
    const fetchMock = createRecordingFetch(requests);
    vi.stubGlobal("fetch", fetchMock);

    render(<BlogInputForm />);
    await user.type(getUrlInput(), "https://example.com");
    await user.click(
      screen.getByRole("button", { name: "blogInputFetchButton" }),
    );

    // 網址不是 Naver Blog 文章，表單不應該送出任何 API 請求，只顯示 App 的錯誤訊息
    expect(fetchMock).not.toHaveBeenCalled();
    expect(requests).toEqual([]);
    expect(screen.getByRole("alert").textContent).toBe("errorInvalidUrl");
  });

  // spectra-scenario: web-blog-input / Submit a blog home page URL
  // spectra-scenario: web-blog-input / Submit a blog home page URL / Invalid URL message in Traditional Chinese
  it("送出 Naver Blog 首頁網址時不發出任何請求，zh-TW 警示區顯示 zh-TW.json 的單篇文章提示", async () => {
    // 開啟真實正體中文翻譯：labels 沒列出的鍵改讀 zh-TW.json，所以按鈕與錯誤訊息都是正體中文
    mockI18n.useRealTraditionalChineseMessages = true;
    const user = userEvent.setup();
    const requests: RecordedRequest[] = [];
    const fetchMock = createRecordingFetch(requests);
    vi.stubGlobal("fetch", fetchMock);

    render(<BlogInputForm />);
    await user.type(getUrlInput(), "https://blog.naver.com/user");
    // 開啟真實翻譯後，擷取按鈕的文字是 zh-TW.json 的內容，所以用它來找按鈕
    await user.click(
      screen.getByRole("button", { name: zhTW.blogInputFetchButton }),
    );

    // 首頁不是單篇文章，表單不應該送出任何 API 請求
    expect(fetchMock).not.toHaveBeenCalled();
    expect(requests).toEqual([]);
    expect(screen.getByRole("alert").textContent).toBe(zhTW.errorInvalidUrl);
    // 把規格範例的文字直接寫在測試裡，確認 zh-TW.json 的內容與規格一致
    expect(zhTW.errorInvalidUrl).toBe("請貼上單篇 Naver Blog 文章的網址");
  });

  // spectra-scenario: web-blog-input / Submit empty URL
  it("空白網址按下擷取時不發出任何請求，警示區顯示 errorEmptyUrl", async () => {
    const user = userEvent.setup();
    const requests: RecordedRequest[] = [];
    const fetchMock = createRecordingFetch(requests);
    vi.stubGlobal("fetch", fetchMock);

    render(<BlogInputForm />);
    // 不輸入任何網址，直接按下擷取
    await user.click(
      screen.getByRole("button", { name: "blogInputFetchButton" }),
    );

    // 網址是空的，表單不應該送出任何 API 請求，只顯示空白網址的錯誤訊息
    expect(fetchMock).not.toHaveBeenCalled();
    expect(requests).toEqual([]);
    expect(screen.getByRole("alert").textContent).toBe("errorEmptyUrl");
  });
});

describe("LeoKit 網址輸入區塊（開關維持預設）", () => {
  beforeEach(() => {
    mockI18n.locale = "zh-TW";
    useBlogInputStore.getState().reset();
  });

  // spectra-scenario: web-blog-input / Submit valid URL
  // spectra-scenario: web-blog-input / Use LeoKit controls in every deployment
  // spectra-scenario: web-blog-input / Show the AI switch without a build setting
  it("以 LeoKit 呈現輸入框、兩個按鈕與預設關閉的 AI 開關，開關維持預設時送出走 Python 路徑", async () => {
    const user = userEvent.setup();
    const requests: RecordedRequest[] = [];
    const fetchMock = createRecordingFetch(requests);

    const { container } = render(<BlogInputForm />);

    // 輸入框是 LeoKit 的 TextField：外層有 .lk-field，輸入框本體有 .lk-input
    const input = getUrlInput();
    expect(input).toHaveClass("lk-input");
    expect(input.closest(".lk-field")).not.toBeNull();

    // 兩個按鈕都是 LeoKit 的 Button；除了開關之外，畫面上也沒有其他按鈕
    // （開關雖然也是 <button>，但角色是 switch，不算一般按鈕）
    const paste = screen.getByRole("button", { name: "blogInputPaste" });
    const fetchButton = screen.getByRole("button", {
      name: "blogInputFetchButton",
    });
    expect(paste).toHaveClass("lk-btn");
    expect(fetchButton).toHaveClass("lk-btn");
    const buttons = Array.from(container.querySelectorAll("button"));
    const plainButtons = buttons.filter(
      (button) => button.getAttribute("role") !== "switch",
    );
    expect(plainButtons).toEqual([paste, fetchButton]);

    // 「擷取圖片」是表單裡的送出按鈕，「貼上」不會送出表單；
    // AI 開關也在表單裡，預設是關閉的
    const form = container.querySelector("form");
    expect(fetchButton.closest("form")).toBe(form);
    expect(fetchButton).toHaveAttribute("type", "submit");
    expect(paste).toHaveAttribute("type", "button");
    const toggle = getLeoKitToggle();
    expect(toggle.closest("form")).toBe(form);
    expect(toggle).toHaveAttribute("aria-checked", "false");

    // 在 LeoKit 輸入框打字後按「擷取圖片」，表單送出並走 Python 解析的路徑
    await user.type(input, ARTICLE_URL);
    vi.useFakeTimers();
    vi.stubGlobal("fetch", fetchMock);
    try {
      fireEvent.click(fetchButton);
      await act(async () => {
        await vi.advanceTimersByTimeAsync(3000);
      });
    } finally {
      vi.useRealTimers();
    }

    const submissions = submissionsOf(requests);
    expect(submissions.map((request) => request.path)).toEqual([PYTHON_ROUTE]);
    expect(submissions[0].body).toEqual({ blog_url: ARTICLE_URL });
  });

  // spectra-scenario: web-blog-input / Show the fetching state on the LeoKit buttons
  it("請求進行中兩個按鈕停用，擷取按鈕顯示 blogInputFetching 的文字", () => {
    render(<BlogInputForm />);
    const paste = screen.getByRole("button", { name: "blogInputPaste" });
    const fetchButton = screen.getByRole("button", {
      name: "blogInputFetchButton",
    });
    expect(paste).toBeEnabled();
    expect(fetchButton).toBeEnabled();

    // 請求送出中（submitting）與等待結果中（processing）都算進行中
    for (const fetchPhase of ["submitting", "processing"] as const) {
      act(() => {
        useBlogInputStore.setState({ fetchPhase });
      });

      expect(paste).toBeDisabled();
      expect(fetchButton).toBeDisabled();
      expect(fetchButton.textContent).toBe("blogInputFetching");
      expect(paste.textContent).toBe("blogInputPaste");
    }

    // 請求結束回到閒置後，按鈕恢復可按，擷取按鈕換回原本的文字
    act(() => {
      useBlogInputStore.setState({ fetchPhase: "idle" });
    });
    expect(paste).toBeEnabled();
    expect(fetchButton).toBeEnabled();
    expect(fetchButton.textContent).toBe("blogInputFetchButton");
  });

  // spectra-scenario: web-blog-input / Preserve paste and drop in the LeoKit URL field
  it("貼上與拖放的網址都能透過表單送出", async () => {
    const user = userEvent.setup();
    const originalClipboard = Object.getOwnPropertyDescriptor(
      navigator,
      "clipboard",
    );
    const readText = vi
      .fn()
      .mockResolvedValue("https://blog.naver.com/pasted/1");
    Object.defineProperty(navigator, "clipboard", {
      configurable: true,
      value: { readText },
    });

    const requests: RecordedRequest[] = [];
    const fetchMock = createRecordingFetch(requests);

    try {
      const { container } = render(<BlogInputForm />);
      const input = getUrlInput();
      await user.click(screen.getByRole("button", { name: "blogInputPaste" }));
      expect(input).toHaveValue("https://blog.naver.com/pasted/1");

      vi.useFakeTimers();
      vi.stubGlobal("fetch", fetchMock);
      fireEvent.click(
        screen.getByRole("button", { name: "blogInputFetchButton" }),
      );
      await act(async () => {
        await vi.advanceTimersByTimeAsync(3000);
      });
      expect(
        submissionsOf(requests).map((request) => request.body?.blog_url),
      ).toEqual(["https://blog.naver.com/pasted/1"]);

      fireEvent.drop(container.querySelector("form")!, {
        dataTransfer: {
          getData: () => "https://blog.naver.com/dropped/2",
        },
      });
      expect(input).toHaveValue("https://blog.naver.com/dropped/2");

      fireEvent.click(
        screen.getByRole("button", { name: "blogInputFetchButton" }),
      );
      await act(async () => {
        await vi.advanceTimersByTimeAsync(3000);
      });
      expect(
        submissionsOf(requests).map((request) => request.body?.blog_url),
      ).toEqual([
        "https://blog.naver.com/pasted/1",
        "https://blog.naver.com/dropped/2",
      ]);
    } finally {
      vi.useRealTimers();
      vi.unstubAllGlobals();
      if (originalClipboard) {
        Object.defineProperty(navigator, "clipboard", originalClipboard);
      } else {
        Reflect.deleteProperty(navigator, "clipboard");
      }
    }
  });
});

describe("LeoKit AI 開關控制項", () => {
  beforeEach(() => {
    mockI18n.locale = "zh-TW";
    useBlogInputStore.getState().reset();
  });

  // spectra-scenario: web-blog-input / Input has a programmatic label
  it("TextField 保留隱藏標籤、原生網址屬性與錯誤關聯", () => {
    const { container } = render(<BlogInputForm />);
    const input = getUrlInput();

    expect(container.querySelector("form")).toHaveAttribute("novalidate");
    expect(input).toHaveAccessibleName("Naver Blog 文章網址");
    expect(screen.getByLabelText("Naver Blog 文章網址")).toBe(input);
    expect(input).toHaveAttribute("id");
    expect(input).toHaveAttribute("name", "blogUrl");
    expect(input).toHaveAttribute("type", "url");
    expect(input).toBeRequired();
    expect(input).toHaveAttribute("autocapitalize", "none");
    expect(input).toHaveAttribute("autocorrect", "off");
    expect(input).toHaveAttribute("spellcheck", "false");
    expect(input).toHaveAttribute("enterkeyhint", "go");

    act(() => {
      useBlogInputStore.setState({
        error: { type: "invalidUrl" } as FetchError,
        fetchPhase: "error",
      });
    });

    const alert = screen.getByRole("alert");
    expect(input).toHaveAttribute("aria-invalid", "true");
    expect(input).toHaveAttribute("aria-describedby", alert.id);
  });

  // spectra-scenario: web-blog-input / Use the switch by keyboard
  it("開關以 Space 鍵切換且預設關閉", async () => {
    const user = userEvent.setup();
    render(<BlogInputForm />);

    const toggle = getLeoKitToggle();
    expect(toggle).toHaveTextContent("使用 AI 解析");
    expect(toggle).toHaveAttribute("aria-checked", "false");

    toggle.focus();
    await user.keyboard(" ");
    expect(toggle).toHaveAttribute("aria-checked", "true");

    await user.keyboard(" ");
    expect(toggle).toHaveAttribute("aria-checked", "false");
  });

  // spectra-scenario: web-blog-input / Change the extraction route for the next submission
  it("預設以 Python 路徑送出，開啟開關後下一次改走 AI 路徑，且各自用自己的任務編號輪詢", async () => {
    const user = userEvent.setup();
    const requests: RecordedRequest[] = [];
    const fetchMock = createRecordingFetch(requests);

    render(<BlogInputForm />);
    const toggle = getLeoKitToggle();
    await user.type(getUrlInput(), "https://blog.naver.com/route/1");
    vi.stubGlobal("fetch", fetchMock);

    // 送出後等輪詢拿到失敗結果，表單就會解除鎖定，才能再送出下一次
    const submitAndPoll = async () => {
      vi.useFakeTimers();
      try {
        fireEvent.click(
          screen.getByRole("button", { name: "blogInputFetchButton" }),
        );
        await act(async () => {
          await vi.advanceTimersByTimeAsync(3000);
        });
      } finally {
        vi.useRealTimers();
      }
    };

    // 第一次：開關維持預設（關閉）
    expect(toggle).toHaveAttribute("aria-checked", "false");
    await submitAndPoll();

    // 第二次：先用 Space 鍵開啟開關
    toggle.focus();
    await user.keyboard(" ");
    expect(toggle).toHaveAttribute("aria-checked", "true");
    await submitAndPoll();

    expect(submissionsOf(requests).map((request) => request.path)).toEqual([
      PYTHON_ROUTE,
      `${PYTHON_ROUTE}/agent`,
    ]);
    // 兩次都以自己回傳的任務編號，用沒有請求內容的 GET 請求輪詢
    const statusRequests = statusRequestsOf(requests);
    expect(statusRequests.map((request) => request.path)).toEqual([
      `${JOB_STATUS_ROUTE}/production-python-job`,
      `${JOB_STATUS_ROUTE}/production-ai-job`,
    ]);
    expect(statusRequests.every((request) => request.body === null)).toBe(true);
  });

  // spectra-scenario: web-blog-input / Preserve focus while updating the URL field
  it("連續輸入時保留同一個輸入節點與焦點", async () => {
    const user = userEvent.setup();
    render(<BlogInputForm />);
    const input = getUrlInput();
    await user.type(input, "https://blog.naver.com/user/1");

    expect(getUrlInput()).toBe(input);
    expect(input).toHaveValue("https://blog.naver.com/user/1");
    expect(input).toHaveFocus();
  });

  // spectra-scenario: web-blog-input / Refresh accessible labels when the locale changes
  // spectra-scenario: web-blog-input / Refresh accessible labels when the locale changes / Switch the form from Traditional Chinese to English
  it("語系改變時更新 TextField、Toggle 與按鈕的文字", () => {
    const { rerender } = render(<BlogInputForm />);
    const toggle = getLeoKitToggle();
    const input = getUrlInput();
    const paste = screen.getByRole("button", { name: "blogInputPaste" });
    const fetchButton = screen.getByRole("button", {
      name: "blogInputFetchButton",
    });

    mockI18n.locale = "en";
    rerender(<BlogInputForm />);

    expect(screen.getByRole("textbox", { name: "Naver Blog post URL" })).toBe(
      input,
    );
    expect(
      screen.getByRole("switch", { name: "Use AI photo extraction" }),
    ).toBe(toggle);
    expect(toggle).toHaveTextContent("Use AI photo extraction");
    // 兩個按鈕也跟著換成新語系的文字，而且還是原本那兩個節點
    expect(screen.getByRole("button", { name: "Paste" })).toBe(paste);
    expect(screen.getByRole("button", { name: "Fetch photos" })).toBe(
      fetchButton,
    );
  });

  it("載入中停用輸入框、貼上、送出與 AI 開關", () => {
    act(() => {
      useBlogInputStore.setState({ fetchPhase: "submitting" });
    });
    render(<BlogInputForm />);

    expect(getLeoKitToggle()).toBeDisabled();
    expect(getUrlInput()).toBeDisabled();
    expect(
      screen.getByRole("button", { name: "blogInputPaste" }),
    ).toBeDisabled();
    expect(
      screen.getByRole("button", { name: "blogInputFetching" }),
    ).toBeDisabled();
  });
});

describe("正式網站開放 AI 開關", () => {
  beforeEach(() => {
    // 正式網站與其他建置一樣，開關不靠任何建置設定，使用者不動它就走 Python 路徑
    mockI18n.locale = "zh-TW";
    useBlogInputStore.getState().reset();
  });

  // spectra-scenario: web-blog-input / Use production photo extraction
  // spectra-scenario: web-blog-input / Use production photo extraction / Production submission uses the Python route
  it("正式網站的 AI 開關預設未勾選，沒開啟就送出時走 Python 路徑", async () => {
    const user = userEvent.setup();
    const pythonKey = "00000000-0000-4000-8000-000000000022";
    const randomUuidSpy = vi.spyOn(crypto, "randomUUID");
    randomUuidSpy.mockReturnValue(pythonKey);
    const requests: RecordedRequest[] = [];
    const fetchMock = createRecordingFetch(requests);

    try {
      render(<BlogInputForm />);

      // 開關存在、有正確的名稱，而且預設是未勾選
      expect(getLeoKitToggle()).toHaveAttribute("aria-checked", "false");

      // 開關維持預設，送出規格範例的網址
      await user.type(getUrlInput(), ARTICLE_URL);
      await submitAndPollOnce(fetchMock);
    } finally {
      randomUuidSpy.mockRestore();
    }

    // 只送出一次 POST 到 Python 路徑，內容只有文章網址、沒有 action，並帶這次提交新產生的鍵
    const submissions = submissionsOf(requests);
    expect(submissions).toHaveLength(1);
    expect(submissions[0].path).toBe(PYTHON_ROUTE);
    expect(submissions[0].body).toEqual({ blog_url: ARTICLE_URL });
    expect(submissions[0].body).not.toHaveProperty("action");
    expect(submissions[0].idempotencyKey).toBe(pythonKey);
    // 用回傳的任務編號，以 GET /api/jobs/{job_id} 查詢狀態：沒有請求內容，也不帶 Idempotency-Key
    const statusRequests = statusRequestsOf(requests);
    expect(statusRequests.map((request) => request.path)).toEqual([
      `${JOB_STATUS_ROUTE}/production-python-job`,
    ]);
    expect(statusRequests[0].body).toBeNull();
    expect(statusRequests[0].idempotencyKey).toBeNull();
    // 送出後開關仍是未勾選
    expect(getLeoKitToggle()).toHaveAttribute("aria-checked", "false");
  });

  // spectra-scenario: web-blog-input / Use AI extraction in production
  it("正式網站開啟 AI 開關後送到 AI 路徑並帶新的 Idempotency-Key，再以回傳的任務編號用 GET /api/jobs/{job_id} 輪詢", async () => {
    const user = userEvent.setup();
    const newKey = "00000000-0000-4000-8000-000000000021";
    const randomUuidSpy = vi.spyOn(crypto, "randomUUID");
    randomUuidSpy.mockReturnValue(newKey);
    const requests: RecordedRequest[] = [];
    const fetchMock = createRecordingFetch(requests);

    try {
      render(<BlogInputForm />);
      await user.type(getUrlInput(), ARTICLE_URL);

      // 用 Space 鍵開啟開關
      const toggle = getLeoKitToggle();
      toggle.focus();
      await user.keyboard(" ");
      expect(toggle).toHaveAttribute("aria-checked", "true");

      await submitAndPollOnce(fetchMock);
    } finally {
      randomUuidSpy.mockRestore();
    }

    // 只送出一次請求到 AI 路徑，帶這次提交新產生的鍵，內容只有文章網址
    const submissions = submissionsOf(requests);
    expect(submissions).toHaveLength(1);
    expect(submissions[0].path).toBe(`${PYTHON_ROUTE}/agent`);
    expect(submissions[0].body).toEqual({ blog_url: ARTICLE_URL });
    expect(submissions[0].idempotencyKey).toBe(newKey);
    // 用回傳的任務編號，以 GET /api/jobs/{job_id} 查詢狀態：沒有請求內容，也不帶 Idempotency-Key
    const statusRequests = statusRequestsOf(requests);
    expect(statusRequests.map((request) => request.path)).toEqual([
      `${JOB_STATUS_ROUTE}/production-ai-job`,
    ]);
    expect(statusRequests[0].body).toBeNull();
    expect(statusRequests[0].idempotencyKey).toBeNull();
  });
});

describe("沒有任何 AI 建置設定的建置", () => {
  beforeEach(() => {
    // 只設定網站一定要有的 API 位置與階段，除此之外沒有任何與 AI 解析有關的建置設定
    vi.stubEnv("VITE_API_BASE_URL", "https://test.example.com");
    vi.stubEnv("VITE_API_STAGE", "stage");
    mockI18n.locale = "zh-TW";
  });

  // spectra-scenario: web-blog-input / Show the AI switch without a build setting
  it("只設定 VITE_API_BASE_URL 與 VITE_API_STAGE 時，表單仍在網址輸入框下方顯示預設關閉的 AI 開關", async () => {
    // 清掉已載入的模組，讓表單與它用到的設定檔以上面兩個設定重新載入
    vi.resetModules();
    const { default: FreshBlogInputForm } =
      await import("../../../components/blog-input/BlogInputForm");

    render(<FreshBlogInputForm />);

    // 開關存在、有正確的名稱，而且預設是未勾選
    const toggle = getLeoKitToggle();
    expect(toggle).toHaveAttribute("aria-checked", "false");
    // 開關在網址輸入框之後，畫面上位於輸入框下方
    expect(
      getUrlInput().compareDocumentPosition(toggle) &
        Node.DOCUMENT_POSITION_FOLLOWING,
    ).toBeTruthy();
  });
});

describe("BlogInputForm 錯誤訊息套用多語系", () => {
  beforeEach(() => {
    // 英文語系，且 labels 沒列出的鍵改讀 en.json 的真實英文翻譯
    mockI18n.locale = "en";
    mockI18n.useRealEnglishMessages = true;
    useBlogInputStore.getState().reset();
  });

  // spectra-scenario: web-blog-input / Show a localized network error
  // spectra-scenario: web-blog-input / Show a localized network error / Failure type to displayed message
  it.each(LOCALIZED_ERROR_CASES)(
    "英文語系下失敗類型 $type 沒有後端字串時，警示區顯示對應的英文翻譯且不出現瀏覽器原文",
    ({ type, expectedMessage }) => {
      render(<BlogInputForm />);
      act(() => {
        // 只帶失敗類型、不帶 message，模擬沒有後端字串的失敗
        useBlogInputStore.setState({ error: { type }, fetchPhase: "error" });
      });

      const alert = screen.getByRole("alert");
      expect(alert.textContent).toBe(expectedMessage);
      expect(alert).not.toHaveTextContent(BROWSER_NETWORK_ERROR_TEXT);
    },
  );

  // spectra-scenario: web-blog-input / Show a localized network error / Failure type to displayed message
  it("錯誤帶後端字串時，警示區顯示該字串而不是翻譯", () => {
    render(<BlogInputForm />);
    act(() => {
      useBlogInputStore.setState({
        error: { type: "unknown", message: SERVER_ERROR_MESSAGE },
        fetchPhase: "error",
      });
    });

    const alert = screen.getByRole("alert");
    expect(alert.textContent).toBe(SERVER_ERROR_MESSAGE);
    expect(alert).not.toHaveTextContent(en.errorGeneric);
  });
});

describe("FetchProgress 步驟語意", () => {
  // spectra-scenario: web-blog-input / Current step is announced
  it("處理中時第二個步驟標上 aria-current=step，其餘不標", () => {
    render(<FetchProgress phase="processing" />);

    const list = screen.getByRole("list");
    expect(list.tagName).toBe("OL");
    const items = within(list).getAllByRole("listitem");
    expect(items).toHaveLength(3);
    expect(items[0]).not.toHaveAttribute("aria-current");
    expect(items[1]).toHaveAttribute("aria-current", "step");
    expect(items[2]).not.toHaveAttribute("aria-current");
  });
});
