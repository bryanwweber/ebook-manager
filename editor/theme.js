// Apply the choice before the stylesheet paints either library page.
const systemTheme = window.matchMedia("(prefers-color-scheme: dark)");
let theme = "auto";
let pageOnly = false;

function restoreTheme() {
  if (!pageOnly) {
    try {
      const saved = localStorage.getItem("ebook-theme");
      theme = saved === "dark" || saved === "light" ? saved : "auto";
    } catch { pageOnly = true; }
  }
  applyTheme();
}

function applyTheme() {
  const dark = theme === "dark" || (theme === "auto" && systemTheme.matches);
  document.documentElement.dataset.theme = dark ? "dark" : "light";
}
restoreTheme();
systemTheme.addEventListener("change", applyTheme);
document.addEventListener("DOMContentLoaded", () => {
  // Keep the book icon if a stored cover is missing or unreadable.
  for (const image of document.querySelectorAll(".cover img")) {
    image.addEventListener("error", () => image.hidden = true);
    if (image.complete && !image.naturalWidth) image.hidden = true;
  }

  const picker = document.querySelector("#theme");
  picker.value = theme;
  picker.hidden = false;
  picker.addEventListener("change", () => {
    theme = picker.value;
    applyTheme();
    try { localStorage.setItem("ebook-theme", theme); } catch { pageOnly = true; }
  });
  // History navigation can restore old form values just after pageshow.
  window.addEventListener("pageshow", () => setTimeout(() => {
    restoreTheme();
    picker.value = theme;
  }, 0));
});
