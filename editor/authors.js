function button(label, action) {
  const control = document.createElement("button");
  control.type = "button";
  control.textContent = label;
  control.addEventListener("click", action);
  return control;
}

function render(list, authors, controls) {
  list.replaceChildren();
  if (!authors.length) list.textContent = "No authors";
  authors.forEach((a, i) => {
    const row = document.createElement("li");
    const name = document.createElement("strong");
    const display = document.createElement("bdi");
    display.textContent = a.Name;
    name.append(display);
    const sort = document.createElement("p");
    sort.className = "sort";
    const group = a.ID === "0" ? "New author" : (a.Rename ? "Correct author #" : "Author #") + a.ID;
    const spelling = document.createElement("bdi");
    spelling.textContent = a.Sort || a.Name;
    sort.append("Sort name ", spelling, " · " + group);
    row.append(name, sort);
    if (controls) controls(row, i);
    list.append(row);
  });
}

export function authorDraft(clearReview) {
  const list = document.querySelector("#credits");
  const add = document.querySelector("#add-author");
  const panel = document.querySelector("#person");
  const name = document.querySelector("#person-name");
  const sort = document.querySelector("#person-sort");
  const matches = document.querySelector("#matches");
  const status = document.querySelector("#match-status");
  const family = document.querySelector("#family");
  const preview = document.querySelector("#preview");
  const apply = document.querySelector("#apply-author");
  let original = JSON.parse(list.dataset.authors);
  let authors = original.slice();
  let index, timer, request;

  function controls(row, i) {
    const bar = document.createElement("div");
    const move = (target, label, arrow) => {
      const control = button(arrow, () => {
        [authors[i], authors[target]] = [authors[target], authors[i]];
        finish(target);
      });
      control.setAttribute("aria-label", "Move " + authors[i].Name + " " + label);
      control.disabled = !authors[target];
      return control;
    };
    const change = button("Change", () => open(i));
    change.className = "change";
    bar.append(move(i - 1, "up", "↑"), move(i + 1, "down", "↓"),
      change,
      button("Remove", () => {
        authors.splice(i, 1);
        finish(i);
      }));
    row.append(bar);
  }

  function finish(focus) {
    clearTimeout(timer);
    request?.abort();
    panel.hidden = panel.disabled = true;
    list.hidden = add.hidden = preview.hidden = false;
    clearReview();
    render(list, authors, controls);
    (list.children[focus]?.querySelector(".change") || add).focus();
  }

  function choose(author) {
    authors[index] = author;
    finish(index);
  }

  function open(i) {
    clearReview();
    index = i;
    const author = authors[i];
    const linked = original.find(a => a.ID === author?.ID);
    const correct = linked?.Count === 1;
    list.hidden = add.hidden = preview.hidden = true;
    panel.hidden = panel.disabled = false;
    name.value = author?.Name || "";
    sort.value = author?.Sort || "";
    document.querySelector("#identity").textContent = correct
      ? "Only this book uses this author. Correct the name or choose an existing match."
      : "Choose a match or create a separate author for this book. Other books stay unchanged.";
    if (linked && !correct) {
      document.querySelector("#identity").textContent = linked.Count +
        " books share this author. Choose a match or create a separate author for this book.";
    }
    apply.textContent = correct ? "Correct this author" : "Use new author";
    apply.onclick = () => {
      // A conflict can leave a draft correction on a now-shared identity.
      const selected = linked ?? author;
      if (selected && name.value === selected.Name && sort.value === selected.Sort) {
        choose(selected);
        return;
      }
      choose({ID: correct ? linked.ID : "0", Rename: correct, Name: name.value, Sort: sort.value});
    };
    search();
    name.focus();
  }

  function search() {
    clearTimeout(timer);
    request?.abort();
    matches.replaceChildren();
    const query = name.value.trim();
    apply.disabled = !query;
    const parts = query.split(/\s+/);
    family.hidden = parts.length < 2 || query.includes(",");
    const suggestion = parts.pop() + ", " + parts.join(" ");
    family.textContent = "Use sort name “" + suggestion + "”";
    family.onclick = () => { sort.value = suggestion; };
    status.textContent = query ? "Looking for matches…" : "Type a name to find existing authors.";
    if (!query) return;
    const controller = new AbortController();
    request = controller;
    timer = setTimeout(async () => {
      try {
        const response = await fetch("/manage/authors?q=" + encodeURIComponent(query), {signal: controller.signal});
        if (!response.ok) throw Error();
        const results = await response.json();
        if (controller.signal.aborted) return;
        status.textContent = results.length ? "Choose an existing author" : "No matching authors.";
        for (const a of results) {
          const example = a.Example ? " · " + a.Example : "";
          matches.append(button(a.Name + " · " + a.Sort + " · #" + a.ID + " · " +
            a.Count + (a.Count === 1 ? " book" : " books") + example, () => choose(a)));
        }
      } catch {
        if (!controller.signal.aborted) status.textContent = "Could not check existing authors.";
      }
    }, 200);
  }

  name.addEventListener("input", search);
  add.addEventListener("click", () => open(authors.length));
  document.querySelector("#cancel-author").addEventListener("click", () => finish(index));
  render(list, authors, controls);

  const changed = () => authors.length !== original.length || authors.some((a, i) => {
    const old = original[i];
    return a.ID !== old.ID || a.Name !== old.Name || a.Sort !== old.Sort || a.Rename !== old.Rename;
  });
  return {
    editing: () => !panel.hidden,
    appendTo(body) {
      if (changed()) {
        body.set("credits", JSON.stringify(authors.map(({ID, Name, Sort, Rename}) => ({ID, Name, Sort, Rename}))));
      }
    },
    refresh(current) {
      if (!changed()) authors = current.slice();
      original = current;
      render(document.querySelector("#authors"), current);
      render(list, authors, controls);
    },
    review(proposed) {
      document.querySelector("#author-review").hidden = !changed();
      render(document.querySelector("#old-credits"), original);
      render(document.querySelector("#new-credits"), proposed);
    }
  };
}
