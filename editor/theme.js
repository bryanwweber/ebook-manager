// Apply the choice before the stylesheet paints either library page.
const systemTheme = window.matchMedia("(prefers-color-scheme: dark)");
let theme = "auto";
try {
  const saved = localStorage.getItem("ebook-theme");
  if (saved === "dark" || saved === "light") theme = saved;
} catch { /* Storage may be unavailable in private browsing. */ }

function applyTheme() {
  const dark = theme === "dark" || (theme === "auto" && systemTheme.matches);
  document.documentElement.dataset.theme = dark ? "dark" : "light";
}
applyTheme();
systemTheme.addEventListener("change", applyTheme);
document.addEventListener("DOMContentLoaded", () => {
  const picker = document.querySelector("#theme");
  picker.value = theme;
  picker.hidden = false;
  picker.addEventListener("change", () => {
    theme = picker.value;
    applyTheme();
    try { localStorage.setItem("ebook-theme", theme); } catch { /* Use this page only. */ }
  });
});
