/** HTML layout of the portal's mails (shared by the built-in templates and ad-hoc messages). */

export function escapeHtml(text: string): string {
  return text.replace(/[&<>"']/g, (ch) => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;" })[ch]!);
}

/** One branded, table-based (mail-client safe) card. Every argument is HTML-escaped. */
export function renderEmail(site: string, title: string, lines: string[], action?: { label: string; url: string }, code?: string): string {
  const paragraphs = lines.map((l) => `<p style="margin:0 0 12px;color:#334155;font-size:14px;line-height:22px">${escapeHtml(l)}</p>`).join("");
  const codeBlock = code
    ? `<div style="margin:18px 0;padding:14px 0;border-radius:10px;background:#f1f5f9;text-align:center;font:600 28px/1 ui-monospace,Menlo,Consolas,monospace;letter-spacing:8px;color:#0f172a">${escapeHtml(code)}</div>`
    : "";
  const button = action
    ? `<a href="${escapeHtml(action.url)}" style="display:inline-block;margin:8px 0 16px;padding:11px 22px;border-radius:10px;background:#0f766e;color:#ffffff;text-decoration:none;font-weight:600;font-size:14px">${escapeHtml(action.label)}</a><p style="margin:0;color:#94a3b8;font-size:12px;word-break:break-all">${escapeHtml(action.url)}</p>`
    : "";
  return `<!doctype html><html><body style="margin:0;background:#f8fafc;font-family:-apple-system,Segoe UI,Roboto,'PingFang SC','Microsoft YaHei',sans-serif">
<table role="presentation" width="100%" cellpadding="0" cellspacing="0" style="padding:32px 12px"><tr><td align="center">
<table role="presentation" width="100%" cellpadding="0" cellspacing="0" style="max-width:520px;background:#ffffff;border:1px solid #e2e8f0;border-radius:16px">
<tr><td style="padding:22px 28px;border-bottom:1px solid #e2e8f0;font-weight:700;font-size:16px;color:#0f766e">${escapeHtml(site)}</td></tr>
<tr><td style="padding:24px 28px"><h1 style="margin:0 0 16px;font-size:18px;color:#0f172a">${escapeHtml(title)}</h1>${paragraphs}${codeBlock}${button}</td></tr>
</table></td></tr></table></body></html>`;
}
