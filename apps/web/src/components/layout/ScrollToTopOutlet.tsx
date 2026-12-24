import { useLayoutEffect } from "react";
import { Outlet, useLocation, useNavigationType } from "react-router-dom";

/**
 * 包住整個網站的路由：開啟新頁面時捲回頂端，再顯示對應的版面。
 *
 * 換頁不會重新載入網頁，瀏覽器會留在原本的捲動位置；首頁很長，不處理的話，
 * 從首頁下方開啟相簿或隱私政策會停在頁面中段。
 * 按上一頁、下一頁與重新整理時不捲動，由瀏覽器還原原本的位置。
 */
export default function ScrollToTopOutlet() {
  const { key } = useLocation();
  const navigationType = useNavigationType();

  useLayoutEffect(() => {
    if (navigationType !== "POP") {
      window.scrollTo(0, 0);
    }
  }, [key, navigationType]);

  return <Outlet />;
}
