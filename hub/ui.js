const root = document.documentElement;
const system = matchMedia("(prefers-color-scheme: dark)");
function theme() {
  root.dataset.theme =
    localStorage.getItem("theme") || (system.matches ? "dark" : "light");
}
theme();
system.addEventListener("change", theme);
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
  const bulk = document.querySelector("#bulk");
  if (bulk) setupBulk(bulk);
  if (input) searchLibrary(input);
  else if (document.querySelector("#viewer")) setupReader();
  else setupCopy();
});

function searchLibrary(input) {
  let timer, request;
  const results = document.querySelector("#results");
  input.oninput = () => {
    clearTimeout(timer);
    request?.abort();
    const url = new URL(location.href);
    if (input.value.trim()) url.searchParams.set("q", input.value.trim());
    else url.searchParams.delete("q");
    for (const link of results.querySelectorAll("nav a")) {
      const tab = new URL(link.href);
      if (input.value.trim()) tab.searchParams.set("q", input.value.trim());
      else tab.searchParams.delete("q");
      link.href = tab;
    }
    timer = setTimeout(async () => {
      request = new AbortController();
      const partial = new URL(url);
      partial.searchParams.set("partial", "1");
      try {
        const response = await fetch(partial, { signal: request.signal });
        if (!response.ok) throw Error();
        results.innerHTML = await response.text();
        history.replaceState(null, "", url);
      } catch (error) {
        if (error.name !== "AbortError")
          results.textContent = "Search unavailable. Press Enter to retry.";
      }
    }, 220);
  };
}

function setupBulk(form) {
  const picked = form.querySelector("#picked");
  const update = () => {
    const count = document.querySelectorAll(".pick:checked").length;
    picked.textContent = count === 1 ? "1 selected" : `${count} selected`;
  };
  document.addEventListener("change", (event) => {
    if (event.target.matches(".pick")) update();
  });
  form.addEventListener("reset", () => setTimeout(update));
  form.addEventListener("submit", () => {
    form.elements.back.value = location.pathname + location.search;
  });
  update();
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

function setupReader() {
  setupFigures();
  const reader = document.querySelector(".reader");
  const bar = document.querySelector("progress");
  const key = "pending:" + location.pathname;
  let saved = Number(reader.dataset.position);
  let timer;
  const distance = () =>
    Math.max(0, document.documentElement.scrollHeight - innerHeight);
  const ratio = () =>
    distance() ? Math.min(1, Math.max(0, scrollY / distance())) : 0;
  async function save() {
    clearTimeout(timer);
    if (!distance()) return;
    const next = Math.round(ratio() * 10000);
    if (next === saved && !localStorage.getItem(key)) return;
    localStorage.setItem(key, String(next));
    try {
      const response = await fetch(location.pathname + "/position", {
        method: "POST",
        body: String(next),
        keepalive: true,
      });
      if (response.ok && localStorage.getItem(key) === String(next)) {
        saved = next;
        localStorage.removeItem(key);
      }
    } catch {
      /* Retry the pending position on the next visit. */
    }
  }
  reader.dataset.size = localStorage.getItem("size") || "normal";
  document.querySelector("#size").onclick = () => {
    const position = ratio();
    reader.dataset.size = { normal: "large", large: "small", small: "normal" }[
      reader.dataset.size
    ];
    localStorage.setItem("size", reader.dataset.size);
    scrollTo(0, position * distance());
  };
  const update = () => (bar.value = distance() ? ratio() * 100 : 100);
  addEventListener("load", () => {
    const pending = localStorage.getItem(key);
    if (!location.hash)
      scrollTo(0, (distance() * Number(pending ?? saved)) / 10000);
    update();
    let dirty = !!pending;
    const flush = () => {
      if (dirty) {
        dirty = false;
        save();
      }
    };
    addEventListener(
      "scroll",
      () => {
        update();
        dirty = true;
        clearTimeout(timer);
        timer = setTimeout(flush, 1200);
      },
      { passive: true },
    );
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
