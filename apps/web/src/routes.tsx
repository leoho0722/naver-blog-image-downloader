import { createBrowserRouter } from "react-router-dom";

import AppLayout from "./components/layout/AppLayout";
import PublicLayout from "./components/layout/PublicLayout";
import ScrollToTopOutlet from "./components/layout/ScrollToTopOutlet";
import GalleryPage from "./pages/GalleryPage";
import HomePage from "./pages/HomePage";
import NotFoundPage from "./pages/NotFoundPage";
import PrivacyPolicyPage from "./pages/PrivacyPolicyPage";

/**
 * 兩層 React Router 配置：
 *  - AppLayout 放首頁（下載器與介紹內容）與相簿
 *  - PublicLayout 放隱私權政策與 404 頁面
 *
 * 最外層的 ScrollToTopOutlet 讓開啟新頁面時從頂端開始。
 * 其他路徑都由 * 路由顯示 404 頁面，不轉址。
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
