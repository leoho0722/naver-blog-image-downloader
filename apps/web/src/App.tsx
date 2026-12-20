import { RouterProvider } from "react-router-dom";

import { createAppRouter } from "./routes";

/** 整個網站共用的路由器，在模組載入時建立一次 */
const router = createAppRouter();

/** 網站的根元件：把路由器交給 React Router，由它依網址顯示對應的頁面 */
export default function App() {
  return <RouterProvider router={router} />;
}
