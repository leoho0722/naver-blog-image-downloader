import { useCallback, useRef } from "react";
import { useTranslation } from "react-i18next";

import type { PhotoEntity } from "../../lib/api/types";
import { useGalleryStore } from "../../lib/stores/use-gallery-store";

import PhotoCard from "./PhotoCard";

/** PhotoGrid 從 GalleryPage 收到的參數 */
interface PhotoGridProps {
  /** 不在選取模式時，使用者按下照片要打開檢視器，參數是被按下的照片 */
  onViewPhoto: (photo: PhotoEntity) => void;
}

/**
 * 相簿的照片格線：依螢幕寬度排成 2 到 4 欄，相簿是空的時顯示提示文字。
 *
 * 照片與選取狀態直接讀 gallery store；選取模式下按照片是切換選取，否則打開檢視器。
 */
export default function PhotoGrid({ onViewPhoto }: PhotoGridProps) {
  const { t } = useTranslation();
  const photos = useGalleryStore((s) => s.photos);
  const isSelectMode = useGalleryStore((s) => s.isSelectMode);
  const selectedIds = useGalleryStore((s) => s.selectedIds);
  const toggleSelection = useGalleryStore((s) => s.toggleSelection);

  const isSelectModeRef = useRef(isSelectMode);
  isSelectModeRef.current = isSelectMode;

  const handleView = useCallback(
    (photo: PhotoEntity) => {
      if (isSelectModeRef.current) {
        toggleSelection(photo.id);
      } else {
        onViewPhoto(photo);
      }
    },
    [toggleSelection, onViewPhoto],
  );

  const stableToggle = useCallback(
    (id: string) => toggleSelection(id),
    [toggleSelection],
  );

  if (photos.length === 0) {
    return (
      <div className="flex min-h-[40vh] items-center justify-center">
        <p className="text-[var(--color-on-surface-variant)]">
          {t("galleryEmpty")}
        </p>
      </div>
    );
  }

  return (
    <div
      className={`grid grid-cols-2 gap-[13px] pt-3.5 pb-24 sm:grid-cols-3 md:grid-cols-4 ${
        isSelectMode ? "select-mode" : ""
      }`}
    >
      {photos.map((photo, index) => (
        <PhotoCard
          key={photo.id}
          photo={photo}
          index={index}
          isSelectMode={isSelectMode}
          isSelected={selectedIds.has(photo.id)}
          onToggleSelection={stableToggle}
          onView={handleView}
        />
      ))}
    </div>
  );
}
