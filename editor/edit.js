import { groupDraft } from "./groups.js";

const editor = document.querySelector("#editor");
const draft = document.querySelector("#draft");
const fields = draft.querySelector("fieldset");
const feedback = document.querySelector("#feedback");
const currentBook = document.querySelector("#current");
const review = document.querySelector("#review");
const save = document.querySelector("#save");
let confirmation;
let updated;

const authors = groupDraft("author", clearReview);
const series = groupDraft("series", clearReview);
editor.hidden = false;

function clearReview() {
  confirmation = undefined;
  review.hidden = true;
  feedback.textContent = "";
  currentBook.hidden = true;
}
draft.addEventListener("input", clearReview);
draft.addEventListener("submit", event => {
  event.preventDefault();
  submitEdit(false);
});
save.addEventListener("click", () => submitEdit(true));

async function submitEdit(saving) {
  if (fields.disabled || authors.editing() || series.editing()) return;
  if (updated) {
    // Only adopt the new baseline on an explicit request for another review.
    draft.dataset.revision = updated.Revision;
    updated = undefined;
  }
  const body = new URLSearchParams(new FormData(draft));
  authors.appendTo(body);
  series.appendTo(body);
  body.set("revision", draft.dataset.revision);
  if (saving) body.set("review", confirmation);
  fields.disabled = true;
  feedback.textContent = saving ? "Saving…" : "Checking changes…";
  try {
    const response = await fetch(location.pathname + (saving ? "/save" : "/preview"), {
      method: "POST", mode: "same-origin", redirect: "error", headers: { "X-Editor": "1" }, body
    });
    if (!response.ok) {
      clearReview();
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
        authors.refresh(updated.Authors);
        series.refresh(updated.Series);
        feedback.textContent = "Review expired. Compare your draft with the current book, check shared authors and series, then review again.";
        return;
      }
      if (response.status >= 500) currentBook.hidden = false;
      if (!response.headers.get("content-type")?.startsWith("text/plain")) throw Error();
      feedback.textContent = await response.text();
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
    document.querySelector("#save-effect").textContent = result.CatalogOnly
      ? "Only the catalog changes. The EPUB file stays unchanged."
      : "Saving updates the catalog and replaces the EPUB " + result.Version + " file.";
    series.review(result.Series);
    authors.review(result.Authors);
    document.querySelector("#warnings").textContent = (result.Warnings || []).join(" ");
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
