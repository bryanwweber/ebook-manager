import { hardcoverLookup } from "./hardcover.js";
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
const resetLookup = hardcoverLookup(draft, authors, series, clearReview, () => updated?.Revision ?? draft.dataset.revision);
const identifiers = draft.querySelectorAll("#identifiers [data-key]");
const editionURL = document.querySelector("#edition-url");
const editionStatus = document.querySelector("#edition-url-status");
const editionID = draft.elements.hardcover_edition;
const editionHint = editionStatus.textContent;

// The URL has no form name. Only the numeric ID participates in review and Save.
editionURL.addEventListener("input", event => {
  const value = editionURL.value.trim();
  // Backspacing through the URL must not turn each shorter suffix into a new ID.
  if (event.inputType?.startsWith("delete")) {
    editionStatus.textContent = value ? "The edition ID is unchanged." : editionHint;
    return;
  }
  const match = /^https:\/\/(?:www\.)?hardcover\.app\/(?:books\/[^/?#\s]+\/editions|id\/editions?)\/(\d+)\/?(?:[?#].*)?$/i.exec(value);
  if (!match || Number(match[1]) < 1 || Number(match[1]) > 2147483647) {
    editionStatus.textContent = value ? "Paste a Hardcover edition link. The ID is unchanged." : editionHint;
    return;
  }
  editionID.value = String(Number(match[1]));
  resetLookup();
  editionStatus.textContent = "Filled edition ID " + editionID.value + ".";
});

function clearEditionURL() {
  editionURL.value = "";
  editionStatus.textContent = editionHint;
}
editionID.addEventListener("input", clearEditionURL);
editor.hidden = false;
updateLinks();

function updateLinks() {
  function search(link, terms) {
    link.hidden = !terms;
    link.textContent = terms + " ↗";
    link.href = "https://hardcover.app/search?" + new URLSearchParams({q: terms, type: "Books"});
  }
  const links = draft.querySelector("#isbn-search");
  links.replaceChildren();
  for (const line of draft.elements.isbn.value.split("\n")) {
    const number = line.replace(/[ -]/g, "");
    if (!number) continue;
    const link = document.createElement("a");
    link.target = "_blank";
    link.rel = "noreferrer";
    search(link, number);
    links.append(link);
  }
  search(draft.querySelector("#title-search"), [draft.elements.title.value.trim(), ...authors.names()].join(" ").trim());
  for (const kind of ["book", "edition"]) {
    const link = draft.querySelector("#check-" + kind);
    const id = draft.elements["hardcover_" + kind].value.trim();
    link.hidden = !/^\d+$/.test(id) || Number(id) < 1 || Number(id) > 2147483647;
    if (!link.hidden) link.href = "https://hardcover.app/id/" + kind + "/" + Number(id);
  }
}

function showChanges(result) {
  function rows(list, field, before, after) {
    const label = document.createElement("dt");
    label.textContent = field;
    list.append(label);
    for (const [term, value] of [["Current", before], ["New", after]]) {
      const row = document.createElement("dd");
      const prefix = document.createElement("span");
      prefix.textContent = term;
      row.append(prefix, value || "None");
      list.append(row);
    }
  }

  const catalog = document.querySelector("#catalog-review");
  const epub = document.querySelector("#epub-review");
  catalog.replaceChildren();
  epub.replaceChildren();
  document.querySelector("#catalog-effect").textContent = result.Changed?.length
    ? "Catalog changes" : "Catalog metadata unchanged";
  document.querySelector("#save-effect").textContent = result.CatalogOnly
    ? "EPUB unchanged" : "EPUB " + result.Version + " changes";
  for (const [input, label, next] of [
    [draft.elements.title, "Title", result.Title],
    [draft.elements.sort, "Sort title", result.Sort],
    ...Array.from(identifiers, input => [input, input.labels[0].firstChild.textContent, result.IDs[input.dataset.key]])
  ]) {
    if (input.defaultValue !== next) rows(catalog, label, input.defaultValue, next);
  }
  series.review(result.Series, result.Changed?.includes("series"));
  authors.review(result.Authors, result.Changed?.includes("authors"));
  for (const change of result.EPUBChanges || []) rows(epub, change.Field, change.Before, change.After);
}

function clearReview() {
  updateLinks();
  confirmation = undefined;
  review.hidden = true;
  feedback.textContent = "";
  currentBook.hidden = true;
}
draft.addEventListener("input", event => {
  if (!event.target.closest("#lookup-results")) clearReview();
});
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
  for (const input of identifiers) {
    if (input.value === input.defaultValue) body.delete(input.name);
  }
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
        draft.elements.title.defaultValue = updated.Title;
        draft.elements.sort.defaultValue = updated.Sort;
        for (const input of identifiers) {
          const untouched = input.value === input.defaultValue;
          input.defaultValue = updated.IDs[input.dataset.key];
          if (untouched) input.value = input.defaultValue;
        }
        clearEditionURL();
        resetLookup();
        authors.refresh(updated.Authors);
        updateLinks();
        series.refresh(updated.Series);
        feedback.textContent = "Review expired. Compare your edits with the current book, check shared authors and series, then review again.";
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
    showChanges(result);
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
