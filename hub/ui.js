const root = document.documentElement;
const system = matchMedia("(prefers-color-scheme: dark)");
function theme() {
  root.dataset.theme =
    localStorage.getItem("theme") || (system.matches ? "dark" : "light");
}
theme();
system.addEventListener("change", theme);

// Text choices for the reader, as in style.css. "small", "normal" and "large" are what older
// versions saved, so they keep their names. A custom color is saved as #rrggbb.
const sizes =
  "tiny small compact normal roomy large larger huge giant".split(" ");
const fonts = ["serif", "sans", "mono", "readable"];
const colors = ["default", "strong", "soft", "brown", "green", "plum"];
function look() {
  const choice = (name, known, normal) => {
    const value = localStorage.getItem(name);
    return known.includes(value) ? value : normal;
  };
  root.dataset.size = choice("size", sizes, "normal");
  root.dataset.font = choice("font", fonts, "serif");
  const color = localStorage.getItem("color");
  const custom = /^#[0-9a-f]{6}$/.test(color);
  root.dataset.color = custom ? "custom" : choice("color", colors, "default");
  if (custom) root.style.setProperty("--custom", color);
}
look();
document.addEventListener("DOMContentLoaded", () => {
  const toggle = document.querySelector(".theme");
  const update = () =>
    toggle.setAttribute("aria-pressed", root.dataset.theme === "dark");
  update();
  toggle.onclick = () => {
    localStorage.setItem(
      "theme",
      root.dataset.theme === "dark" ? "light" : "dark",
    );
    theme();
    update();
  };
  const input = document.querySelector("input[type=search]");
  const refresh = input && setupBulk(document.querySelector("#bulk"));
  if (input) searchLibrary(input, refresh);
  else if (document.querySelector("#viewer")) setupReader();
  else setupCopy();
  protectDrafts();
  setupNotice();
  keepPlace();
});

function setupNotice() {
  const notice = document.querySelector(".notice");
  const url = new URL(location.href);
  if (url.searchParams.has("notice")) {
    url.searchParams.delete("notice");
    history.replaceState(history.state, "", url);
  }
  if (!notice) return;
  // Screen readers announce a status only when it changes after loading.
  const line = notice.querySelector("p");
  const text = line.textContent;
  line.textContent = "";
  setTimeout(() => (line.textContent = text), 100);
  notice.querySelector(".dismiss").onclick = (event) => {
    event.preventDefault();
    notice.remove();
  };
}

// Forms reload the page. Put the item back where it was on the screen and focus the same
// control, or the same control on the next item when this one left the list.
function keepPlace() {
  document.addEventListener("submit", (event) => {
    const form = event.target;
    if (event.defaultPrevented || form.method !== "post") return;
    const article = form.matches(".bulk")
        ? document.querySelector("article:has(.pick:checked)")
        : form.closest("article");
    const control = form.closest(".annotate")
      ? ".annotate summary"
      : form.querySelector(".fav")
        ? ".fav"
        : form.matches(".bulk")
          ? ".pick"
          : ".move button";
    sessionStorage.setItem(
      "place",
      JSON.stringify({
        control,
        top: article?.getBoundingClientRect().top,
        ring: !!form.querySelector(":focus-visible"),
      }),
    );
  });
  const place = JSON.parse(sessionStorage.getItem("place"));
  sessionStorage.removeItem("place");
  if (!place) return;
  const restore = () => {
    const list = document.querySelector(".list");
    const item =
      location.hash.startsWith("#item-") &&
      document.getElementById(location.hash.slice(1));
    if (item && place.top !== undefined)
      scrollBy(0, item.getBoundingClientRect().top - place.top);
    const target =
      (list ? item : document)?.querySelector?.(place.control) ??
      document.querySelector(".notice");
    target?.focus({ preventScroll: true, focusVisible: place.ring });
  };
  if (document.readyState === "complete") restore();
  else addEventListener("load", () => requestAnimationFrame(restore));
}

// Note editors whose text is not saved yet.
const drafts = () =>
  [...document.querySelectorAll(".annotate textarea")].filter(
    (area) => area.value !== area.defaultValue,
  );
let leaving; // the note form being saved

function protectDrafts() {
  document.addEventListener("submit", (event) => {
    if (!event.defaultPrevented && event.target.closest(".annotate"))
      leaving = event.target;
  });
  addEventListener("beforeunload", (event) => {
    if (drafts().some((area) => area.form !== leaving))
      event.preventDefault();
    leaving = undefined;
  });
}

