/**
 * 由部落格文章網址算出相簿頁用的識別碼：網址的 SHA-256 雜湊取前 16 個十六進位字元。
 *
 * 同一個網址永遠得到同一個識別碼，相簿頁的網址 /app/gallery/:blogId 用的就是它。
 */
export async function blogId(blogUrl: string): Promise<string> {
  const data = new TextEncoder().encode(blogUrl);
  const hashBuffer = await crypto.subtle.digest("SHA-256", data);
  const hashArray = Array.from(new Uint8Array(hashBuffer));
  const hashHex = hashArray
    .map((b) => b.toString(16).padStart(2, "0"))
    .join("");
  return hashHex.substring(0, 16);
}
