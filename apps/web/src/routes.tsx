import { createBrowserRouter, Navigate } from "react-router-dom";

import AppLayout from "./components/layout/AppLayout";
import PublicLayout from "./components/layout/PublicLayout";
import ScrollToTopOutlet from "./components/layout/ScrollToTopOutlet";
import GalleryPage from "./pages/GalleryPage";
import HomePage from "./pages/HomePage";
import NotFoundPage from "./pages/NotFoundPage";
import PrivacyPolicyPage from "./pages/PrivacyPolicyPage";

/**
 * 只為了相容舊書籤與舊連結而保留的路徑，全部轉到首頁。
 *
 * 舊的相簿路徑不帶 blogId：直接開啟的相簿沒有照片資料，帶了也還原不出相簿。
 */
const LEGACY_PATHS = [
  "/app",
  "/app/web",
  "/web/app",
  "/web",
  "/intro/web",
  "/intro/mobile",
  "/app/gallery/:blogId",
  "/app/web/gallery/:blogId",
  "/web/app/gallery/:blogId",
];

/**
 * 兩層 React Router 配置：
 *  - AppLayout 放首頁（下載器與介紹內容）與相簿
 *  - PublicLayout 放隱私權政策與 404 頁面
 *
 * 最外層的 ScrollToTopOutlet 讓開啟新頁面時從頂端開始。
 * 舊路徑以 <Navigate replace> 轉址，不留在瀏覽紀錄裡。
 */
export const appRoutes = [
  {
    Component: ScrollToTopOutlet,
    children: [
      {
        Component: AppLayout,
        children: [
          { path: "/", Component: HomePage },
          { path: "/gallery/:blogId", Component: GalleryPage },
        ],
      },
      {
        Component: PublicLayout,
        children: [
          { path: "/privacy", Component: PrivacyPolicyPage },
          { path: "*", Component: NotFoundPage },
        ],
      },
      ...LEGACY_PATHS.map((path) => ({
        path,
        element: <Navigate to="/" replace />,
      })),
    ],
  },
];

/**
 * 建立整個網站的路由器。
 *
 * basename 是網站所在的路徑前綴，預設讀建置時的 BASE_URL（由 VITE_BASE_PATH 設定，沒設時是 /）。
 */
export function createAppRouter(basename = import.meta.env.BASE_URL) {
  return createBrowserRouter(appRoutes, { basename });
}