// Shows the count once a note gets close to the limit.
document.addEventListener("input", ({ target }) => {
  if (!target.matches(".annotate textarea")) return;
  let count = target.nextElementSibling;
  if (!count.matches(".count")) {
    count = document.createElement("p");
    count.className = "count";
    target.after(count);
  }
  const length = target.value.length;
  count.textContent =
    length > target.maxLength - 200
      ? `${length} of ${target.maxLength} characters`
      : "";
});

function searchLibrary(input, refresh) {
  let timer, request;
  const results = document.querySelector("#results");
  const status = document.querySelector("#status");
  const target = () => {
    const url = new URL(location.href);
    url.hash = "";
    if (input.value.trim()) url.searchParams.set("q", input.value.trim());
    else url.searchParams.delete("q");
    return url;
  };

  // New results would replace the open editor, so ask first.
  const prompt = document.createElement("div");
  prompt.className = "prompt";
  prompt.setAttribute("role", "alert");
  prompt.hidden = true;
  results.before(prompt);
  const choices = [
    ["Save and search", saveDrafts],
    [
      "Discard and search",
      () => {
        for (const area of drafts()) area.value = area.defaultValue;
        prompt.hidden = true;
        search();
        input.focus();
      },
    ],
    [
      "Keep editing",
      () => {
        prompt.hidden = true;
        input.value = new URL(location.href).searchParams.get("q") ?? "";
        const [area] = drafts();
        area.closest("details").open = true;
        area.focus();
      },
    ],
  ];
  function ask() {
    if (!prompt.hidden) return;
    const text = document.createElement("p");
    text.textContent = "You have a note that is not saved.";
    const buttons = choices.map(([label, act]) => {
      const button = document.createElement("button");
      button.type = "button";
      button.textContent = label;
      button.onclick = act;
      return button;
    });
    buttons[0].className = "primary";
    prompt.replaceChildren(text, ...buttons);
    prompt.hidden = false;
  }
  async function saveDrafts() {
    for (const area of drafts()) {
      const response = await fetch(area.form.action, {
        method: "POST",
        body: new URLSearchParams(new FormData(area.form)),
        redirect: "manual",
      }).catch(() => undefined);
      if (response?.type !== "opaqueredirect") {
        prompt.querySelector("p").textContent =
          "The note could not be saved. It is still in the editor.";
        return;
      }
      area.defaultValue = area.value;
    }
    location.assign(target());
  }

  async function search() {
    clearTimeout(timer);
    request?.abort();
    request = new AbortController();
    const url = target();
    const partial = new URL(url);
    partial.searchParams.set("partial", "1");
    try {
      const response = await fetch(partial, { signal: request.signal });
      if (!response.ok) throw Error();
      const html = await response.text();
      if (drafts().length) return ask(); // typed while the search ran
      results.innerHTML = html;
      history.replaceState(null, "", url);
      status.textContent = "";
      refresh();
    } catch (error) {
      if (error.name !== "AbortError")
        status.textContent = "Search unavailable. Press Enter to retry.";
    }
  }

  input.oninput = () => {
    clearTimeout(timer);
    request?.abort();
    if (drafts().length) return ask();
    for (const link of results.querySelectorAll("nav a")) {
      const tab = new URL(link.href);
      if (input.value.trim()) tab.searchParams.set("q", input.value.trim());
      else tab.searchParams.delete("q");
      link.href = tab;
    }
    timer = setTimeout(search, 220);
  };
  input.form.addEventListener("submit", (event) => {
    if (!drafts().length) return;
    event.preventDefault();
    ask();
    prompt.querySelector("button").focus();
  });
}

