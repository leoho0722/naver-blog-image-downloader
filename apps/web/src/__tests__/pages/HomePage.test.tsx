import { act, render, screen } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";

import HomePage from "../../pages/HomePage";
import type { FetchResult } from "../../lib/api/types";
import { useBlogInputStore } from "../../lib/stores/use-blog-input-store";

/** 模擬 useNavigate 回傳的函式，用來確認首頁有沒有導到相簿頁 */
const mockNavigate = vi.fn();

vi.mock("react-router-dom", () => ({
  useNavigate: () => mockNavigate,
  Link: ({ children, to }: { children: React.ReactNode; to: string }) => (
    <a href={to}>{children}</a>
  ),
}));

vi.mock("react-i18next", () => ({
  useTranslation: () => ({ t: (key: string) => key }),
}));

vi.mock("../../lib/hooks/use-clipboard", () => ({
  useClipboard: () => {},
}));

vi.mock("../../components/blog-input/BlogInputForm", () => ({
  default: () => {
    const errorMessage = useBlogInputStore((s) => s.error?.message);
    return <div data-testid="blog-input-form">{errorMessage}</div>;
  },
}));

vi.mock("../../components/blog-input/FetchProgress", () => ({
  default: () => <div data-testid="fetch-progress" />,
}));

vi.mock("../../components/onboarding/OnboardingCard", () => ({
  default: () => <div data-testid="onboarding-card" />,
}));

/** 模擬的設定 store 回傳的「是否看過歡迎卡」；每個測試開始前重設為 true */
let mockHasSeenOnboarding = true;
vi.mock("../../lib/stores/use-settings-store", () => ({
  useSettingsStore: (selector?: (s: Record<string, unknown>) => unknown) => {
    const state = { hasSeenOnboarding: mockHasSeenOnboarding };
    return selector ? selector(state) : state;
  },
}));

/** 有一張照片的擷取結果 */
const FETCH_RESULT: FetchResult = {
  photos: [{ id: "0", url: "https://img/0.jpg", filename: "0.jpg" }],
  blogId: "abc123",
  blogUrl: "https://blog.naver.com/test",
  totalImages: 1,
  failureDownloads: 0,
};

/** 沒有任何照片的擷取結果 */
const EMPTY_FETCH_RESULT: FetchResult = {
  ...FETCH_RESULT,
  photos: [],
  blogId: "empty-post",
  blogUrl: "https://blog.naver.com/empty-post",
  totalImages: 0,
};

