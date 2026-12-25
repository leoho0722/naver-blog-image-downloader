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

/** 以記憶體路由器從指定路徑開始渲染整個網站的路由，回傳路由器讓測試檢查目前的位置。 */
async function renderAt(path: string) {
  const { appRoutes } = await import("../routes");
  const router = createMemoryRouter(appRoutes, {
    initialEntries: [path],
  });
  render(<RouterProvider router={router} />);
  return router;
}

/** 取代 jsdom 沒有實作的 window.scrollTo，並記錄換頁時有沒有捲回頂端 */
const mockScrollTo = vi.fn();

describe("routes.tsx 的路由", () => {
  beforeEach(() => {
    mockScrollTo.mockClear();
    vi.stubGlobal("scrollTo", mockScrollTo);
  });

  // spectra-scenario: web-app-foundation / 開啟新頁面時從頂端開始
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
  // spectra-scenario: web-legacy-redirects / 舊路徑顯示 404 頁面
  // spectra-scenario: web-legacy-redirects / 舊路徑顯示 404 頁面 / 不再轉址的舊路徑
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
  ])("舊路徑 %s 不轉址，顯示有回首頁按鈕的 404 頁面", async (path) => {
    const router = await renderAt(path);
    expect(await screen.findByText("notFound.title")).toBeInTheDocument();
    expect(router.state.location.pathname).toBe(path);
    expect(
      screen.getByRole("link", { name: "notFound.ctaHome" }),
    ).toHaveAttribute("href", "/");
  });

  // spectra-scenario: web-app-foundation / Router basename tracks Vite base path
  // spectra-scenario: web-app-foundation / Local dev build uses root base path
  it.each(["/naver-blog-image-downloader/", "/"])(
    "建置時的路徑前綴是 %s 時，路由器使用同一個前綴",
    async (basePath) => {
      vi.stubEnv("BASE_URL", basePath);
      window.history.replaceState(null, "", `${basePath}privacy`);
      const { createAppRouter } = await import("../routes");
      const router = createAppRouter();
      try {
        expect(router.basename).toBe(basePath);
        expect(router.state.matches.at(-1)?.route.path).toBe("/privacy");
      } finally {
        router.dispose();
        window.history.replaceState(null, "", "/");
        vi.unstubAllEnvs();
      }
    },
  );
});