// Keeps selected items by ID, so a search that hides some of them does not lose them.
// Only checkboxes on the page are submitted, so hidden items are never changed.
function setupBulk(form) {
  const picked = form.querySelector("#picked");
  const status = document.querySelector("#status");
  const tag = form.elements.tag;
  const problem = form.querySelector("#tag-problem");
  const picks = new Set();
  const update = () => {
    const visible = document.querySelectorAll(".pick:checked").length;
    const hidden = picks.size - visible;
    const others = `${hidden} selected ${hidden === 1 ? "item is" : "items are"} hidden by this search.`;
    picked.textContent =
      `${visible} selected` + (hidden && visible ? `, ${hidden} hidden` : "");
    status.textContent = hidden
      ? visible
        ? `${others} Actions apply only to the items you can see.`
        : others
      : "";
  };
  const collect = () => {
    for (const box of document.querySelectorAll(".pick"))
      if (box.checked) picks.add(box.value);
      else picks.delete(box.value);
    update();
  };
  document.addEventListener("change", (event) => {
    if (event.target.matches(".pick")) collect();
  });
  form.addEventListener("reset", () => {
    picks.clear();
    complain("");
    setTimeout(update);
  });
  form.addEventListener("submit", (event) => {
    // Return to the first item that stays in the list.
    const button = event.submitter?.value;
    const leaves = button === "archive" || button === "restore";
    const cards = [...document.querySelectorAll("article")];
    const picked = (card) => card.querySelector(".pick").checked;
    const first = cards.findIndex(picked);
    const next = leaves
      ? (cards.slice(first).find((card) => !picked(card)) ??
        cards.slice(0, first).findLast((card) => !picked(card)))
      : cards[first];
    form.elements.back.value =
      location.pathname + location.search + (next ? "#" + next.id : "");
  });
  function complain(text) {
    problem.textContent = text;
    tag.toggleAttribute("aria-invalid", !!text);
    if (text) tag.setAttribute("aria-describedby", "tag-problem");
    else tag.removeAttribute("aria-describedby");
  }
  tag.addEventListener("invalid", (event) => {
    event.preventDefault();
    complain(tag.title);
    tag.focus();
  });
  tag.addEventListener("input", () => complain(""));
  setupBar(form);
  addEventListener("pageshow", collect); // Back can restore checked boxes
  collect();
  return () => {
    for (const box of document.querySelectorAll(".pick"))
      box.checked = picks.has(box.value);
    update();
  };
}

// The bar is last on the page. These links and keys reach it from any selected item and return.
function setupBar(form) {
  const more = form.querySelector(".more");
  const narrow = matchMedia("(max-width: 900px)"); // as in style.css
  const fold = () => (more.open = !narrow.matches);
  narrow.addEventListener("change", fold);
  fold();
  let last;
  document.addEventListener("change", (event) => {
    if (event.target.matches(".pick")) last = event.target;
  });
  document.addEventListener("click", (event) => {
    if (!event.target.matches(".jump")) return;
    event.preventDefault();
    const box = last?.isConnected && last.checked ? last : undefined;
    if (form.contains(event.target))
      (box ?? document.querySelector(".pick:checked"))?.focus();
    else form.focus({ preventScroll: true });
  });
  // Menus that cover the list close with Escape or a click elsewhere.
  const menus = () =>
    [document.querySelector(".all-tags"), narrow.matches && more].filter(
      (menu) => menu && menu.open,
    );
  document.addEventListener("keydown", (event) => {
    if (event.key !== "Escape") return;
    for (const menu of menus()) {
      const inside = menu.contains(document.activeElement);
      menu.open = false;
      if (inside) menu.querySelector("summary").focus();
    }
  });
  document.addEventListener("pointerdown", (event) => {
    for (const menu of menus())
      if (!menu.contains(event.target)) menu.open = false;
  });
}

function setupCopy() {
  const status = document.querySelector("#copied");
  for (const button of document.querySelectorAll("[data-copy]")) {
    button.onclick = async () => {
      const source = document.getElementById(button.dataset.copy);
      status.textContent = "";
      try {
        await navigator.clipboard.writeText(source.textContent);
        status.textContent = "Copied to clipboard.";
      } catch {
        getSelection().selectAllChildren(source);
        status.textContent = "Could not copy. The text is selected instead.";
      }
    };
  }
}

