import { showToast } from "../state/ui.js";

export const $ = (id) => document.getElementById(id);

export function isTyping() {
  const a = document.activeElement;
  if (!a) return false;
  return a.tagName === "INPUT" || a.tagName === "TEXTAREA" || a.tagName === "SELECT" || a.isContentEditable;
}

export function copyText(text, targetId) {
  const value = String(text || "");
  const fallback = () => {
    if (targetId) {
      const target = $(targetId);
      if (target) {
        target.focus();
        target.select();
        try { document.execCommand("copy"); showToast("已复制", "ok"); return; } catch (err) { void err; }
      }
    }
    showToast("复制失败，请手动选择文本", "warn");
  };
  if (navigator.clipboard && navigator.clipboard.writeText) {
    navigator.clipboard.writeText(value).then(() => showToast("已复制", "ok")).catch(() => fallback());
    return;
  }
  fallback();
}

export function downloadText(name, content, mime) {
  const blob = new Blob([content], { type: mime || "application/octet-stream" });
  const url = URL.createObjectURL(blob);
  const a = document.createElement("a");
  a.href = url;
  a.download = name;
  a.hidden = true;
  document.body.appendChild(a);
  a.click();
  a.remove();
  window.setTimeout(() => URL.revokeObjectURL(url), 1500);
}
