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

const EMPTY_RESULT: FetchResult = {
  photos: [],
  blogId: "sample-post",
  blogUrl: "https://blog.naver.com/sample-post",
  totalImages: 0,
  failureDownloads: 0,
};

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

function CurrentPath() {
  const location = useLocation();
  return <output data-testid="current-path">{location.pathname}</output>;
}

function RouteSwitchControls() {
  const navigate = useNavigate();

  return (
    <>
      <GalleryPage />
      <button
        type="button"
        onClick={() =>
          navigate("/app/gallery/photo-post", {
            state: { fetchResult: PHOTO_RESULT, jobId: "photo-job-001" },
          })
        }
      >
        open-photo-result
      </button>
      <button
        type="button"
        onClick={() =>
          navigate("/app/gallery/photo-post", {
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

function renderGallery(path: string, state?: unknown, page = <GalleryPage />) {
  const entry = state === undefined ? path : { pathname: path, state };

  return render(
    <MemoryRouter initialEntries={[entry]}>
      <CurrentPath />
      <Routes>
        <Route
          path="/app"
          element={<div data-testid="input-page">blog input</div>}
        />
        <Route path="/app/gallery/:blogId" element={page} />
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
    renderGallery("/app/gallery/sample-post", {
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
      expect(screen.getByTestId("current-path")).toHaveTextContent("/app"),
    );
  });

  // spectra-scenario: web-photo-gallery / Open the gallery without a result
  // spectra-scenario: web-photo-gallery / Open the gallery without a result / Open a gallery URL in a fresh tab
  it("returns to the input page when a fresh gallery URL has no result", async () => {
    renderGallery("/app/gallery/sample-post");

    expect(await screen.findByTestId("input-page")).toBeInTheDocument();
    expect(screen.getByTestId("current-path")).toHaveTextContent("/app");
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

    renderGallery("/app/gallery/sample-post");

    expect(await screen.findByTestId("input-page")).toBeInTheDocument();
    expect(
      screen.queryByRole("img", { name: "first.jpg" }),
    ).not.toBeInTheDocument();
  });

  it("returns to input when navigation state belongs to another article", async () => {
    useGalleryStore
      .getState()
      .load([], "sample-post", "empty-job-001", EMPTY_RESULT.blogUrl);

    renderGallery("/app/gallery/sample-post", {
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
      "/app/gallery/sample-post",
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

    renderGallery("/app/gallery/photo-post", {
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