describe("HomePage", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    mockHasSeenOnboarding = true;
    useBlogInputStore.setState({
      blogUrl: "",
      fetchPhase: "idle",
      error: null,
      fetchResult: null,
      jobId: null,
    });
  });

  // spectra-scenario: web-app-foundation / Navigate to gallery with blogId after in-app fetch
  // spectra-scenario: web-blog-input / Successful fetch with navigation
  it("fetchPhase 為 completed 且 fetchResult 存在時，導航到 gallery 並傳入正確 state", () => {
    render(<HomePage />);

    // 模擬 fetch 完成，用 act 確保 React effect 執行
    act(() => {
      useBlogInputStore.setState({
        fetchPhase: "completed",
        fetchResult: FETCH_RESULT,
        jobId: "job-001",
      });
    });

    expect(mockNavigate).toHaveBeenCalledTimes(1);
    expect(mockNavigate).toHaveBeenCalledWith("/gallery/abc123", {
      state: { fetchResult: FETCH_RESULT, jobId: "job-001" },
    });
  });

  // spectra-scenario: web-photo-gallery / No photos returned from fetch
  it("完成但沒有照片時仍以該篇文章與 job ID 導覽到相簿", () => {
    render(<HomePage />);

    act(() => {
      useBlogInputStore.setState({
        fetchPhase: "completed",
        fetchResult: EMPTY_FETCH_RESULT,
        jobId: "empty-job-001",
      });
    });

    expect(mockNavigate).toHaveBeenCalledWith("/gallery/empty-post", {
      state: { fetchResult: EMPTY_FETCH_RESULT, jobId: "empty-job-001" },
    });
  });

  // spectra-scenario: web-blog-input / Store reset after navigation
  it("navigate 後 store 被 reset", () => {
    render(<HomePage />);

    act(() => {
      useBlogInputStore.setState({
        fetchPhase: "completed",
        fetchResult: FETCH_RESULT,
        jobId: "job-001",
        blogUrl: "https://blog.naver.com/test",
      });
    });

    // reset 應在 navigate 之後執行，store 回到 idle
    const state = useBlogInputStore.getState();
    expect(state.fetchPhase).toBe("idle");
    expect(state.blogUrl).toBe("");
    expect(state.fetchResult).toBeNull();
    expect(state.jobId).toBeNull();
  });

  // spectra-scenario: web-blog-input / Store reset after navigation
  it("navigate 被呼叫的當下 store 還沒清空，之後才 reset", () => {
    // 記錄 navigate 被呼叫那一刻的擷取階段：若 reset 先執行，這裡會是 idle
    const phasesWhenNavigating: string[] = [];
    mockNavigate.mockImplementationOnce(() => {
      phasesWhenNavigating.push(useBlogInputStore.getState().fetchPhase);
    });
    render(<HomePage />);

    act(() => {
      useBlogInputStore.setState({
        fetchPhase: "completed",
        fetchResult: FETCH_RESULT,
        jobId: "job-001",
      });
    });

    expect(phasesWhenNavigating).toEqual(["completed"]);
    expect(useBlogInputStore.getState().fetchPhase).toBe("idle");
  });

  it("擷取中離開首頁，完成後回到首頁仍進到相簿", () => {
    useBlogInputStore.setState({ fetchPhase: "processing" });
    const { unmount } = render(<HomePage />);
    unmount();

    useBlogInputStore.setState({
      fetchPhase: "completed",
      fetchResult: FETCH_RESULT,
      jobId: "job-001",
    });
    expect(mockNavigate).not.toHaveBeenCalled();

    render(<HomePage />);

    expect(mockNavigate).toHaveBeenCalledWith("/gallery/abc123", {
      state: { fetchResult: FETCH_RESULT, jobId: "job-001" },
    });
  });

  it("fetchPhase 非 completed 時不導航", () => {
    render(<HomePage />);

    act(() => {
      useBlogInputStore.setState({ fetchPhase: "processing" });
    });

    expect(mockNavigate).not.toHaveBeenCalled();
  });

  // spectra-scenario: web-photo-gallery / Show a failed read on the blog input
  // spectra-scenario: web-photo-gallery / Show a failed read on the blog input / Display the failed task error
  it("讀取失敗時留在輸入頁並保留任務錯誤", () => {
    useBlogInputStore.setState({
      fetchPhase: "error",
      fetchResult: null,
      error: { type: "serverError", message: "無法讀取文章" },
      jobId: "failed-job-001",
    });

    render(<HomePage />);

    expect(mockNavigate).not.toHaveBeenCalled();
    expect(screen.getByTestId("blog-input-form")).toHaveTextContent(
      "無法讀取文章",
    );
  });

  // spectra-scenario: web-landing / Navigate to root renders the landing page
  // spectra-scenario: web-privacy-policy / Footer shows privacy link on landing page
  it("由上到下依序是下載器、介紹區塊與有隱私政策連結的頁尾", () => {
    render(<HomePage />);

    const form = screen.getByTestId("blog-input-form");
    const introTitle = screen.getByText("intro.root.title");
    const privacyLink = screen.getByRole("link", {
      name: "privacy.footerLink",
    });
    expect(
      form.compareDocumentPosition(introTitle) &
        Node.DOCUMENT_POSITION_FOLLOWING,
    ).toBeTruthy();
    expect(
      introTitle.compareDocumentPosition(privacyLink) &
        Node.DOCUMENT_POSITION_FOLLOWING,
    ).toBeTruthy();
    expect(privacyLink).toHaveAttribute("href", "/privacy");
  });

  it.each([true, false])(
    "分頁標題使用目前語系的網站名稱（看過歡迎卡：%s）",
    (seen) => {
      mockHasSeenOnboarding = seen;
      document.title = "STATIC_TITLE";
      render(<HomePage />);

      expect(document.title).toBe("appTitle");
    },
  );

  it("下載器標題是頁面唯一的第一層標題", () => {
    render(<HomePage />);

    expect(
      screen.getAllByRole("heading", { level: 1 }).map((h) => h.textContent),
    ).toEqual(["blogInputTitle"]);
  });

  it("擷取進行中仍顯示介紹區塊", () => {
    useBlogInputStore.setState({ fetchPhase: "processing" });
    render(<HomePage />);

    expect(screen.getByText("intro.root.title")).toBeInTheDocument();
  });

  it("首次造訪時顯示 onboarding card", () => {
    mockHasSeenOnboarding = false;
    render(<HomePage />);

    expect(screen.getByTestId("onboarding-card")).toBeInTheDocument();
  });

  // spectra-scenario: web-landing / 首次造訪先顯示歡迎卡
  it("首次造訪時不 render 首頁內容，關閉歡迎卡後才出現", () => {
    mockHasSeenOnboarding = false;
    const { rerender } = render(<HomePage />);

    // 歡迎卡出現期間，首頁輸入表單不應存在（底下維持乾淨底色）
    expect(screen.queryByTestId("blog-input-form")).not.toBeInTheDocument();
    expect(screen.queryByText("intro.root.title")).not.toBeInTheDocument();
    expect(screen.queryByText("privacy.footerLink")).not.toBeInTheDocument();

    mockHasSeenOnboarding = true;
    rerender(<HomePage />);

    expect(screen.getByTestId("blog-input-form")).toBeInTheDocument();
    expect(screen.getByText("intro.root.title")).toBeInTheDocument();
    expect(screen.getByText("privacy.footerLink")).toBeInTheDocument();
  });

  it("已看過教學時不顯示 onboarding card", () => {
    mockHasSeenOnboarding = true;
    render(<HomePage />);

    expect(screen.queryByTestId("onboarding-card")).not.toBeInTheDocument();
  });
});
