// Runs inside the page after the user asks to save it, so it must stay self-contained.
// It copies only what the page shows this reader. Text that the page hides or cuts off,
// as many paywalls do, is left out. It requests nothing and changes nothing.
export function capturePage() {
  if (!["text/html", "application/xhtml+xml"].includes(document.contentType)) return { unsupported: true };

  const dropped = new Set(
    "script style noscript template iframe frame object embed canvas video audio svg input textarea select link meta base".split(" "),
  );
  const kept = "id class alt title width height colspan rowspan datetime itemprop rel role lang dir aria-hidden aria-modal".split(" ");
  const web = (value) => /^https?:/i.test(value);
  const out = document.implementation.createHTMLDocument("");

  function copy(node, parent, visible, floor) {
    if (node.nodeType === Node.TEXT_NODE) {
      if (visible) parent.append(node.data);
      return;
    }
    if (node.nodeType !== Node.ELEMENT_NODE || dropped.has(node.localName)) return;
    const style = getComputedStyle(node);
    if (style.display === "none" || style.contentVisibility === "hidden") return;
    const shown = style.visibility === "visible";

    const hasBox = style.display !== "contents" && style.display !== "inline";
    if (hasBox) {
      const box = node.getBoundingClientRect();
      if (box.height > 0 && box.top >= floor) return; // below the edge of a clipped container
      if (node !== document.body) {
        if (["auto", "scroll"].includes(style.overflowY)) floor = Infinity; // the reader can scroll to it
        else if (["hidden", "clip"].includes(style.overflowY) && node.scrollHeight > node.clientHeight + 1) {
          floor = Math.min(floor, box.bottom);
        }
      }
    }

    let element;
    try {
      element = out.createElement(node.localName);
    } catch {
      element = out.createElement("span");
    }
    for (const name of kept) {
      if (node.hasAttribute(name)) element.setAttribute(name, node.getAttribute(name));
    }
    if (node.localName === "a" && web(node.href)) element.setAttribute("href", node.href);
    if (node.localName === "img") {
      const source = [node.currentSrc, node.src].find(web);
      if (!shown || !source) return;
      element.setAttribute("src", source); // the version Chrome chose, with an absolute address
    }
    parent.append(element);
    for (const child of node.childNodes) copy(child, element, shown, floor);
  }
  for (const child of document.body?.childNodes ?? []) copy(child, out.body, true, Infinity);

  out.title = document.title;
  for (const meta of document.querySelectorAll("meta[content]")) {
    const name = meta.getAttribute("property") ?? meta.getAttribute("name") ?? "";
    if (!/^(og:|article:|twitter:|dc\.|citation_|author$|description$)/i.test(name)) continue;
    const element = out.createElement("meta");
    element.setAttribute(meta.hasAttribute("property") ? "property" : "name", name);
    element.setAttribute("content", meta.content);
    out.head.append(element);
  }

  // Trust the canonical link only to tidy this page's own address. Single-page sites often leave a stale one.
  const url = new URL(location.href);
  if (!/^#[!/]/.test(url.hash)) url.hash = "";
  let source = url.href;
  const canonical = document.querySelector("link[rel~=canonical]")?.href;
  if (canonical && web(canonical)) {
    const tidy = new URL(canonical);
    if (tidy.origin === url.origin && tidy.pathname === url.pathname) source = tidy.href;
  }

  // Prefer the headline without the site name that tabs usually add.
  const headline = document.querySelector('meta[property="og:title"]')?.content.trim();
  const title = headline && document.title.includes(headline) ? headline : document.title.trim();
  return { url: source, title: title.slice(0, 500).toWellFormed(), html: out.documentElement.outerHTML };
}
