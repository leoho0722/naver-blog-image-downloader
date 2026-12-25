/** API 的基底網址（不含 stage），建置時從 VITE_API_BASE_URL 讀入；`/` 代表網站自己的網域 */
const BASE_URL = import.meta.env.VITE_API_BASE_URL;
/** API Gateway 的 stage 名稱（例如 test），建置時從 VITE_API_STAGE 讀入；可以不設定 */
const STAGE = import.meta.env.VITE_API_STAGE;

if (!BASE_URL) {
  throw new Error("VITE_API_BASE_URL 未設定，請在 .env 中定義");
}

/**
 * 所有 API 請求的網址前綴，後面再接 /api/... 這類路徑。
 *
 * 有 stage 時接在基底網址後面；基底網址是 `/` 而且沒有 stage 時是空字串，請求就送到網站自己的網域。
 */
export const API_BASE_URL = `${BASE_URL.replace(/\/$/, "")}${STAGE ? `/${STAGE}` : ""}`;
