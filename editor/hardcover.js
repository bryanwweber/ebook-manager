// Keep provider results independent of the local draft and review.
export function hardcoverLookup(draft, authors, series, clearReview, currentRevision) {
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
      const match = await response.json();
      if (request.signal.aborted) return;
      const render = message => {
        showMatch(results, match, draft, authors, series, clearReview, render);
        if (message) results.querySelector("[role=status]").textContent = message;
      };
      render();
      status.textContent = match.Edition ? "Hardcover edition and parent book."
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

function showMatch(results, match, draft, authors, series, clearReview, render) {
  const {Book: book, Edition: edition, Catalog: catalog, Embedded: embedded} = match;
  results.replaceChildren();
  function line(tag, text) {
    const element = document.createElement(tag);
    element.textContent = text;
    results.append(element);
    return element;
  }
  function compare(key, heading, source = "Hardcover") {
    line("h3", heading);
    const display = value => Array.isArray(value) ? value.join("\n") : value;
    for (const [label, data] of [["Catalog", catalog], ["EPUB", embedded]]) {
      const row = line("p", "");
      const source = document.createElement("span");
      source.textContent = label;
      row.append(source, data ? display(data[key]) || "None" : "Unavailable");
    }
    line("p", source).className = "source";
  }
  function option(text) {
    const label = line("label", text);
    const input = document.createElement("input");
    input.type = "checkbox";
    label.prepend(input);
    return input;
  }

  line("strong", "Book #" + book.ID + (edition ? " · Edition #" + edition.ID : ""));
  if (edition) {
    const formats = new Set([edition.reading_format.Format, edition.edition_format, edition.physical_format]);
    line("p", [...formats, edition.Language.Language, edition.Publisher.Name, edition.release_date].filter(Boolean).join(" · ") || "Edition details unavailable");
  }
  line("p", "Choose changes for your draft. Check each selected name against local matches before review.");
  compare("Title", "Title");
  const editionTitle = edition?.Title.trim();
  const title = editionTitle || book.Title.trim();
  const source = editionTitle ? "edition" : "work";
  if (edition) {
    line("p", "Edition title · " + (editionTitle || "Unavailable"));
    if (edition.Subtitle || book.Subtitle) line("p", "Edition subtitle · " + (edition.Subtitle || "Unavailable"));
  }
  if (!editionTitle || book.Title !== editionTitle) line("p", "Work title · " + (book.Title || "Unavailable"));
  if (book.Subtitle) line("p", "Work subtitle · " + book.Subtitle);
  const useTitle = title ? option("Use " + source + " title “" + title + "”") : null;
  compare("TitleSort", "Sort title", "Suggested from the " + source + " title");
  const useSort = title ? option("Use “" + title + "” for sort title") : null;
  if (!title) line("p", "Unavailable");

  const proposals = [];
  function propose(group, name, position) {
    const names = group.names();
    const kind = group === authors ? "author" : "series";
    const target = document.createElement("select");
    target.setAttribute("aria-label", "Use " + name);
    target.add(new Option("Leave draft unchanged", ""));
    target.add(new Option("Add " + kind, "add"));
    names.forEach((old, i) => {
      if (old !== name) target.add(new Option("Change " + old, String(i)));
      if (position) target.add(new Option("Volume only for " + old, "volume:" + i));
    });
    results.append(target);
    const volume = position ? option("Include volume " + position) : null;
    if (volume) {
      const toggle = () => {
        volume.parentElement.hidden = !target.value || target.value.startsWith("volume:");
      };
      target.addEventListener("change", toggle);
      toggle();
    }
    proposals.push({group, name, names, target, position, volume});
  }

  compare("Authors", "Author credits");
  line("p", "Check roles and order. Additions go at the end in the order shown.");
  const credits = new Set();
  for (const record of [edition, book]) {
    for (const credit of record?.Contributions || []) {
      const name = credit.Author.Name?.trim();
      const role = credit.contributor_role.Name || credit.Contribution || "";
      if (!name || credits.has(name + "\n" + role)) continue;
      credits.add(name + "\n" + role);
      line("p", name + " · " + (role || "Role unavailable") + (record === edition ? " · Edition" : " · Book"));
      if (!role || /^author$/i.test(role)) propose(authors, name);
    }
  }
  if (!credits.size) line("p", "Unavailable");

  compare("Series", "Series and volumes");
  if (!book.book_series?.length) line("p", "Unavailable");
  for (const entry of book.book_series || []) {
    const name = entry.Series.Name?.trim();
    const text = entry.Details.trim();
    const position = text || (entry.Position != null ? "numeric position " + entry.Position : "Volume unavailable");
    line("p", (name || "Name unavailable") + " · " + position + (entry.Compilation ? " · Compilation" : ""));
    if (name) propose(series, name, !entry.Compilation && /^\d+(\.\d+)?$/.test(text) ? text : undefined);
    if (!text && entry.Position != null) line("p", "Check the exact volume spelling and enter it manually.");
  }

  compare("ISBNs", "ISBNs");
  line("p", [edition?.isbn_13, edition?.isbn_10].filter(Boolean).join(" · ") || "Unavailable");
  const numbers = (match.CandidateISBNs || []).map(number => ({
    number, input: option("I verified " + number + " belongs to this EPUB. Add it to the draft.")
  }));

  const apply = line("button", "Apply selected to draft");
  apply.type = "button";
  apply.id = "apply-selected";
  const note = line("p", "");
  note.setAttribute("role", "status");
  apply.onclick = () => {
    if (authors.editing() || series.editing()) {
      note.textContent = "Finish editing the open name first.";
      return;
    }
    const selected = proposals.filter(p => p.target.value).map(p => ({...p}));
    const used = new Set();
    for (const p of selected) {
      const value = p.target.value;
      if (value === "add") continue;
      const index = Number(value.replace("volume:", ""));
      if (p.group.names()[index] !== p.names[index]) {
        render("Draft names changed. Check your selections again.");
        return;
      }
      const key = (p.group === series ? "series" : "author") + index;
      if (used.has(key)) {
        note.textContent = "Choose one correction per draft name.";
        return;
      }
      used.add(key);
      p.index = index;
    }
    const additions = numbers.filter(n => n.input.checked).map(n => n.number);
    if (!selected.length && !useTitle?.checked && !useSort?.checked && !additions.length) {
      note.textContent = "Select at least one change.";
      return;
    }
    if (useTitle?.checked) draft.elements.title.value = title;
    if (useSort?.checked) draft.elements.sort.value = title;
    if (additions.length) {
      const isbn = draft.elements.isbn;
      const existing = new Set(isbn.value.toUpperCase().replace(/[ -]/g, "").split("\n"));
      isbn.value = [isbn.value, ...additions.filter(n => !existing.has(n))].filter(Boolean).join("\n");
    }
    clearReview();

    // Each selected credit goes through the same identity decision as
    // manual editing. No automatic matching or replacement of whole lists.
    const identifiers = draft.querySelector("#identifiers");
    const lookup = draft.querySelector("#hardcover");
    function next() {
      const p = selected.shift();
      if (!p) {
        identifiers.hidden = lookup.hidden = false;
        render("Check the draft, then review changes to save.");
        draft.querySelector("#preview").focus();
        return;
      }
      if (p.target.value.startsWith("volume:")) {
        series.setVolume(p.index, p.position);
        next();
        return;
      }
      identifiers.hidden = lookup.hidden = true;
      p.group.suggest(p.index, p.name, p.volume?.checked ? p.position : undefined, next);
    }
    next();
  };
}
