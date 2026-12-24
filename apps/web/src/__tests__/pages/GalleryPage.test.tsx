import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import {
  MemoryRouter,
  Route,
  Routes,
  useLocation,
  useNavigate,
} from "react-router-dom";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import GalleryPage from "../../pages/GalleryPage";
import type { FetchResult } from "../../lib/api/types";
import { useDownloadStore } from "../../lib/stores/use-download-store";
import { useGalleryStore } from "../../lib/stores/use-gallery-store";

vi.mock("react-i18next", () => ({
  useTranslation: () => ({ t: (key: string) => key }),
}));

/** 沒有任何照片的擷取結果 */
const EMPTY_RESULT: FetchResult = {
  photos: [],
  blogId: "sample-post",
  blogUrl: "https://blog.naver.com/sample-post",
  totalImages: 0,
  failureDownloads: 0,
};

/** 有兩張照片的擷取結果 */
const PHOTO_RESULT: FetchResult = {
  photos: [
    { id: "photo-0", url: "https://img.example/0.jpg", filename: "first.jpg" },
    { id: "photo-1", url: "https://img.example/1.jpg", filename: "second.jpg" },
  ],
  blogId: "photo-post",
  blogUrl: "https://blog.naver.com/photo-post",
  totalImages: 2,
  failureDownloads: 0,
};

/** 和 PHOTO_RESULT 同一篇文章、但照片換成另一張的擷取結果，用來模擬重新擷取同一篇 */
const UPDATED_PHOTO_RESULT: FetchResult = {
  ...PHOTO_RESULT,
  photos: [
    {
      id: "photo-updated",
      url: "https://img.example/updated.jpg",
      filename: "updated.jpg",
    },
  ],
};

/** 把目前的路徑顯示在畫面上，讓測試確認有沒有被導回首頁 */
function CurrentPath() {
  const location = useLocation();
  return <output data-testid="current-path">{location.pathname}</output>;
}

/** 相簿頁加上三個按鈕：導到兩種擷取結果，以及回到上一頁，用來測試同一個網址換了結果時的行為 */
function RouteSwitchControls() {
  const navigate = useNavigate();

  return (
    <>
      <GalleryPage />
      <button
        type="button"
        onClick={() =>
          navigate("/gallery/photo-post", {
            state: { fetchResult: PHOTO_RESULT, jobId: "photo-job-001" },
          })
        }
      >
        open-photo-result
      </button>
      <button
        type="button"
        onClick={() =>
          navigate("/gallery/photo-post", {
            state: {
              fetchResult: UPDATED_PHOTO_RESULT,
              jobId: "photo-job-002",
            },
          })
        }
      >
        open-updated-photo-result
      </button>
      <button type="button" onClick={() => navigate(-1)}>
        restore-previous-result
      </button>
    </>
  );
}

/** 以指定的路徑與導覽 state 渲染相簿頁（也可以換成別的元件），/ 渲染成代表首頁的佔位元素 */
function renderGallery(path: string, state?: unknown, page = <GalleryPage />) {
  const entry = state === undefined ? path : { pathname: path, state };

  return render(
    <MemoryRouter initialEntries={[entry]}>
      <CurrentPath />
      <Routes>
        <Route
          path="/"
          element={<div data-testid="input-page">blog input</div>}
        />
        <Route path="/gallery/:blogId" element={page} />
      </Routes>
    </MemoryRouter>,
  );
}

