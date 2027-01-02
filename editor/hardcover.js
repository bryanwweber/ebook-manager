// Keep provider results independent of the local draft and review.
export function hardcoverLookup(draft, authors, series, currentRevision) {
  const button = draft.querySelector("#lookup");
  if (!button) return () => {};
  const status = draft.querySelector("#lookup-status");
  const results = draft.querySelector("#lookup-results");
  const ids = [draft.elements.hardcover_book, draft.elements.hardcover_edition];
  let pending, refresh;
  const fields = draft.querySelectorAll("[data-field]");
  function clear() {
    refresh = undefined;
    results.replaceChildren();
    for (const field of fields) {
      field.hidden = false;
      field.querySelector(".origins").textContent = "";
      field.querySelector(".sources").replaceChildren();
    }
  }
  draft.addEventListener("input", () => refresh?.());
  draft.addEventListener("groupschanged", () => refresh?.());

  function reset() {
    pending?.abort();
    pending = undefined;
    clear();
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
    clear();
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
      refresh = compare(results, fields, match, draft, authors, series);
      refresh();
      status.textContent = match.Edition ? "Hardcover edition and parent book."
        : "Hardcover book only. No edition selected.";
    } catch {
      if (!request.signal.aborted) {
        clear();
        status.textContent = "Could not load Hardcover metadata. Try again later.";
      }
    } finally {
      if (pending === request) {
        pending = undefined;
        button.disabled = false;
      }
    }
  });
  return reset;
}

function line(parent, tag, text = "") {
  const node = document.createElement(tag);
  node.textContent = text;
  parent.append(node);
  return node;
}

function action(parent, label, copy, caption = "←") {
  const button = line(parent, "button", caption);
  button.type = "button";
  button.setAttribute("aria-label", label);
  button.onclick = copy;
}

// Mark changed words, including punctuation and whitespace. Bound the
// comparison for unusually long provider values.
function highlight(parent, local, suggested) {
  if (local === suggested) {
    parent.append(suggested);
    return;
  }
  const tokens = text => text.match(/[\p{L}\p{M}\p{N}]+|\s+|./gu) || [];
  const a = tokens(local), b = tokens(suggested);
  if (a.length * b.length > 40000 || !a.length || !b.length) {
    line(parent, "mark", suggested);
    return;
  }
  const lengths = Array.from({length: a.length + 1}, () => new Uint16Array(b.length + 1));
  for (let i = a.length - 1; i >= 0; i--) {
    for (let j = b.length - 1; j >= 0; j--) {
      lengths[i][j] = a[i] === b[j] ? lengths[i+1][j+1] + 1 : Math.max(lengths[i+1][j], lengths[i][j+1]);
    }
  }
  let i = 0, j = 0, removed = false;
  while (i < a.length || j < b.length) {
    if (a[i] === b[j]) {
      if (removed) line(parent, "mark", b[j]);
      else parent.append(b[j]);
      removed = false;
      i++; j++;
    } else if (i < a.length && (j === b.length || lengths[i+1][j] >= lengths[i][j+1])) {
      i++;
      removed = true;
    } else {
      removed = false;
      line(parent, "mark", b[j++]);
    }
  }
  if (removed) parent.classList.add("shorter");
}

function suggestions(results, book, edition) {
  line(results, "strong", "Book #" + book.ID + (edition ? " · Edition #" + edition.ID : ""));
  if (edition) {
    const formats = new Set([edition.reading_format.Format, edition.edition_format, edition.physical_format]);
    line(results, "p", [...formats, edition.Language.Language, edition.Publisher.Name, edition.release_date].filter(Boolean).join(" · "));
    if (edition.Subtitle) line(results, "p", "Edition subtitle · " + edition.Subtitle);
    if (book.Title && edition.Title && book.Title !== edition.Title) line(results, "p", "Work title · " + book.Title);
  }
  if (book.Subtitle && book.Subtitle !== edition?.Subtitle) line(results, "p", "Work subtitle · " + book.Subtitle);
  const title = edition?.Title.trim() || book.Title.trim();
  const authors = [];
  for (const record of [edition, book]) {
    for (const credit of record?.Contributions || []) {
      const name = credit.Author.Name.trim();
      const role = credit.contributor_role.Name || credit.Contribution;
      if (!name) continue;
      if (role && !/^author$/i.test(role)) {
        line(results, "p", name + " · " + role);
      } else if (!authors.some(a => a.Name === name)) {
        authors.push({Name: name, detail: (role || "Role unavailable") + (record === edition ? " · Edition" : " · Work")});
      }
    }
  }
  const volumes = [];
  for (const entry of book.book_series || []) {
    const name = entry.Series.Name.trim();
    const text = entry.Details.trim();
    const exact = !entry.Compilation && /^\d+(\.\d+)?$/.test(text);
    const detail = text || (entry.Position != null ? "Numeric position " + entry.Position : "");
    volumes.push({Name: name, Position: exact ? text : "",
      detail: exact ? "" : [detail, entry.Compilation && "Compilation", detail && "Enter volume manually"].filter(Boolean).join(" · ")});
  }
  return {Title: title, TitleSort: title, Authors: authors, Series: volumes,
    ISBNs: [edition?.isbn_13, edition?.isbn_10].filter(Boolean)};
}

