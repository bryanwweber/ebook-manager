function button(label, action) {
  const control = document.createElement("button");
  control.type = "button";
  control.textContent = label;
  control.addEventListener("click", action);
  return control;
}

function render(list, items, series, controls) {
  list.replaceChildren();
  if (!items.length) list.textContent = series ? "No series" : "No authors";
  items.forEach((a, i) => {
    const row = document.createElement("li");
    const name = document.createElement("strong");
    const display = document.createElement("bdi");
    display.textContent = a.Name;
    name.append(display);
    const sort = document.createElement("p");
    sort.className = "sort";
    const kind = series ? "series" : "author";
    const group = a.ID === "0" ? "New " + kind : (a.Rename ? "Correct " + kind : series ? "Series" : "Author") + " #" + a.ID;
    const spelling = document.createElement("bdi");
    spelling.textContent = a.Sort || a.Name;
    sort.append("Sort name ", spelling, " · " + group);
    row.append(name, sort);
    if (series && !controls) {
      const volume = document.createElement("p");
      volume.className = "sort";
      volume.textContent = a.Position ? "Volume " + a.Position : "Unnumbered";
      row.append(volume);
    }
    if (controls) controls(row, i);
    list.append(row);
  });
}

export function groupDraft(kind, clearReview) {
  const series = kind === "series";
  const plural = series ? "series" : "authors";
  const section = document.querySelector("#" + kind + "-section");
  const other = document.querySelector(series ? "#author-section" : "#series-section");
  const list = section.querySelector(".selections");
  const add = section.querySelector(".add");
  const panel = section.querySelector("fieldset");
  const name = panel.querySelector(".name");
  const sort = panel.querySelector(".sort-name");
  const matches = panel.querySelector(".matches");
  const status = panel.querySelector("[role=status]");
  const family = panel.querySelector("#family");
  const preview = document.querySelector("#preview");
  const apply = panel.querySelector(".apply");
  let original = JSON.parse(list.dataset.items);
  let items = original.slice();
  let index, timer, request;

  function controls(row, i) {
    if (series) {
      const label = document.createElement("label");
      label.textContent = "Volume";
      const volume = document.createElement("input");
      volume.type = "text";
      volume.inputMode = "decimal";
      volume.autocomplete = "off";
      volume.placeholder = "Unnumbered";
      volume.value = items[i].Position;
      volume.addEventListener("input", () => {
        items[i] = {...items[i], Position: volume.value};
      });
      label.append(volume);
      row.append(label);
    }
    const bar = document.createElement("div");
    const move = (target, label, arrow) => {
      const control = button(arrow, () => {
        [items[i], items[target]] = [items[target], items[i]];
        finish(target);
      });
      control.setAttribute("aria-label", "Move " + items[i].Name + " " + label);
      control.disabled = !items[target];
      return control;
    };
    const change = button("Change", () => open(i));
    change.className = "change";
    if (!series) bar.append(move(i - 1, "up", "↑"), move(i + 1, "down", "↓"));
    bar.append(change,
      button("Remove", () => {
        items.splice(i, 1);
        finish(i);
      }));
    row.append(bar);
  }

  function finish(focus) {
    clearTimeout(timer);
    request?.abort();
    panel.hidden = panel.disabled = true;
    other.hidden = list.hidden = add.hidden = preview.hidden = false;
    render(list, items, series, controls);
    clearReview();
    section.dispatchEvent(new Event("groupschanged", {bubbles: true}));
    (list.children[focus]?.querySelector(".change") || add).focus();
  }

  function choose(item) {
    const position = items[index]?.Position ?? "";
    items[index] = series ? {...item, Position: position} : item;
    finish(index);
    if (series && items[index]) list.children[index].querySelector("input").focus();
  }

  function open(i, proposed) {
    clearReview();
    index = i;
    const item = items[i];
    const linked = original.find(a => a.ID === item?.ID);
    const correct = linked?.Count === 1;
    other.hidden = list.hidden = add.hidden = preview.hidden = true;
    panel.hidden = panel.disabled = false;
    section.dispatchEvent(new Event("groupschanged", {bubbles: true}));
    name.value = proposed?.Name ?? item?.Name ?? "";
    // Keep a distinct filing spelling when correcting a display name.
    sort.value = proposed?.Sort ?? (proposed && item?.Sort === item?.Name ? "" : item?.Sort || "");
    const identity = panel.querySelector(".identity");
    identity.textContent = correct
      ? "Only this book uses this " + kind + ". Correct the name or choose a match."
      : (linked ? linked.Count + " books share this " + kind + ". " : "") +
        "Choose a match or create a separate " + kind + " for this book.";
    apply.textContent = correct ? "Correct this " + kind : "Use new " + kind;
    apply.onclick = () => {
      // A conflict can leave a draft correction on a now-shared identity.
      const selected = linked ?? item;
      if (selected && !selected.Rename && name.value === selected.Name && sort.value === selected.Sort) {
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
    if (family) {
      const parts = query.split(/\s+/);
      family.hidden = parts.length < 2 || query.includes(",");
      const suggestion = parts.pop() + ", " + parts.join(" ");
      family.textContent = "Use sort name “" + suggestion + "”";
      family.onclick = () => { sort.value = suggestion; };
    }
    status.textContent = query ? "Looking for matches…" : "Type a display or sort name to find existing " + plural + ".";
    if (!query) return;
    const controller = new AbortController();
    request = controller;
    timer = setTimeout(async () => {
      try {
        const response = await fetch("/manage/" + plural + "?q=" + encodeURIComponent(query), {signal: controller.signal});
        if (!response.ok) throw Error();
        const results = await response.json();
        if (controller.signal.aborted) return;
        status.textContent = results.length ? "Choose an existing " + kind : "No matching " + plural + ".";
        for (const a of results) {
          const example = a.Example ? " · " + a.Example : "";
          matches.append(button(a.Name + " · " + a.Sort + " · #" + a.ID + " · " +
            a.Count + (a.Count === 1 ? " book" : " books") + example, () => choose(a)));
        }
      } catch {
        if (!controller.signal.aborted) status.textContent = "Could not check existing " + plural + ".";
      }
    }, 200);
  }

  name.addEventListener("input", search);
  add.addEventListener("click", () => open(items.length));
  panel.querySelector(".cancel").addEventListener("click", () => finish(index));
  render(list, items, series, controls);

  const changed = () => items.length !== original.length || items.some((a, i) => {
    const old = original[i];
    return a.ID !== old.ID || a.Name !== old.Name || a.Sort !== old.Sort || a.Rename !== old.Rename || a.Position !== old.Position;
  });
  return {
    names: () => items.map(item => item.Name),
    values: () => items,
    suggest(target, proposal) {
      open(target ?? items.length, proposal);
    },
    setVolume(target, position) {
      const input = list.children[target].querySelector("input");
      input.value = position;
      input.dispatchEvent(new Event("input", {bubbles: true}));
      input.focus();
    },
    editing: () => !panel.hidden,
    appendTo(body) {
      if (changed()) {
        const values = items.map(({ID, Name, Sort, Rename, Position}) => ({ID, Name, Sort, Rename, Position}));
        body.set(series ? "series" : "credits", JSON.stringify(values));
      }
    },
    refresh(current) {
      if (!changed()) items = current.slice();
      original = current;
      render(document.querySelector("#" + plural), current, series);
      render(list, items, series, controls);
    },
    review(proposed, hasChanges) {
      document.querySelector("#" + kind + "-review").hidden = !hasChanges;
      render(document.querySelector("#old-" + list.id), original, series);
      render(document.querySelector("#new-" + list.id), proposed, series);
    }
  };
}