describe("GalleryPage", () => {
  beforeEach(() => {
    useGalleryStore.getState().load([], "", "", "");
    useDownloadStore.getState().reset();
  });

  afterEach(() => {
    vi.restoreAllMocks();
  });

  // spectra-scenario: web-photo-gallery / No photos returned from fetch
  it("shows an empty gallery without download or selection actions", async () => {
    renderGallery("/gallery/sample-post", {
      fetchResult: EMPTY_RESULT,
      jobId: "empty-job-001",
    });

    expect(await screen.findByText("galleryEmpty")).toBeInTheDocument();
    for (const action of [
      "gallerySelectMode",
      "gallerySelectAll",
      "downloadAll",
      "downloadSelected",
      "downloadSingle",
    ]) {
      expect(
        screen.queryByRole("button", { name: action }),
      ).not.toBeInTheDocument();
    }
    expect(useGalleryStore.getState()).toMatchObject({
      blogId: "sample-post",
      jobId: "empty-job-001",
    });

    fireEvent.click(
      screen.getByRole("button", { name: "galleryChangeArticle →" }),
    );
    await waitFor(() =>
      expect(screen.getByTestId("current-path")).toHaveTextContent(/^\/$/),
    );
  });

  // spectra-scenario: web-app-foundation / Direct deep-link to gallery without state
  // spectra-scenario: web-photo-gallery / Open the gallery without a result
  // spectra-scenario: web-photo-gallery / Open the gallery without a result / Open a gallery URL in a fresh tab
  it("returns to the input page when a fresh gallery URL has no result", async () => {
    renderGallery("/gallery/sample-post");

    expect(await screen.findByTestId("input-page")).toBeInTheDocument();
    expect(screen.getByTestId("current-path")).toHaveTextContent(/^\/$/);
  });

  it("does not show a retained result on a different article path", async () => {
    useGalleryStore
      .getState()
      .load(
        PHOTO_RESULT.photos,
        PHOTO_RESULT.blogId,
        "photo-job-001",
        PHOTO_RESULT.blogUrl,
      );

    renderGallery("/gallery/sample-post");

    expect(await screen.findByTestId("input-page")).toBeInTheDocument();
    expect(
      screen.queryByRole("img", { name: "first.jpg" }),
    ).not.toBeInTheDocument();
  });

  it("returns to input when navigation state belongs to another article", async () => {
    useGalleryStore
      .getState()
      .load([], "sample-post", "empty-job-001", EMPTY_RESULT.blogUrl);

    renderGallery("/gallery/sample-post", {
      fetchResult: PHOTO_RESULT,
      jobId: "photo-job-001",
    });

    expect(await screen.findByTestId("input-page")).toBeInTheDocument();
    expect(
      screen.queryByRole("img", { name: "first.jpg" }),
    ).not.toBeInTheDocument();
  });

  it("loads the matching navigation result when the mounted route changes and returns", async () => {
    renderGallery(
      "/gallery/sample-post",
      { fetchResult: EMPTY_RESULT, jobId: "empty-job-001" },
      <RouteSwitchControls />,
    );

    expect(await screen.findByText("galleryEmpty")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "open-photo-result" }));
    expect(
      await screen.findByRole("img", { name: "first.jpg" }),
    ).toBeInTheDocument();
    expect(useGalleryStore.getState().jobId).toBe("photo-job-001");

    fireEvent.click(
      screen.getByRole("button", { name: "open-updated-photo-result" }),
    );
    expect(
      await screen.findByRole("img", { name: "updated.jpg" }),
    ).toBeInTheDocument();
    expect(
      screen.queryByRole("img", { name: "first.jpg" }),
    ).not.toBeInTheDocument();
    expect(useGalleryStore.getState().jobId).toBe("photo-job-002");

    fireEvent.click(
      screen.getByRole("button", { name: "restore-previous-result" }),
    );
    expect(
      await screen.findByRole("img", { name: "first.jpg" }),
    ).toBeInTheDocument();
    expect(useGalleryStore.getState().jobId).toBe("photo-job-001");

    fireEvent.click(
      screen.getByRole("button", { name: "restore-previous-result" }),
    );
    expect(await screen.findByText("galleryEmpty")).toBeInTheDocument();
    expect(useGalleryStore.getState()).toMatchObject({
      blogId: "sample-post",
      jobId: "empty-job-001",
    });
  });

  it("keeps photo selection and packaging indices tied to the current job", async () => {
    const startPackaging = vi
      .spyOn(useDownloadStore.getState(), "startPackaging")
      .mockResolvedValue(undefined);

    renderGallery("/gallery/photo-post", {
      fetchResult: PHOTO_RESULT,
      jobId: "photo-job-001",
    });

    const firstPhoto = await screen.findByRole("button", { name: "first.jpg" });
    fireEvent.click(screen.getByRole("button", { name: "gallerySelectMode" }));
    fireEvent.click(firstPhoto);
    expect(firstPhoto).toHaveAttribute("aria-pressed", "true");

    fireEvent.click(screen.getByRole("button", { name: "downloadSelected" }));
    expect(startPackaging).toHaveBeenCalledWith("photo-job-001", [0]);
  });
});
