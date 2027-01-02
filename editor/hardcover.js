// Keep provider results independent of the local draft and review.
export function hardcoverLookup(draft, currentRevision) {
  const button = draft.querySelector("#lookup");
  if (!button) return () => {};
  const status = draft.querySelector("#lookup-status");
  const results = draft.querySelector("#lookup-results");
  const ids = [draft.elements.hardcover_book, draft.elements.hardcover_edition];
  let pending;

  function reset() {
    pending?.abort();
    pending = undefined;
    results.replaceChildren();
    const changed = ids.some(input => input.value !== input.defaultValue);
    button.disabled = changed || !ids.some(input => input.value);
    status.textContent = changed ? "Save your ID changes before lookup."
      : button.disabled ? "Save a book or edition ID to enable lookup." : "";
  }

  ids.forEach(input => input.addEventListener("input", reset));
  reset();
  button.addEventListener("click", async () => {
    const request = new AbortController();
    pending = request;
    button.disabled = true;
    results.replaceChildren();
    status.textContent = "Looking up saved IDs…";
    try {
      const response = await fetch(location.pathname + "/hardcover", {
        method: "POST", mode: "same-origin", redirect: "error", signal: request.signal,
        headers: {"X-Editor": "1", "X-Revision": currentRevision()}
      });
      if (!response.ok) {
        if (!response.headers.get("content-type")?.startsWith("text/plain")) throw Error();
        const message = await response.text();
        if (!request.signal.aborted) status.textContent = message;
        return;
      }
      const {Book, Edition} = await response.json();
      if (request.signal.aborted) return;
      showMatch(results, Book, Edition);
      status.textContent = Edition ? "Hardcover edition and parent book. Draft unchanged."
        : "Hardcover book only. No edition selected.";
    } catch {
      if (!request.signal.aborted) status.textContent = "Could not load Hardcover metadata. Try again later.";
    } finally {
      if (pending === request) {
        pending = undefined;
        button.disabled = false;
      }
    }
  });
  return reset;
}

function showMatch(results, book, edition) {
  function line(tag, text) {
    const element = document.createElement(tag);
    element.textContent = text;
    results.append(element);
  }
  function field(label, value) {
    if (value) line("p", label + " · " + value);
  }
  function record(label, data) {
    line("h3", label + " #" + data.ID);
    line("strong", data.Title || "Title unavailable");
    if (data.Subtitle) line("p", data.Subtitle);
    for (const credit of data.Contributions || []) {
      field(credit.contributor_role.Name || credit.Contribution || "Contributor", credit.Author.Name || "Name unavailable");
    }
  }
  record("Book", book);
  for (const entry of book.book_series || []) {
    const position = entry.Details || (entry.Position != null ? "numeric position " + entry.Position : "");
    field(entry.Compilation ? "Collection" : "Series", [entry.Series.Name || "Name unavailable", position].filter(Boolean).join(" · "));
  }
  if (edition) {
    record("Edition", edition);
    field("Format", [...new Set([edition.reading_format.Format, edition.edition_format, edition.physical_format].filter(Boolean))].join(" · "));
    field("Language", edition.Language.Language);
    field("Publisher", edition.Publisher.Name);
    field("Released", edition.release_date);
    field("ISBN-10", edition.isbn_10);
    field("ISBN-13", edition.isbn_13);
  }
  line("p", "Check contributor order and edition format. A numeric series position may omit trailing zeros.");
}
