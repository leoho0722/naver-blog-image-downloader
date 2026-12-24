import {
  act,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { createMemoryRouter, RouterProvider } from "react-router-dom";
import { beforeEach, describe, expect, it, vi } from "vitest";

vi.mock("react-i18next", () => ({
  useTranslation: () => ({
    t: (key: string, options?: Record<string, unknown>) => {
      // 支援 returnObjects（PrivacyPolicyPage 會讀 privacy.sections / privacy.contact）
      if (options && options.returnObjects === true) {
        if (key === "privacy.sections") {
          return [];
        }
        if (key === "privacy.contact") {
          return {
            title: "privacy.contact.title",
            body: "privacy.contact.body",
            issueLinkLabel: "privacy.contact.issueLinkLabel",
            issueUrl:
              "https://github.com/leoho0722/naver-blog-image-downloader/issues",
          };
        }
        return {};
      }
      return key;
    },
  }),
}));

vi.mock("../lib/stores/use-settings-store", () => ({
  useSettingsStore: (selector?: (s: Record<string, unknown>) => unknown) => {
    const state = {
      theme: "system",
      locale: "zh-TW",
      updateTheme: vi.fn(),
      updateLocale: vi.fn(),
    };
    return selector ? selector(state) : state;
  },
}));

// HomePage / GalleryPage 有複雜副作用，用 stub 取代
vi.mock("../pages/HomePage", () => ({
  default: () => <div data-testid="home-page">HOME</div>,
}));
vi.mock("../pages/GalleryPage", () => ({
  default: () => <div data-testid="gallery-page">GALLERY</div>,
}));
vi.mock("../components/onboarding/OnboardingCard", () => ({
  default: () => null,
}));

/**
 * 以記憶體路由器從指定路徑開始渲染整個網站的路由，回傳路由器讓測試檢查導向後的位置。
 *
 * 瀏覽紀錄的前一筆固定是 /privacy，用來確認轉址後按上一頁不會回到舊路徑。
 */
async function renderAt(path: string) {
  const { appRoutes } = await import("../routes");
  const router = createMemoryRouter(appRoutes, {
    initialEntries: ["/privacy", path],
  });
  render(<RouterProvider router={router} />);
  return router;
}

/** 取代 jsdom 沒有實作的 window.scrollTo，並記錄換頁時有沒有捲回頂端 */
const mockScrollTo = vi.fn();

describe("routes.tsx 路由與 redirect 行為", () => {
  beforeEach(() => {
    mockScrollTo.mockClear();
    vi.stubGlobal("scrollTo", mockScrollTo);
  });

  it("開啟新頁面時捲回頂端，按上一頁時交給瀏覽器還原位置", async () => {
    const router = await renderAt("/");
    await screen.findByTestId("home-page");
    mockScrollTo.mockClear();

    await act(() => router.navigate("/gallery/abc123def456"));
    expect(await screen.findByTestId("gallery-page")).toBeInTheDocument();
    expect(mockScrollTo).toHaveBeenCalledExactlyOnceWith(0, 0);

    mockScrollTo.mockClear();
    await act(() => router.navigate(-1));
    expect(await screen.findByTestId("home-page")).toBeInTheDocument();
    expect(mockScrollTo).not.toHaveBeenCalled();
  });

  // spectra-scenario: web-app-foundation / Navigate to web app home
  it("/ 在 AppLayout 裡渲染 HomePage", async () => {
    await renderAt("/");
    expect(await screen.findByTestId("home-page")).toBeInTheDocument();
    // 版號只出現在 AppLayout 的頁首
    expect(screen.getByText(/^v\d+\.\d+\.\d+$/)).toBeInTheDocument();
  });

  // spectra-scenario: web-app-foundation / Navigate to gallery with blogId after in-app fetch
  // spectra-scenario: web-app-foundation / Version displayed in AppLayout header
  it("/gallery/abc123def456 在 AppLayout 裡渲染 GalleryPage", async () => {
    await renderAt("/gallery/abc123def456");
    expect(await screen.findByTestId("gallery-page")).toBeInTheDocument();
    expect(screen.getByText(/^v\d+\.\d+\.\d+$/)).toBeInTheDocument();
  });

  // spectra-scenario: web-app-foundation / Navigate to privacy policy page
  it("/privacy 渲染 PrivacyPolicyPage（PublicLayout 底下）", async () => {
    await renderAt("/privacy");
    // 頁面會渲染 privacy.pageTitle 作為 h1
    expect(
      await screen.findByRole("heading", {
        level: 1,
        name: "privacy.pageTitle",
      }),
    ).toBeInTheDocument();
  });

  // spectra-scenario: web-app-foundation / Navigate to unknown route
  // spectra-scenario: web-app-foundation / NotFoundPage renders under PublicLayout
  // spectra-scenario: web-app-foundation / NotFoundPage has no mobile intro CTA
  it("不存在的路徑渲染 NotFoundPage，內容只有一個到 / 的連結", async () => {
    await renderAt("/something-that-does-not-exist");
    expect(await screen.findByText("notFound.title")).toBeInTheDocument();

    const links = within(screen.getByRole("main")).getAllByRole("link");
    expect(links.map((a) => a.getAttribute("href"))).toEqual(["/"]);
    expect(links[0]).toHaveAccessibleName("notFound.ctaHome");
  });

  // spectra-scenario: web-app-foundation / NotFoundPage "Go home" CTA navigates to root
  it("在 404 頁面按回首頁會顯示首頁，分頁標題也還原", async () => {
    document.title = "ORIGINAL_TITLE";
    const router = await renderAt("/nonexistent");
    await waitFor(() => expect(document.title).toContain("404"));

    fireEvent.click(screen.getByRole("link", { name: "notFound.ctaHome" }));

    expect(await screen.findByTestId("home-page")).toBeInTheDocument();
    expect(router.state.location.pathname).toBe("/");
    expect(document.title).toBe("ORIGINAL_TITLE");
  });

  // spectra-scenario: web-app-foundation / PublicLayout 的網站名稱連到首頁
  it("在公開頁面按頁首的網站名稱會顯示首頁", async () => {
    await renderAt("/privacy");
    fireEvent.click(await screen.findByRole("link", { name: "appTitle" }));
    expect(await screen.findByTestId("home-page")).toBeInTheDocument();
  });

  // spectra-scenario: web-app-foundation / AppLayout header brand links to app root
  it("在相簿按頁首的網站名稱會顯示首頁", async () => {
    await renderAt("/gallery/abc123def456");
    fireEvent.click(await screen.findByRole("link", { name: "appTitle" }));
    expect(await screen.findByTestId("home-page")).toBeInTheDocument();
  });

  // spectra-scenario: web-app-foundation / Navigate to a removed intro path
  // spectra-scenario: web-legacy-redirects / /web redirects to the landing page
  // spectra-scenario: web-legacy-redirects / /intro/web redirects to the landing page
  // spectra-scenario: web-legacy-redirects / /intro/mobile redirects to the landing page
  // spectra-scenario: web-legacy-redirects / 舊的下載器路徑轉到首頁
  // spectra-scenario: web-legacy-redirects / Legacy gallery deep links redirect to the SPA entry without blogId
  // spectra-scenario: web-legacy-redirects / Legacy gallery deep links redirect to the SPA entry without blogId / full redirect table
  // spectra-scenario: web-legacy-redirects / Redirecting to a deep path with required state is forbidden
  it.each([
    "/app",
    "/app/web",
    "/web/app",
    "/web",
    "/intro/web",
    "/intro/mobile",
    "/app/gallery/abc123def456",
    "/app/web/gallery/abc123def456",
    "/web/app/gallery/abc123def456",
  ])("舊路徑 %s 轉到 /，上一頁不會回到舊路徑", async (from) => {
    const router = await renderAt(from);
    expect(await screen.findByTestId("home-page")).toBeInTheDocument();
    expect(router.state.location.pathname).toBe("/");

    await act(() => router.navigate(-1));
    expect(router.state.location.pathname).toBe("/privacy");
  });
});