function compare(results, fields, match, form, authors, series) {
  const {Book, Edition, Catalog, Embedded} = match;
  const provider = suggestions(results, Book, Edition);
  const summary = line(results, "p");
  const toggle = line(results, "button");
  toggle.type = "button";
  let showAll = false;
  toggle.onclick = () => {
    showAll = !showAll;
    refresh();
  };

  function refresh() {
    let differences = 0;
    for (const field of fields) {
      const key = field.dataset.field;
      const group = key === "Authors" ? authors : key === "Series" ? series : null;
      const isbn = key === "ISBNs";
      const input = form.elements[{Title: "title", TitleSort: "sort", ISBNs: "isbn"}[key]];
      const local = group ? group.values() : isbn ? input.value.split("\n").filter(Boolean) : input.value;
      const empty = group || isbn ? [] : "";
      const saved = Catalog[key] || empty;
      const embedded = Embedded?.[key] || empty;
      const remote = provider[key];
      // Compare ordered credits, unordered memberships and ISBN sets.
      function signature(value, withSort = !(key === "Series" && Embedded?.Version === "2.0")) {
        if (!Array.isArray(value)) return value;
        const parts = value.map(a => isbn ? a : JSON.stringify([a.Name, withSort ? a.Sort : "", a.Position || ""]));
        return JSON.stringify(key === "Authors" ? parts : parts.sort());
      }
      const sameFile = Embedded && signature(saved) === signature(embedded);
      const matchesProvider = data => signature(data, false) === signature(remote, false) &&
        !(key === "Series" && remote.some(item => item.detail));
      const sameProvider = matchesProvider(saved);
      const changed = signature(local, true) !== signature(saved, true);
      const differs = !sameFile || (remote.length && !sameProvider);
      if (differs) differences++;
      field.hidden = !showAll && !differs && !changed && !group?.editing();
      const origins = field.querySelector(".origins");
      const sources = field.querySelector(".sources");
      sources.replaceChildren();
      if (field.hidden) continue;
      const labels = ["Catalog"];
      if (sameFile) labels.push("EPUB");
      if (sameProvider && remote.length) labels.push("Hardcover");
      origins.textContent = changed ? "Edited" : labels.join(" + ");
      if (authors.editing() || series.editing()) continue;

      function display(label, value, hardcover = false) {
        const block = line(sources, "div");
        line(block, "h3", label);
        if (!value.length) {
          line(block, "p", "None");
        } else if (group) {
          value.forEach((item, index) => {
            if (hardcover && !showAll && key === "Authors" && saved[index]?.Name === item.Name &&
                local[index]?.Name === item.Name) return;
            if (hardcover && !showAll && key === "Series" && !item.detail &&
                saved.some(s => s.Name === item.Name && s.Position === item.Position) &&
                local.some(s => s.Name === item.Name && s.Position === item.Position)) return;
            groupSuggestion(block, group, item, index, key === "Series");
          });
        } else if (isbn) {
          const normalize = n => n.toUpperCase().replace(/[ -]/g, "");
          for (const number of value) {
            const n = normalize(number);
            if (local.some(old => normalize(old) === n)) continue;
            const row = line(block, "div");
            if (!hardcover || match.CandidateISBNs?.includes(n)) {
              action(row, "Add ISBN " + number, () => set(input, [...local, number].join("\n")), "+");
            }
            line(row, "mark", number);
          }
          if (block.childElementCount === 1) line(block, "p", value.join("\n"));
        } else {
          const row = line(block, "div");
          if (local !== value) action(row, "Copy " + label + " " + value, () => set(input, value));
          highlight(line(row, "bdi"), local, value);
        }
      }
      if (changed && !group) display(labels.join(" + "), saved);
      const together = !sameFile && Embedded && remote.length && !sameProvider && matchesProvider(embedded);
      if (!Embedded) line(sources, "p", "EPUB unavailable");
      else if (!sameFile) display(together ? "EPUB + Hardcover" : "EPUB", embedded);
      if (remote.length && !sameProvider && !together) {
        display(key === "TitleSort" ? "Suggested from Hardcover title" : "Hardcover", remote, true);
      }
    }
    summary.textContent = !Embedded ? "EPUB comparison unavailable." : differences
      ? "Copy a suggestion or edit directly. Review before saving." : "All available fields match.";
    toggle.hidden = differences === fields.length;
    toggle.textContent = showAll ? "Show differences only" : "Show matching fields";
    toggle.setAttribute("aria-pressed", String(showAll));
  }
  return refresh;
}

function set(input, value) {
  input.value = value;
  input.dispatchEvent(new Event("input", {bubbles: true}));
  input.focus();
}

function groupSuggestion(block, group, item, index, series) {
  const values = group.values();
  const same = values.findIndex(a => a.Name === item.Name);
  const existing = values[same] || values[index];
  const row = line(block, "div");
  const kind = series ? "series" : "author";
  const text = line(row, "div");
  highlight(line(text, "bdi"), existing?.Name || "", item.Name || "Name unavailable");
  if (item.detail) line(text, "p", item.detail);
  if (item.Sort !== undefined) highlight(line(text, "p", "Sort name "), existing?.Sort || "", item.Sort || "None");
  if (item.Name && (same < 0 || item.Sort && item.Sort !== existing.Sort)) {
    const targets = same >= 0 ? [same] : values.map((_, i) => i);
    for (const i of targets) {
      const label = "Change " + values[i].Name;
      action(text, label + " to " + item.Name, () => group.suggest(i, item), "← " + label);
    }
    if (same < 0) action(text, "Add " + item.Name, () => group.suggest(null, item), "← Add " + kind);
  }
  if (series && item.Position) {
    const volume = line(text, "p", "Volume ");
    highlight(volume, existing?.Position || "", item.Position);
    values.forEach((a, i) => {
      if (a.Position !== item.Position && (same < 0 || same === i)) {
        const label = "Volume " + item.Position + " for " + a.Name;
        action(text, label, () => group.setVolume(i, item.Position), "← " + label);
      }
    });
  }
}
