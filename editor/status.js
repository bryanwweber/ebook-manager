// Keep the book icon if a stored cover is missing or unreadable.
for (const image of document.querySelectorAll(".cover img")) {
  image.addEventListener("error", () => image.hidden = true);
  if (image.complete && !image.naturalWidth) image.hidden = true;
}

const activity = document.querySelector("#activity");
const message = document.querySelector("#message");
const refresh = document.querySelector("#refresh");
let request;

async function checkImport() {
  request?.abort();
  const current = new AbortController();
  request = current;
  const timeout = setTimeout(() => current.abort(), 10000);
  try {
    const response = await fetch("/manage/importing", { signal: current.signal });
    if (!response.ok) throw Error();
    const importing = await response.json();
    if (current !== request) return;
    if (typeof importing !== "boolean") throw Error();
    if (activity.hidden && !importing) return;
    const button = document.querySelector("#save");
    if (button) button.disabled = importing;
    activity.hidden = false;
    const busy = button ? "Import in progress. Keep editing and save when it finishes." : "Import in progress. You can still browse.";
    message.textContent = importing ? busy : "No import in progress.";
  } catch {
    if (current !== request) return;
    activity.hidden = false;
    message.textContent = "Could not check import status.";
  } finally {
    clearTimeout(timeout);
    if (current === request) request = null;
  }
}
refresh.hidden = false;
refresh.addEventListener("click", checkImport);
window.addEventListener("focus", checkImport);
window.addEventListener("pageshow", checkImport);
setInterval(() => {
  if (!document.hidden && !request) checkImport();
}, 15000);