// Hover, focus and the current section for the contents list. Links jump as usual, so Back
// works, and the scroll they cause saves the reading position.
function setupContents() {
  const contents = document.querySelector(".contents");
  if (!contents) return () => {};
  const summary = contents.querySelector("summary");
  const panel = contents.querySelector(".panel");
  const marks = [...contents.querySelectorAll(".marks i")];
  const links = [...contents.querySelectorAll("a")];
  const headings = links.map((link) => document.querySelector(link.hash));
  document.querySelector(".look").before(contents);
  // As in style.css. Other windows show a button in the toolbar.
  const margin = matchMedia(
    "(min-width: 1180px) and (hover: hover) and (pointer: fine)",
  );
  let current = -1;
  let chosen = -1; // the last selected entry
  let over = false; // the pointer is on the list in the margin
  let timer;

  const reveal = () => {
    const link = links[Math.max(0, current)];
    panel.scrollTop =
      link.offsetTop - (panel.clientHeight - link.offsetHeight) / 2;
  };
  const show = () => {
    if (contents.open) return;
    contents.open = true;
    reveal();
  };
  const hide = () => {
    clearTimeout(timer);
    if (!contents.open) return;
    if (contents.contains(document.activeElement))
      summary.focus({ preventScroll: true });
    contents.open = false;
  };

  function update() {
    // The last heading at or above the place a jump puts it, just below the toolbar.
    let low = 0;
    let high = headings.length;
    while (low < high) {
      const middle = (low + high) >> 1;
      if (headings[middle].getBoundingClientRect().top <= 100) low = middle + 1;
      else high = middle;
    }
    let next = low - 1;
    // The last sections may be too short to reach the toolbar.
    if (scrollY > 0 && scrollY + innerHeight >= root.scrollHeight - 1) {
      const top = headings[chosen]?.getBoundingClientRect().top;
      next = top >= 0 && top < innerHeight ? chosen : headings.length - 1;
    }
    if (next === current) return;
    links[current]?.removeAttribute("aria-current");
    links[next]?.setAttribute("aria-current", "location");
    const mark = (index) =>
      marks[Math.floor((index * marks.length) / links.length)];
    mark(current)?.classList.remove("on");
    mark(next)?.classList.add("on");
    current = next;
    if (contents.open) reveal();
  }

  contents.addEventListener("pointerenter", (event) => {
    // A pressed button means that text is being selected.
    if (!margin.matches || event.pointerType === "touch" || event.buttons)
      return;
    over = true;
    clearTimeout(timer);
    timer = setTimeout(show, 80);
  });
  contents.addEventListener("pointerleave", () => {
    if (!over) return;
    over = false;
    clearTimeout(timer);
    timer = setTimeout(() => {
      if (!contents.querySelector(":focus-visible")) hide();
    }, 300);
  });
  contents.addEventListener("focusin", () => {
    if (margin.matches && summary.matches(":focus-visible")) show();
  });
  contents.addEventListener("focusout", ({ relatedTarget }) => {
    if (relatedTarget && !contents.contains(relatedTarget) && !over) hide();
  });
  contents.addEventListener("toggle", () => {
    if (contents.open) reveal();
  });
  panel.addEventListener("click", (event) => {
    const link = event.target.closest("a");
    if (!link || event.ctrlKey || event.metaKey || event.shiftKey) return;
    chosen = links.indexOf(link);
    if (!over) contents.open = false;
  });
  document.addEventListener("keydown", (event) => {
    if (event.key === "Escape") hide();
  });
  document.addEventListener("pointerdown", (event) => {
    if (!contents.contains(event.target)) contents.open = false;
  });
  margin.addEventListener("change", () => {
    over = false;
    contents.open = false;
  });
  return update;
}

// Returns a function that changes the layout while the text below the toolbar stays there.
function keepPassage(reader, done) {
  const bar = document.querySelector(".tools");
  let place; // kept between changes, so that going back and forth does not drift
  const find = () => {
    const line = bar.getBoundingClientRect().bottom + 8;
    const below = (part) => part.getBoundingClientRect().bottom > line;
    const block = [
      ...reader.querySelectorAll(":scope > :not(.prose), .prose > *"),
    ].find(below);
    if (!block || block.getBoundingClientRect().top >= line) return block;
    // The block began above the toolbar, so find its first character below it.
    const text = document.createTreeWalker(block, NodeFilter.SHOW_TEXT);
    const range = document.createRange();
    while (text.nextNode()) {
      const node = text.currentNode;
      range.selectNodeContents(node);
      if (!below(range)) continue;
      let low = 0;
      let high = node.length - 1;
      while (low < high) {
        const middle = (low + high) >> 1;
        range.setEnd(node, middle + 1);
        if (below(range)) high = middle;
        else low = middle + 1;
      }
      range.setEnd(node, low + 1);
      range.setStart(node, low);
      return range;
    }
    return block;
  };
  return (change) => {
    if (!place || place.scroll !== scrollY) {
      const part = find();
      place = { part, top: part?.getBoundingClientRect().top };
    }
    change();
    if (place.part)
      scrollBy(0, place.part.getBoundingClientRect().top - place.top);
    place.scroll = scrollY;
    done();
  };
}

