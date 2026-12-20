import { create } from "zustand";

import type { PhotoEntity } from "../api/types";

/** 相簿頁的狀態與動作 */
interface GalleryState {
  /** 相簿裡的照片 */
  photos: PhotoEntity[];
  /** 文章網址算出的識別碼 */
  blogId: string;
  /** 文章網址；沒有時是空字串 */
  blogUrl: string;
  /** 這批照片所屬的任務編號，打包時用它向後端指定任務 */
  jobId: string;
  /** 目前選取的照片 id */
  selectedIds: Set<string>;
  /** 是否在選取模式 */
  isSelectMode: boolean;

  /** 載入一批新的照片，並清掉選取、離開選取模式 */
  load: (
    photos: PhotoEntity[],
    blogId: string,
    jobId: string,
    blogUrl?: string,
  ) => void;
  /** 切換選取模式；離開時一併清掉選取 */
  toggleSelectMode: () => void;
  /** 選取或取消選取一張照片 */
  toggleSelection: (id: string) => void;
  /** 選取全部照片 */
  selectAll: () => void;
  /** 清掉所有選取，但不離開選取模式 */
  clearSelection: () => void;
}

/** 相簿頁的 store：保存照片與選取狀態 */
export const useGalleryStore = create<GalleryState>((set, get) => ({
  photos: [],
  blogId: "",
  blogUrl: "",
  jobId: "",
  selectedIds: new Set(),
  isSelectMode: false,

  load: (photos, blogId, jobId, blogUrl = "") =>
    set({
      photos,
      blogId,
      jobId,
      blogUrl,
      selectedIds: new Set(),
      isSelectMode: false,
    }),

  toggleSelectMode: () => {
    const { isSelectMode } = get();
    if (isSelectMode) {
      set({ isSelectMode: false, selectedIds: new Set() });
    } else {
      set({ isSelectMode: true });
    }
  },

  toggleSelection: (id) => {
    const { selectedIds } = get();
    const next = new Set(selectedIds);
    if (next.has(id)) {
      next.delete(id);
    } else {
      next.add(id);
    }
    set({ selectedIds: next });
  },

  selectAll: () => {
    const { photos } = get();
    set({ selectedIds: new Set(photos.map((p) => p.id)) });
  },

  clearSelection: () => set({ selectedIds: new Set() }),
}));
