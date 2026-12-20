import { useCallback, useEffect, useState } from "react";
import { useTranslation } from "react-i18next";
import { useLocation, useNavigate, useParams } from "react-router-dom";

import DownloadProgress from "../components/download/DownloadProgress";
import ImageViewer from "../components/gallery/ImageViewer";
import PhotoGrid from "../components/gallery/PhotoGrid";
import SelectionToolbar from "../components/gallery/SelectionToolbar";
import type { FetchResult, PhotoEntity } from "../lib/api/types";
import { useDownloadStore } from "../lib/stores/use-download-store";
import { useGalleryStore } from "../lib/stores/use-gallery-store";

/**
 * 相簿頁：顯示擷取到的照片，提供選取、檢視大圖與打包下載。
 *
 * 從首頁導過來時，照片放在導覽的 state 裡，載入 gallery store；
 * 直接打開網址或重新整理時 store 裡沒有這個相簿，就導回首頁（無法還原相簿狀態）。
 */
export default function GalleryPage() {
  const { t } = useTranslation();
  const location = useLocation();
  const navigate = useNavigate();
  const routeBlogId = useParams().blogId ?? "";
  const photos = useGalleryStore((s) => s.photos);
  const jobId = useGalleryStore((s) => s.jobId);
  const blogId = useGalleryStore((s) => s.blogId);
  const blogUrl = useGalleryStore((s) => s.blogUrl);
  const load = useGalleryStore((s) => s.load);
  const startPackaging = useDownloadStore((s) => s.startPackaging);
  const resetDownload = useDownloadStore((s) => s.reset);
  const downloadPhase = useDownloadStore((s) => s.downloadPhase);
  const [viewerPhoto, setViewerPhoto] = useState<{ index: number } | null>(
    null,
  );
  const navigationState = location.state as {
    fetchResult?: FetchResult;
    jobId?: string;
  } | null;
  const fetchResult = navigationState?.fetchResult;
  const resultMatchesRoute = fetchResult?.blogId === routeBlogId;
  const routeJobId = navigationState?.jobId ?? "";
  const resultMatchesNavigation =
    !fetchResult ||
    (resultMatchesRoute &&
      jobId === routeJobId &&
      blogUrl === fetchResult.blogUrl);

  useEffect(() => {
    const current = useGalleryStore.getState();
    if (fetchResult) {
      if (!resultMatchesRoute) {
        navigate("/app", { replace: true });
        return;
      }

      const isSameResult =
        current.blogId === fetchResult.blogId &&
        current.jobId === routeJobId &&
        current.blogUrl === fetchResult.blogUrl;

      if (!isSameResult) {
        load(
          fetchResult.photos,
          fetchResult.blogId,
          routeJobId,
          fetchResult.blogUrl,
        );
        resetDownload();
        setViewerPhoto(null);
      }
      return;
    }

    if (current.blogId !== routeBlogId) {
      navigate("/app", { replace: true });
    }
  }, [
    fetchResult,
    location.key,
    blogId,
    blogUrl,
    jobId,
    load,
    navigate,
    resetDownload,
    resultMatchesRoute,
    routeBlogId,
    routeJobId,
  ]);

  const handleViewPhoto = useCallback(
    (photo: PhotoEntity) => {
      const index = photos.findIndex((p) => p.id === photo.id);
      setViewerPhoto({ index });
    },
    [photos],
  );

  const handleDownloadAll = useCallback(() => {
    if (jobId) startPackaging(jobId);
  }, [jobId, startPackaging]);

  const handleDownloadSelected = useCallback(() => {
    if (!jobId) return;
    const ids = useGalleryStore.getState().selectedIds;
    const indices = photos
      .map((p, i) => (ids.has(p.id) ? i : -1))
      .filter((i) => i >= 0);
    startPackaging(jobId, indices);
  }, [jobId, photos, startPackaging]);

  const handleCloseDownload = useCallback(() => {
    resetDownload();
  }, [resetDownload]);

  if (!routeBlogId || blogId !== routeBlogId || !resultMatchesNavigation) {
    return null;
  }

  const displayUrl = blogUrl.replace(/^https?:\/\//, "");

  return (
    <div>
      {/* 文章來源標頭 */}
      <div className="animate-fade-in flex flex-wrap items-baseline gap-x-2.5 gap-y-1 px-1 pt-4 pb-1">
        <span
          className="text-[21px] text-[var(--color-on-surface)]"
          style={{ fontFamily: "var(--font-display)", fontWeight: 700 }}
        >
          {t("galleryArticleTitle", { blogId })}
        </span>
        {displayUrl && (
          <span className="min-w-0 max-w-full truncate text-[12.5px] text-[var(--color-on-surface-variant)]">
            {displayUrl}
          </span>
        )}
        <button
          type="button"
          onClick={() => navigate("/app")}
          className="ml-auto shrink-0 rounded-full px-2.5 py-1.5 text-[12.5px] font-semibold text-[var(--color-on-surface-variant)] transition-colors hover:bg-[var(--color-surface-container-high)] hover:text-[var(--color-on-surface)]"
        >
          {t("galleryChangeArticle")} →
        </button>
      </div>

      {photos.length > 0 && (
        <SelectionToolbar
          onDownloadAll={handleDownloadAll}
          onDownloadSelected={handleDownloadSelected}
        />
      )}
      <PhotoGrid onViewPhoto={handleViewPhoto} />

      {photos.length > 0 && viewerPhoto !== null && (
        <ImageViewer
          photos={photos}
          initialIndex={viewerPhoto.index}
          onClose={() => setViewerPhoto(null)}
          onDownload={(index) => {
            if (jobId) startPackaging(jobId, [index]);
          }}
        />
      )}

      {photos.length > 0 && downloadPhase !== "idle" && (
        <DownloadProgress onClose={handleCloseDownload} />
      )}
    </div>
  );
}