// The text appearance panel. keep() runs a change without losing the reader's place.
function setupLook(keep) {
  const area = document.querySelector(".look");
  const button = area.querySelector("#look");
  const panel = area.querySelector("#look-panel");
  const status = panel.querySelector("#look-status");
  const picker = panel.querySelector("[type=color]");
  const steps = [...panel.querySelectorAll("[data-step]")];
  const color = (name) => getComputedStyle(root).getPropertyValue(name).trim();
  const luminance = (hex) => {
    const [r, g, b] = [1, 3, 5].map((at) => {
      const part = parseInt(hex.slice(at, at + 2), 16) / 255;
      return part <= 0.04045 ? part / 12.92 : ((part + 0.055) / 1.055) ** 2.4;
    });
    return 0.2126 * r + 0.7152 * g + 0.0722 * b;
  };
  const contrast = (one, two) => {
    const [dark, light] = [luminance(one), luminance(two)].sort((a, b) => a - b);
    return (light + 0.05) / (dark + 0.05);
  };
  // Tables have the second background.
  const readable = () =>
    ["--paper", "--inset"].every(
      (back) => contrast(color("--custom"), color(back)) >= 4.5,
    );
  const size = () => sizes.indexOf(root.dataset.size);

  function sync(message = "") {
    const { font, color: chosen } = root.dataset;
    panel.querySelector(`[name=font][value=${font}]`).checked = true;
    panel.querySelector(`[name=color][value=${chosen}]`).checked = true;
    panel.querySelector("output").textContent =
      parseFloat(color("--size")) + " px";
    for (const step of steps)
      step.setAttribute(
        "aria-disabled",
        !sizes[size() + Number(step.dataset.step)],
      );
    const custom = chosen === "custom";
    picker.hidden = !custom;
    if (custom) picker.value = color("--custom");
    if (custom && !readable())
      message = `Hard to read on this background. Try a ${root.dataset.theme === "dark" ? "lighter" : "darker"} color.`;
    // Screen readers announce every change, so leave the same text alone.
    if (status.textContent !== message) status.textContent = message;
  }
  const set = (name, value) => {
    localStorage.setItem(name, value);
    keep(look);
    sync();
  };

  const show = (open) => {
    panel.hidden = !open;
    button.setAttribute("aria-expanded", open);
    if (open) sync();
  };
  button.onclick = () => show(panel.hidden);
  document.addEventListener("keydown", (event) => {
    if (event.key !== "Escape" || panel.hidden) return;
    show(false);
    button.focus({ preventScroll: true });
  });
  document.addEventListener("pointerdown", (event) => {
    if (!area.contains(event.target)) show(false);
  });
  area.addEventListener("focusout", ({ relatedTarget }) => {
    if (relatedTarget && !area.contains(relatedTarget)) show(false);
  });
  for (const step of steps)
    step.onclick = () => {
      const next = sizes[size() + Number(step.dataset.step)];
      if (next) set("size", next);
    };
  panel.addEventListener("change", ({ target }) => {
    if (target.type !== "radio") return;
    // A custom color starts from the last one, or else from the color on the page.
    const value =
      target.value === "custom"
        ? color("--custom") || color("--text") || color("--prose")
        : target.value;
    set(target.name, value);
  });
  picker.oninput = () => set("color", picker.value);
  panel.querySelector(".reset").onclick = () => {
    for (const name of ["size", "font", "color"]) localStorage.removeItem(name);
    keep(look);
    sync("Defaults restored.");
  };
  system.addEventListener("change", () => sync());
  addEventListener("resize", () => sync());
}

