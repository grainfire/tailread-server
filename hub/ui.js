const root = document.documentElement;
const system = matchMedia("(prefers-color-scheme: dark)");
const themes = ["light", "sepia", "dark"];
function theme() {
  const saved = localStorage.getItem("theme");
  root.dataset.theme = themes.includes(saved)
    ? saved
    : system.matches
      ? "dark"
      : "light";
}
theme();
system.addEventListener("change", () => {
  theme();
  document.dispatchEvent(new Event("themechange"));
});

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

// Ask for an article's highlights at once, while the page itself is still arriving.
const reading = location.pathname.match(/^\/read\/([^/]+)$/)?.[1];
let early = reading && hub("GET", `/v1/items/${reading}/highlights`);
early?.catch(() => {}); // setupHighlights reports it

document.addEventListener("DOMContentLoaded", () => {
  const toggle = document.querySelector(".theme");
  const nextTheme = () =>
    themes[(themes.indexOf(root.dataset.theme) + 1) % themes.length];
  const labelFor = (name) =>
    name === "sepia" ? "Sepia" : name === "dark" ? "Dark" : "Light";
  const update = () => {
    if (!toggle) return;
    const next = nextTheme();
    const label = `Switch to ${labelFor(next)} theme`;
    toggle.setAttribute("aria-label", label);
    toggle.title = label;
    toggle.removeAttribute("aria-pressed");
  };
  update();
  document.addEventListener("themechange", update);
  if (toggle) {
    toggle.onclick = () => {
      localStorage.setItem("theme", nextTheme());
      theme();
      document.dispatchEvent(new Event("themechange"));
    };
  }
  const input = document.querySelector("input[type=search]");
  const bulk = document.querySelector("#bulk");
  const refresh = bulk ? setupBulk(bulk) : input && setupHighlightList();
  if (input) searchLibrary(input, refresh);
  else if (document.querySelector("#viewer")) setupReader();
  else setupCopy();
  protectDrafts();
  setupNoteEditors();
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
  // Announce via a separate screen-reader live region so visible text never flashes blank.
  const line = notice.querySelector("p");
  const text = line.textContent;
  line.removeAttribute("role");
  const live = document.createElement("p");
  live.className = "sr";
  live.setAttribute("role", "status");
  notice.append(live);
  setTimeout(() => (live.textContent = text), 100);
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

// Shared Cancel button & Escape handling for Library and Reader item-level note editors.
function setupNoteEditors() {
  const cancelEditor = (details) => {
    const area = details.querySelector("textarea");
    if (!area || area.readOnly) return;
    area.value = area.defaultValue;
    const trouble = details.querySelector(".trouble");
    if (trouble) trouble.textContent = "";
    const count = details.querySelector(".count");
    if (count) count.textContent = "";
    details.open = false;
    details.querySelector("summary")?.focus({ preventScroll: true });
  };
  document.addEventListener("click", (event) => {
    const btn = event.target.closest('.annotate [data-act="cancel"]');
    if (!btn || btn.closest(".quote")) return;
    const details = btn.closest("details.annotate");
    if (details) cancelEditor(details);
  });
  document.addEventListener("keydown", (event) => {
    if (event.key !== "Escape") return;
    const area = event.target.closest(".annotate textarea");
    if (!area || area.closest(".quote") || area.closest(".hl-card")) return;
    const details = area.closest("details.annotate");
    if (!details) return;
    if (area.value === area.defaultValue) cancelEditor(details);
    else {
      const trouble = details.querySelector(".trouble");
      if (trouble)
        trouble.textContent =
          "This note is not saved. Save it, or select Cancel to discard it.";
    }
  });
}

// Shows the count once a note gets close to the limit, and clears stale Escape notices.
document.addEventListener("input", ({ target }) => {
  if (!target.matches(".annotate textarea")) return;
  const trouble = target.form?.querySelector(".trouble");
  if (trouble && trouble.textContent) trouble.textContent = "";
  let count = target.nextElementSibling;
  if (!count || !count.matches(".count")) {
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
    url.searchParams.delete("after");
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
      if (area.form.dataset.highlight) {
        if (await saveListed(area.form)) continue;
        prompt.hidden = true; // the editor says what went wrong
        return;
      }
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
  if (!contents) return { measure: () => -1, apply: () => {} };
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
  let activeMark = -1;
  let chosen = -1; // the last selected entry
  let over = false; // the pointer is on the list in the margin
  let timer;

  const reveal = () => {
    const link = links[Math.max(0, current)];
    if (!link) return;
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

  // Layout read phase only (no DOM mutations).
  function measure(docHeight) {
    let low = 0;
    let high = headings.length;
    while (low < high) {
      const middle = (low + high) >> 1;
      if (headings[middle].getBoundingClientRect().top <= 100) low = middle + 1;
      else high = middle;
    }
    let next = low - 1;
    // The last sections may be too short to reach the toolbar.
    if (scrollY > 0 && scrollY + innerHeight >= docHeight - 1) {
      const top = headings[chosen]?.getBoundingClientRect().top;
      next = top >= 0 && top < innerHeight ? chosen : headings.length - 1;
    }
    return next;
  }

  // DOM write phase only. Keeps the first section mark active at scrollY=0.
  function apply(next) {
    const nextMark = marks.length
      ? Math.floor((Math.max(0, next) * marks.length) / links.length)
      : -1;
    if (nextMark !== activeMark) {
      marks[activeMark]?.classList.remove("on");
      marks[nextMark]?.classList.add("on");
      activeMark = nextMark;
    }
    if (next === current) return;
    links[current]?.removeAttribute("aria-current");
    links[next]?.setAttribute("aria-current", "location");
    current = next;
    if (contents.open) reveal();
  }

  apply(-1);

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
  return { measure, apply };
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
  const reader = document.querySelector(".reader");
  const steps = [...panel.querySelectorAll("[data-step]")];
  const probe = document.createElement("span");
  probe.hidden = true;
  const resolveRGB = (expr) => {
    if (/^#[0-9a-f]{6}$/i.test(expr))
      return [1, 3, 5].map((at) => parseInt(expr.slice(at, at + 2), 16));
    if (!probe.isConnected) document.body.append(probe);
    probe.style.color = expr;
    const parts = getComputedStyle(probe).color.match(/\d+/g);
    return parts ? parts.slice(0, 3).map(Number) : [0, 0, 0];
  };
  const toHex = (rgb) =>
    "#" + rgb.map((n) => n.toString(16).padStart(2, "0")).join("");
  const color = (name) => {
    const raw = getComputedStyle(root).getPropertyValue(name).trim();
    if (!raw) return "";
    return toHex(resolveRGB(`var(${name})`));
  };
  const luminance = (hex) => {
    const [r, g, b] = resolveRGB(hex).map((c) => {
      const part = c / 255;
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
    const { font, color: chosen, theme: activeTheme } = root.dataset;
    const themeRadio = panel.querySelector(`[name=theme][value=${activeTheme}]`);
    if (themeRadio) themeRadio.checked = true;
    panel.querySelector(`[name=font][value=${font}]`).checked = true;
    panel.querySelector(`[name=color][value=${chosen}]`).checked = true;
    const computedPx =
      Math.round(parseFloat(getComputedStyle(reader).fontSize) * 10) / 10;
    panel.querySelector("output").textContent = computedPx + " px";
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
    if (name === "theme") {
      theme();
      document.dispatchEvent(new Event("themechange"));
      sync();
      return;
    }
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
  document.addEventListener("themechange", () => sync());
  addEventListener("resize", () => sync());
}

function setupReader() {
  setupFigures();
  const contents = setupContents();
  const reader = document.querySelector(".reader");
  const bar = document.querySelector("progress");
  const key = "pending:" + location.pathname;
  let saved = Number(reader.dataset.position);
  let timer;
  let sending = 0;
  let raf = 0;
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
  // Batch layout reads before DOM writes so scroll never triggers forced synchronous layout.
  const update = () => {
    const docHeight = document.documentElement.scrollHeight;
    const dist = Math.max(0, docHeight - innerHeight);
    const pct = dist ? Math.min(1, Math.max(0, scrollY / dist)) * 100 : 100;
    const nextSection = contents.measure(docHeight);
    bar.value = pct;
    contents.apply(nextSection);
  };
  const scheduleUpdate = () => {
    if (raf) return;
    raf = requestAnimationFrame(() => {
      raf = 0;
      update();
    });
  };
  let moved = update;
  setupLook(keepPassage(reader, () => moved()));
  // Opening a highlight shows its passage. The reading position changes only once the reader
  // moves on from there.
  let visiting = location.hash.startsWith("#highlight-");
  const settle = () => {
    if (!visiting) return;
    visiting = false;
    history.replaceState(history.state, "", location.pathname + location.search);
  };
  for (const type of ["wheel", "touchmove", "keydown", "pointerdown"])
    addEventListener(type, settle, { passive: true, capture: true });
  setupHighlights(reader);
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
      scheduleUpdate();
      if (visiting) return;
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
    addEventListener("resize", scheduleUpdate);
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

// Sends one request to the hub and returns its answer. An error has a sentence for the reader.
async function hub(method, path, body) {
  let response, answer;
  try {
    response = await fetch(path, {
      method,
      headers: body && { "Content-Type": "application/json" },
      body: body && JSON.stringify(body),
      signal: AbortSignal.timeout(15000),
    });
    answer = await response.json();
  } catch {
    throw Error("The hub could not be reached.");
  }
  if (response.ok) return answer;
  const text = answer.error ?? "The hub refused";
  throw Object.assign(Error(text[0].toUpperCase() + text.slice(1) + "."), {
    status: response.status,
  });
}

const element = (tag, properties = {}, ...children) => {
  const { data, ...rest } = properties;
  const made = Object.assign(document.createElement(tag), rest);
  Object.assign(made.dataset, data);
  made.append(...children);
  return made;
};

const icon = (name) => {
  const names = "http://www.w3.org/2000/svg";
  const svg = document.createElementNS(names, "svg");
  const use = document.createElementNS(names, "use");
  use.setAttribute("href", "#" + name);
  svg.setAttribute("aria-hidden", "true");
  svg.append(use);
  return svg;
};

const copyText = (text) =>
  navigator.clipboard.writeText(text).then(
    () => true,
    () => false,
  );

// Shows a message like the ones the hub adds to a page, with an optional button. When the
// button's work fails, the message says so and the button stays.
function tell(text, label, act) {
  document.querySelector(".notice")?.remove();
  const line = element("p", { textContent: text });
  line.setAttribute("role", "status");
  const dismiss = element("button", { type: "button", className: "dismiss" }, icon("x"));
  dismiss.setAttribute("aria-label", "Dismiss message");
  const notice = element("div", { className: "notice", tabIndex: -1 }, line);
  dismiss.onclick = () => notice.remove();
  if (label) {
    const button = element("button", { type: "button", textContent: label });
    let busy = false;
    button.onclick = async () => {
      if (busy) return;
      busy = true;
      try {
        await act();
        notice.remove();
      } catch (error) {
        line.textContent = `That did not work. ${error.message} Try again.`;
      }
      busy = false;
    };
    notice.append(button);
  }
  notice.append(dismiss);
  document.querySelector(".dock").prepend(notice);
  return notice;
}

// Deletes a highlight. One that is already gone counts as deleted.
const deleteHighlight = (id) =>
  hub("DELETE", `/v1/highlights/${id}`).catch((error) => {
    if (error.status !== 404) throw error;
  });

// The hub counts an article's text without spaces and control characters, as in highlights.go.
const blank = /[\s\p{Cc}\ufeff]/gu;
const solid = (text) => text.replace(blank, "");

// Highlights in the reader. The hub finds each passage, and this paints it over the page, so
// the article itself is the same with and without highlights.
function setupHighlights(reader) {
  const prose = reader.querySelector(".prose");
  const path = `/v1/items/${reading}/highlights`;
  let list = []; // saved highlights, oldest first
  let changes = 0; // counts local changes, so that an older answer cannot undo one
  let fresh; // the passage of a new note that is not saved yet
  let nodes = []; // text nodes with the solid text before each one

  const status = element("p", { className: "sr" });
  status.setAttribute("role", "status");
  const announce = (text) => (status.textContent = text);
  const saved = (h) => list.includes(h);
  const marks = (h) => [...prose.querySelectorAll(`mark.hl[data-ids~="${h.id}"]`)];
  const opener = (h) => prose.querySelector(`.hl-open[data-id="${h.id}"]`);
  const lit = (h, on) => marks(h).forEach((mark) => mark.classList.toggle("on", on));

  function paint() {
    for (const button of prose.querySelectorAll(".hl-open")) button.remove();
    for (const mark of prose.querySelectorAll("mark.hl"))
      mark.replaceWith(...mark.childNodes);
    prose.normalize();
    nodes = [];
    let text = "";
    const walker = document.createTreeWalker(prose, NodeFilter.SHOW_TEXT);
    while (walker.nextNode()) {
      nodes.push({ node: walker.currentNode, start: text.length });
      text += solid(walker.currentNode.data);
    }
    const shown = fresh ? [...list, fresh] : list;
    const placed = shown.filter((h) => {
      const words = solid(h.text);
      h.end = h.start + words.length;
      h.placed = h.start !== undefined && text.slice(h.start, h.end) === words;
      return h.placed;
    });
    const last = new Map(); // the end of each highlight, for its button
    const plain = new Set(); // highlights with words that are not a link
    nodes.forEach(({ node, start }, k) => {
      const end = nodes[k + 1]?.start ?? text.length;
      const here = placed.filter((h) => h.start < end && h.end > start);
      // Space between blocks and table cells is not text.
      if (!here.length || (start === end && node.parentElement.matches("table, thead, tbody, tr, ul, ol, blockquote, .prose")))
        return;
      const at = []; // the place of each solid character in the node
      for (let i = 0; i < node.length; i++) if (solid(node.data[i])) at.push(i);
      const inside = (value) => value > start && value < end;
      const cuts = [...new Set([start, ...here.flatMap((h) => [h.start, h.end]).filter(inside), end])].sort((a, b) => a - b);
      if (start === end) cuts.push(end);
      for (let c = cuts.length - 2; c >= 0; c--) {
        const [a, b] = [cuts[c], cuts[c + 1]];
        const over = here.filter((h) => a === b || (h.start < b && h.end > a));
        if (!over.length) continue;
        // Space belongs to a highlight only between its words.
        const from = a === start && over.some((h) => h.start < a) ? 0 : (at[a - start] ?? 0);
        const goesOn = a === b || over.some((h) => h.end > b);
        const to = goesOn ? (at[b - start] ?? node.length) : at[b - start - 1] + 1;
        if (to < node.length) node.splitText(to);
        const part = from ? node.splitText(from) : node;
        const mark = element("mark", { className: "hl", data: { ids: over.map((h) => h.id).join(" ") } });
        if (over.every((h) => h === fresh)) mark.classList.add("fresh");
        part.replaceWith(mark);
        mark.append(part);
        for (const h of over) {
          if (h.end === b && a !== b) last.set(h, mark);
          if (!mark.closest("a")) plain.add(h);
        }
      }
    });
    // Every highlight ends with a button for the keyboard and screen readers. It is visible when
    // there is a note, or when a click on the words would follow a link.
    for (const [h, mark] of last) {
      if (h === fresh) continue;
      const words = h.text.replace(/\s+/g, " ");
      const button = element("button", { type: "button", className: "hl-open", data: { id: h.id } }, icon("note"));
      button.classList.toggle("bare", !h.note);
      button.classList.toggle("quiet", !h.note && plain.has(h));
      button.setAttribute("aria-label", `Highlight${h.note ? " with a note" : ""}: ${words.length > 80 ? words.slice(0, 80) + "…" : words}`);
      button.setAttribute("aria-haspopup", "dialog");
      button.onfocus = () => lit(h, true);
      button.onblur = () => lit(h, card.for === h);
      button.onclick = () => open(h);
      (mark.closest("a") ?? mark).after(button);
    }
    if (card.for) lit(card.for, true);
  }

  // Puts a box under a passage, or above it, inside the column and the window.
  function put(box, rects, above) {
    const frame = reader.getBoundingClientRect();
    const top = Math.min(...rects.map((r) => r.top));
    const under = rects.at(-1);
    const { offsetWidth: width, offsetHeight: height } = box;
    const ceiling = document.querySelector(".tools").getBoundingClientRect().bottom + 8;
    let y = under.bottom + 8;
    if (above) {
      if (top - height - 8 >= ceiling) y = top - height - 8;
      y = Math.max(ceiling, Math.min(y, innerHeight - height - 8));
    }
    const x = Math.min(under.right - width / 2, frame.right - width);
    box.style.left = Math.max(frame.left, x) + scrollX + "px";
    box.style.top = y + scrollY + "px";
  }

  // Saves a new highlight. Its ID stays the same for every attempt, so the hub keeps one.
  async function create(h, note) {
    const { id, text, prefix, suffix, start } = h;
    h.tried = true;
    let answer = await hub("POST", path, { id, text, prefix, suffix, position: start, note });
    // An earlier attempt may have arrived after all, with older words in the note.
    if ((answer.note ?? "") !== note.trim())
      answer = await hub("PATCH", `/v1/highlights/${id}`, { note });
    changes++;
    list.push(answer);
    return answer;
  }

  // Notes that could not be saved stay on this device, in case the page goes away too.
  const shelf = "unsaved:" + location.pathname;
  const unsaved = () => JSON.parse(localStorage.getItem(shelf)) ?? {};
  function shelve(h, note) {
    const all = unsaved();
    if (note === undefined) delete all[h.id];
    else {
      const { id, text, prefix, suffix, start } = h;
      all[id] = { id, text, prefix, suffix, start, note };
    }
    if (Object.keys(all).length) localStorage.setItem(shelf, JSON.stringify(all));
    else localStorage.removeItem(shelf);
  }

  // The card with a highlight's note.
  const card = element("section", { className: "hl-card", tabIndex: -1, hidden: true });
  card.setAttribute("role", "dialog");
  card.setAttribute("aria-label", "Highlight");
  const area = () => card.querySelector("textarea");
  const dirty = () => area() && area().value !== area().defaultValue;
  const placeCard = () => {
    const rects = card.for ? marks(card.for).flatMap((mark) => [...mark.getClientRects()]) : [];
    if (rects.length) put(card, rects);
  };
  const action = (label, act, name = label) => {
    const button = element("button", { type: "button", textContent: label, onclick: act });
    if (name !== label) button.setAttribute("aria-label", name);
    return button;
  };
  const trouble = () => {
    const line = element("p", { className: "trouble" });
    line.setAttribute("role", "alert");
    return line;
  };

  function fill(h, ...content) {
    if (card.for && card.for !== h) lit(card.for, false);
    card.for = h;
    card.replaceChildren(...content);
    card.hidden = false;
    hideBar();
    lit(h, true);
    opener(h)?.setAttribute("aria-expanded", "true");
    placeCard();
  }
  // Closes the card. Unsaved words keep it open, so that nothing typed is lost by accident.
  function close(focus) {
    const h = card.for;
    if (!h) return true;
    if (dirty()) {
      card.querySelector(".trouble").textContent = "This note is not saved. Save it, or select Cancel to discard it.";
      if (focus) area().focus();
      return false;
    }
    lit(h, false);
    marks(h).forEach((mark) => mark.classList.remove("target"));
    card.for = undefined;
    card.hidden = true;
    card.replaceChildren();
    if (h === fresh) {
      fresh = undefined;
      paint();
      if (focus) reselect(h);
      return true;
    }
    opener(h)?.removeAttribute("aria-expanded");
    if (focus) opener(h)?.focus({ preventScroll: true });
    return true;
  }

  function open(h) {
    if (card.for === h && !area()) return close(true);
    if (!close()) return area().focus();
    view(h);
    card.focus({ preventScroll: true });
  }
  function view(h) {
    const problem = trouble();
    const note = element("p", { className: h.note ? "words" : "words none", textContent: h.note || "No note." });
    const copied = element("span", { className: "copied" });
    copied.setAttribute("role", "status");
    fill(
      h,
      note,
      element(
        "div",
        { className: "row" },
        action(h.note ? "Edit" : "Add note", () => edit(h), h.note ? "Edit note" : "Add note"),
        action("Copy", async () => {
          copied.textContent = (await copyText(h.text)) ? "Copied." : "Could not copy.";
        }, "Copy highlighted text"),
        action("Delete", () => remove(h, problem), "Delete highlight"),
        action("Close", () => close(true)),
        copied,
      ),
      problem,
    );
  }

  // The note editor, for a highlight or for a fresh passage. Nothing is saved before Save note.
  function edit(h, draft) {
    const input = element("textarea", { maxLength: 2000, rows: 3, defaultValue: h.note ?? "", placeholder: "Your note on this passage" });
    input.setAttribute("aria-label", "Note on this highlight");
    if (draft !== undefined) input.value = draft;
    const problem = trouble();
    const save = element("button", { textContent: "Save note" });
    const form = element(
      "form",
      { className: "annotate" },
      input,
      problem,
      element("div", { className: "row" }, save, action("Cancel", () => {
        if (input.readOnly) return;
        input.value = input.defaultValue;
        shelve(h);
        // A failed attempt may have reached the hub without its answer reaching us.
        if (h.tried && !saved(h)) deleteHighlight(h.id).catch(() => {});
        close(true);
      })),
    );
    form.onsubmit = async (event) => {
      event.preventDefault();
      if (input.readOnly) return;
      const note = input.value;
      input.readOnly = true;
      problem.textContent = "";
      save.textContent = "Saving…";
      try {
        let answer;
        if (saved(h)) {
          answer = await hub("PATCH", `/v1/highlights/${h.id}`, { note });
          changes++;
          list[list.indexOf(h)] = answer;
        } else answer = await create(h, note);
        shelve(h);
        fresh = undefined;
        card.for = undefined;
        paint();
        view(answer);
        card.focus({ preventScroll: true });
        announce(answer.note ? "Note saved." : "Highlight saved without a note.");
      } catch (error) {
        shelve(h, note);
        problem.textContent = `Not saved. ${error.message} Your note is still here, so you can try again.`;
        input.readOnly = false;
        save.textContent = "Save note";
      }
    };
    fill(h, form);
    input.focus({ preventScroll: true });
    card.scrollIntoView({ block: "nearest" });
  }

  async function remove(h, problem) {
    problem.textContent = "";
    try {
      await deleteHighlight(h.id);
    } catch (error) {
      problem.textContent = `Not deleted. ${error.message}`;
      return;
    }
    changes++;
    list = list.filter((other) => other !== h);
    if (card.for === h) close();
    paint();
    tell("Highlight deleted.", "Undo", async () => {
      const back = await hub("POST", `/v1/highlights/${h.id}/restore`);
      changes++;
      list = [...list.filter((other) => other.id !== back.id), back];
      paint();
      opener(back)?.focus({ preventScroll: true });
      announce("The highlight is back.");
    }).focus({ preventScroll: true });
  }

  // The bar for selected text.
  let chosen; // the selected passage
  let origin; // what had the focus before the bar
  let sending = false;
  let held = false; // a finger or button is down on the bar
  let down = false; // the mouse button is down, so the selection is still growing
  let touch = matchMedia("(pointer: coarse)").matches;
  let timer;
  const message = element("p");
  message.setAttribute("role", "status");
  const bar = element(
    "div",
    { className: "hl-bar", hidden: true },
    action("Highlight", async () => {
      if (sending) return;
      const h = chosen;
      const byKey = bar.contains(document.activeElement);
      const same = list.find((other) => other.placed && other.start === h.start && other.end === h.end);
      if (same) return reopen(same);
      if (!short(h)) return;
      sending = true;
      message.textContent = "Saving…";
      try {
        const answer = await create(h, "");
        drop();
        paint();
        announce("Highlighted.");
        if (byKey) opener(answer)?.focus({ preventScroll: true });
      } catch (error) {
        message.textContent = `Not saved. ${error.message} Try again.`;
      }
      sending = false;
    }),
    action("Add note", () => {
      if (sending) return;
      const h = chosen;
      const same = list.find((other) => other.placed && other.start === h.start && other.end === h.end);
      if (!close()) return area().focus();
      if (same) return reopen(same, true);
      if (!short(h)) return;
      drop();
      fresh = h;
      paint();
      edit(h);
    }),
    action("Copy", async () => {
      message.textContent = (await copyText(chosen.text)) ? "Copied." : "Could not copy. The text is still selected.";
    }, "Copy selected text"),
    message,
  );
  bar.setAttribute("role", "group");
  bar.setAttribute("aria-label", "Selected text");
  const short = (h) => {
    if (h.text.length <= 10000) return true;
    message.textContent = "This is too long to highlight. Select at most 10,000 characters.";
    return false;
  };
  const reopen = (h, editing) => {
    drop();
    if (!close()) return area().focus();
    if (editing) return edit(h);
    view(h);
    card.focus({ preventScroll: true });
  };
  const hideBar = () => {
    bar.hidden = true;
    chosen = origin = undefined;
  };
  const drop = () => {
    getSelection().removeAllRanges();
    hideBar();
  };

  // The selected part of the article.
  function passage() {
    const selection = getSelection();
    if (selection.isCollapsed || !selection.rangeCount) return;
    const range = selection.getRangeAt(0).cloneRange();
    const starts = prose.contains(range.startContainer);
    const ends = prose.contains(range.endContainer);
    if (!starts && !ends) return;
    if (!starts) range.setStart(prose, 0);
    if (!ends) range.setEnd(prose, prose.childNodes.length);
    const words = solid(range.toString());
    if (!words) return;
    const before = document.createRange();
    before.selectNodeContents(prose);
    before.setEnd(range.startContainer, range.startOffset);
    const after = document.createRange();
    after.selectNodeContents(prose);
    after.setStart(range.endContainer, range.endOffset);
    // The browser's own text keeps paragraphs and table cells apart.
    const shown = starts && ends ? selection.toString() : "";
    const start = solid(before.toString()).length;
    return {
      range,
      start,
      end: start + words.length,
      text: (solid(shown) === words ? shown : range.toString()).trim(),
      prefix: before.toString().slice(-64).toWellFormed?.() ?? before.toString().slice(-64),
      suffix: after.toString().slice(0, 64).toWellFormed?.() ?? after.toString().slice(0, 64),
    };
  }

  function check() {
    if (held || sending || (down && !touch)) return;
    const next = passage();
    if (!next) {
      if (!bar.contains(document.activeElement)) hideBar();
      return;
    }
    if (chosen && next.start === chosen.start && next.end === chosen.end) return;
    if (card.for && !dirty() && !area()) close();
    chosen = { ...next, id: crypto.randomUUID() };
    message.textContent = "";
    bar.classList.toggle("touch", touch);
    bar.hidden = false;
    placeBar();
  }
  const placeBar = () => {
    if (touch) bar.removeAttribute("style");
    else put(bar, [...chosen.range.getClientRects()].filter((r) => r.width), true);
  };
  const soon = () => {
    clearTimeout(timer);
    timer = setTimeout(check, 150);
  };
  // Selects a passage again, after its editor was cancelled.
  function reselect(h) {
    if (touch) return;
    const spot = (offset, atEnd) => {
      const { node, start } = nodes.findLast((n) => (atEnd ? n.start < offset : n.start <= offset) && solid(n.node.data));
      let left = offset - start;
      let i = 0;
      for (; i < node.length; i++) {
        if (!solid(node.data[i])) continue;
        if (left-- === (atEnd ? 1 : 0)) break;
      }
      return [node, atEnd ? i + 1 : i];
    };
    getSelection().setBaseAndExtent(...spot(h.start), ...spot(h.end, true));
    check();
    origin = document.body;
    bar.querySelectorAll("button")[1].focus({ preventScroll: true });
  }

  document.addEventListener("selectionchange", soon);
  document.addEventListener("pointerdown", (event) => {
    touch = event.pointerType === "touch";
    held = bar.contains(event.target);
    down = !held;
    if (!card.contains(event.target) && !held && !event.target.closest(".notice")) {
      if (area() && !dirty() && !area().readOnly) close();
      else if (!area()) close();
    }
  }, true);
  for (const type of ["pointerup", "pointercancel"])
    document.addEventListener(type, () => {
      held = down = false;
      soon();
    }, true);
  // Pressing the bar must not move the focus or drop the selection.
  bar.addEventListener("mousedown", (event) => event.preventDefault());
  document.addEventListener("keydown", (event) => {
    if (event.key === "Tab" && !event.shiftKey && !bar.hidden && !bar.contains(document.activeElement) && !card.contains(document.activeElement)) {
      event.preventDefault();
      origin = document.activeElement;
      bar.querySelector("button").focus({ preventScroll: true });
    }
    if (event.key !== "Escape") return;
    if (!bar.hidden) {
      const from = origin;
      const inside = bar.contains(document.activeElement);
      drop();
      if (inside) document.activeElement.blur();
      from?.focus?.({ preventScroll: true });
    } else if (card.for && !area()?.readOnly) close(true);
  });
  card.addEventListener("focusout", ({ relatedTarget }) => {
    if (relatedTarget && !card.contains(relatedTarget) && !area()) close();
  });
  prose.addEventListener("click", (event) => {
    const mark = event.target.closest("mark.hl");
    if (!mark || event.target.closest("a") || event.detail > 1 || !getSelection().isCollapsed) return;
    const [h] = list
      .filter((other) => mark.dataset.ids.split(" ").includes(other.id))
      .sort((a, b) => a.end - a.start - (b.end - b.start));
    if (h) open(h);
  });
  new ResizeObserver(placeCard).observe(prose);
  addEventListener("resize", () => {
    placeCard();
    if (chosen) placeBar();
  });
  reader.append(bar, card, status);

  // Dismissible inline banner above .prose for persistent non-undo reader warnings.
  function banner(text, linkHref, linkLabel) {
    reader.querySelector(".reader-banner")?.remove();
    const line = element("p", { textContent: text });
    const dismiss = element(
      "button",
      { type: "button", className: "dismiss" },
      icon("x"),
    );
    dismiss.setAttribute("aria-label", "Dismiss message");
    const box = element("div", { className: "reader-banner" }, line);
    box.setAttribute("role", "status");
    if (linkHref && linkLabel) {
      box.append(element("a", { href: linkHref, textContent: linkLabel }));
    }
    dismiss.onclick = () => box.remove();
    box.append(dismiss);
    prose.before(box);
    return box;
  }

  const clearTarget = () =>
    prose
      .querySelectorAll("mark.hl.target")
      .forEach((mark) => mark.classList.remove("target"));

  const show = (h) => {
    clearTarget();
    const ms = marks(h);
    if (!ms.length) return;
    ms.forEach((mark) => mark.classList.add("target"));
    lit(h, true);
    ms[0].scrollIntoView({ block: "center" });
    if (h.note) {
      view(h);
      card.focus({ preventScroll: true });
    } else {
      const btn = opener(h);
      if (btn) {
        btn.focus({ preventScroll: true });
        btn.addEventListener(
          "blur",
          () => {
            if (card.for !== h) clearTarget();
          },
          { once: true },
        );
      }
    }
  };
  async function load() {
    const at = changes;
    const answer = await (early ?? hub("GET", path)).finally(() => (early = undefined));
    if (at !== changes) return;
    list = answer.highlights;
    paint();
  }
  async function begin() {
    await load();
    const target = location.hash.match(/^#highlight-(.+)$/)?.[1];
    const [left] = Object.values(unsaved());
    const lost = list.filter((h) => !h.placed).length;
    if (target) {
      const h = list.find((other) => other.id === target);
      if (!h) banner("This highlight was deleted.", "/highlights", "View in Highlights");
      else if (!h.placed)
        banner(
          "This passage can no longer be found in this article.",
          "/highlights",
          "View in Highlights",
        );
      else {
        show(h);
        // Pictures above it may still be loading.
        if (document.readyState !== "complete")
          addEventListener("load", () => location.hash === "#highlight-" + target && show(h));
      }
    } else if (left) {
      tell("A note on this article was not saved.", "Open it", async () => {
        const known = list.find((other) => other.id === left.id);
        if (known) edit(known, left.note);
        else {
          fresh = left;
          left.tried = true;
          const { note } = left;
          delete left.note;
          paint();
          edit(left, note);
        }
      });
    } else if (lost && !document.querySelector(".notice"))
      banner(
        `${lost === 1 ? "1 highlight" : lost + " highlights"} can no longer be found in this article.`,
        "/highlights",
        "View in Highlights",
      );
  }
  const start = () =>
    begin().catch(() => tell("Highlights could not be loaded.", "Try again", begin));
  start();
  // Another device may have changed them while this page was in the background.
  const refresh = () => {
    if (document.hidden || early || card.for || fresh || sending || !getSelection().isCollapsed) return;
    const at = changes;
    hub("GET", path).then(({ highlights }) => {
      if (at !== changes || card.for || fresh || !getSelection().isCollapsed) return;
      const plain = ({ id, note }) => id + (note ?? "");
      if (highlights.map(plain).join() === list.map(plain).join()) return;
      list = highlights;
      paint();
    }, () => {});
  };
  document.addEventListener("visibilitychange", refresh);
  addEventListener("pageshow", (event) => event.persisted && refresh());
}

// Saves the note in a form on the Highlights page, and says there when that fails.
async function saveListed(form) {
  const area = form.querySelector("textarea");
  const problem = form.querySelector(".trouble");
  if (area.readOnly) return false;
  area.readOnly = true;
  problem.textContent = "";
  try {
    const { note = "" } = await hub("PATCH", `/v1/highlights/${form.dataset.highlight}`, { note: area.value });
    const item = form.closest(".quote");
    area.value = area.defaultValue = note;
    item.querySelector(".remark").hidden = !note;
    item.querySelector(".remark span").textContent = note;
    item.querySelector(".annotate summary span").textContent = note ? "Edit note" : "Add note";
    return true;
  } catch (error) {
    form.closest("details").open = true;
    problem.textContent = `Not saved. ${error.message} Your note is still here, so you can try again.`;
    return false;
  } finally {
    area.readOnly = false;
  }
}

// The Highlights page. Returns a function for new search results.
function setupHighlightList() {
  const results = document.querySelector("#results");
  const status = document.querySelector("#status");
  const days = () => {
    const today = new Date().toDateString();
    const yesterday = new Date(new Date().setDate(new Date().getDate() - 1)).toDateString();
    for (const time of results.querySelectorAll(".quote time")) {
      const day = new Date(time.dateTime).toDateString();
      if (day === today) time.textContent = "Today";
      else if (day === yesterday) time.textContent = "Yesterday";
    }
  };
  const recount = (item, change) => {
    const group = item.closest(".source");
    const total = group.querySelector(".total");
    const count = (total.dataset.count = Number(total.dataset.count) + change);
    total.textContent = count === 1 ? "1 highlight" : count + " highlights";
    group.hidden = !group.querySelector(".quote:not([hidden])");
  };
  const reload = async () => {
    const url = new URL(location.href);
    url.searchParams.set("partial", "1");
    const response = await fetch(url).catch(() => undefined);
    if (!response?.ok) return;
    results.innerHTML = await response.text();
    days();
  };
  const finish = (item, focus) => {
    const editor = item.querySelector(".annotate");
    editor.open = false;
    if (focus) editor.querySelector("summary").focus();
  };
  results.addEventListener("submit", async (event) => {
    event.preventDefault();
    if (await saveListed(event.target)) {
      finish(event.target.closest(".quote"), true);
      status.textContent = "Note saved.";
    }
  });
  results.addEventListener("keydown", (event) => {
    const area = event.target.closest(".annotate textarea");
    if (event.key !== "Escape" || !area) return;
    if (area.value === area.defaultValue) finish(area.closest(".quote"), true);
    else area.form.querySelector(".trouble").textContent = "This note is not saved. Save it, or select Cancel to discard it.";
  });
  results.addEventListener("click", async (event) => {
    const act = event.target.closest("[data-act]")?.dataset.act;
    const item = event.target.closest(".quote");
    if (act === "cancel") {
      const area = item.querySelector("textarea");
      if (area.readOnly) return;
      area.value = area.defaultValue;
      item.querySelector(".trouble").textContent = "";
      finish(item, true);
    }
    if (act === "copy")
      status.textContent = (await copyText(item.querySelector(".passage").textContent)) ? "Copied to clipboard." : "Could not copy.";
    if (act !== "delete") return;
    const id = item.dataset.highlight;
    try {
      await deleteHighlight(id);
    } catch (error) {
      tell(`Not deleted. ${error.message}`).focus({ preventScroll: true });
      return;
    }
    item.hidden = true;
    recount(item, -1);
    tell("Highlight deleted.", "Undo", async () => {
      await hub("POST", `/v1/highlights/${id}/restore`);
      if (item.isConnected) {
        item.hidden = false;
        recount(item, 1);
      } else await reload();
      results.querySelector(`#highlight-${id} [data-act=delete]`)?.focus();
    }).focus({ preventScroll: true });
    if (!results.querySelector(".quote:not([hidden])") && !drafts().length) await reload();
  });
  days();
  return days;
}
