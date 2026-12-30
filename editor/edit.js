const editor = document.querySelector("#editor");
const draft = document.querySelector("#draft");
const fields = draft.querySelector("fieldset");
const feedback = document.querySelector("#feedback");
const currentBook = document.querySelector("#current");
const review = document.querySelector("#review");
const save = document.querySelector("#save");
let confirmation;
let updated;

editor.hidden = false;
editor.addEventListener("toggle", () => {
  // Keep import status beside the save control while the editor is open.
  if (editor.open) draft.insertBefore(activity, feedback);
  else document.querySelector("main").prepend(activity);
});

function clearReview() {
  confirmation = undefined;
  review.hidden = true;
  feedback.textContent = "";
  currentBook.hidden = true;
}
draft.addEventListener("input", clearReview);
draft.addEventListener("submit", event => {
  event.preventDefault();
  submitTitle(false);
});
save.addEventListener("click", () => submitTitle(true));

async function submitTitle(saving) {
  if (fields.disabled) return;
  if (updated) {
    // Only adopt the new baseline on an explicit request for another review.
    draft.dataset.revision = updated.Revision;
    updated = undefined;
  }
  const body = new URLSearchParams(new FormData(draft));
  body.set("revision", draft.dataset.revision);
  if (saving) body.set("review", confirmation);
  fields.disabled = true;
  feedback.textContent = saving ? "Saving…" : "Checking changes…";
  try {
    const response = await fetch(location.pathname + (saving ? "/save" : "/preview"), {
      method: "POST", mode: "same-origin", redirect: "error", headers: { "X-Editor": "1" }, body
    });
    if (!response.ok) {
      if (response.status !== 423) clearReview();
      if (response.status === 409) {
        updated = await response.json();
        document.title = updated.Title + " · Ebook Manager";
        const back = document.querySelector(".back");
        const library = new URL(back.href);
        library.searchParams.delete("page");
        back.href = library;
        document.querySelector("h1").textContent = updated.Title;
        document.querySelector(".heading bdi").textContent = updated.Sort;
        document.querySelector("#old-title").textContent = updated.Title;
        document.querySelector("#old-sort").textContent = updated.Sort;
        feedback.textContent = "Review expired. Compare your draft with the current book above, then review again.";
        return;
      }
      if (response.status >= 500) currentBook.hidden = false;
      if (!response.headers.get("content-type")?.startsWith("text/plain")) throw Error();
      feedback.textContent = await response.text();
      if (response.status === 423) checkImport();
      return;
    }
    if (saving) {
      if (response.status !== 204) throw Error();
      clearReview();
      feedback.textContent = "Saved. Reloading book…";
      // The edit may remove the last match on this page.
      const url = new URL(location.href);
      url.searchParams.delete("page");
      location.replace(url);
      return;
    }
    const result = await response.json();
    clearReview();
    document.querySelector("#new-title").textContent = result.Title;
    document.querySelector("#new-sort").textContent = result.Sort;
    document.querySelector("#version").textContent = result.Version;
    confirmation = result.Review;
    review.hidden = false;
    review.querySelector("h2").focus();
  } catch {
    clearReview();
    currentBook.hidden = !saving;
    feedback.textContent = saving ? "Save outcome unknown. Check the current book before retrying." : "Could not load the preview. Try again.";
  } finally {
    fields.disabled = false;
  }
}