function setupReader() {
  setupFigures();
  const follow = setupContents();
  const reader = document.querySelector(".reader");
  const bar = document.querySelector("progress");
  const key = "pending:" + location.pathname;
  let saved = Number(reader.dataset.position);
  let timer;
  let sending = 0;
  // The latest place on this device: its value, when it was saved, and the hub positions it
  // replaces. That list is empty once the hub has the value. Plain numbers from old versions
  // do not say whether the hub had them, so they are ignored.
  const latest = () => {
    const place = JSON.parse(localStorage.getItem(key));
    return place?.replaces ? place : undefined;
  };
  const distance = () =>
    Math.max(0, document.documentElement.scrollHeight - innerHeight);
  const ratio = () =>
    distance() ? Math.min(1, Math.max(0, scrollY / distance())) : 0;
  async function save() {
    clearTimeout(timer);
    if (!distance()) return;
    const next = Math.round(ratio() * 10000);
    const last = latest();
    const unsent = last?.replaces.length ? [...last.replaces, last.value] : [];
    if (next === saved && !unsent.length) return;
    const place = {
      value: next,
      at: Date.now(),
      replaces: [...new Set([...unsent, saved])],
    };
    localStorage.setItem(key, JSON.stringify(place));
    sending++;
    let ok = false;
    try {
      const response = await fetch(location.pathname + "/position", {
        method: "POST",
        body: String(next),
        keepalive: true,
      });
      ok = response.ok;
    } catch {
      /* Retry on the next visit. */
    }
    sending--;
    // An earlier save that is still on its way could replace this one on the hub.
    if (!ok || sending) return;
    saved = next;
    if (latest()?.at !== place.at) return;
    // Keep the place: the page may be reloading from an answer that is older than this save.
    localStorage.setItem(
      key,
      JSON.stringify({ value: next, at: Date.now(), replaces: [] }),
    );
  }
  const update = () => {
    bar.value = distance() ? ratio() * 100 : 100;
    follow();
  };
  let moved = update;
  setupLook(keepPassage(reader, () => moved()));
  addEventListener("load", () => {
    // This device's place wins if the page was requested before it was saved, or if the hub
    // still has a position that it replaces. Otherwise another device has moved on.
    const [{ requestStart }] = performance.getEntriesByType("navigation");
    const requested = Math.floor(
      Date.now() - performance.now() + requestStart,
    );
    const last = latest();
    const wins =
      last && (requested <= last.at || last.replaces.includes(saved));
    if (!wins) localStorage.removeItem(key);
    if (!location.hash)
      scrollTo(0, (distance() * (wins ? last.value : saved)) / 10000);
    update();
    const pending = wins && last.replaces.length > 0;
    if (wins && !pending) saved = last.value;
    let dirty = pending;
    const flush = () => {
      if (dirty) {
        dirty = false;
        save();
      }
    };
    moved = () => {
      update();
      dirty = true;
      clearTimeout(timer);
      timer = setTimeout(flush, 1200);
    };
    addEventListener("scroll", moved, { passive: true });
    if (pending) flush();
    addEventListener("pagehide", flush);
    document.addEventListener("visibilitychange", () => {
      if (document.hidden) flush();
    });
    addEventListener("resize", update);
  });
}

function setupFigures() {
  const viewer = document.querySelector("#viewer");
  const canvas = viewer.querySelector(".canvas");
  const full = canvas.querySelector("img");
  const zoom = viewer.querySelector("#zoom");
  const close = () => viewer.close();
  viewer.querySelector("#dismiss").onclick = close;
  viewer.onclick = (event) => {
    if (event.target === viewer) close();
  };
  viewer.onclose = () => {
    full.removeAttribute("src");
    canvas.classList.remove("zoomed");
    zoom.textContent = "Zoom in";
  };
  zoom.onclick = full.onclick = () => {
    const enlarged = canvas.classList.toggle("zoomed");
    zoom.textContent = enlarged ? "Fit to screen" : "Zoom in";
    canvas.scrollLeft = (canvas.scrollWidth - canvas.clientWidth) / 2;
    canvas.scrollTop = (canvas.scrollHeight - canvas.clientHeight) / 2;
  };
  for (const img of document.querySelectorAll(".prose img")) {
    if (img.closest("a") || !img.getAttribute("src")?.startsWith("/figures/"))
      continue;
    const button = document.createElement("button");
    button.type = "button";
    button.className = "figure";
    button.setAttribute(
      "aria-label",
      "Enlarge figure" + (img.alt ? ": " + img.alt : ""),
    );
    button.setAttribute("aria-haspopup", "dialog");
    img.replaceWith(button);
    button.append(img);
    button.onclick = () => {
      full.src = img.src;
      full.alt = img.alt;
      viewer.querySelector("#caption").textContent = img.alt;
      viewer.showModal();
    };
  }
}
