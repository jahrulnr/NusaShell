// Read-only layout and accessibility probe for a rendered page.
// Evaluate the whole file in the page; it returns a JSON string of suspects.
(() => {
  const LIMIT = 15;
  const root = document.documentElement;
  const vw = root.clientWidth;
  const vh = root.clientHeight;
  const out = { size: `${vw}x${vh}`, wide: [], clipped: [], small: [], covered: [],
    unnamed: [], contrast: [], unknownContrast: 0, iosZoom: [], more: {} };

  const add = (key, item) => {
    if (out[key].length < LIMIT) out[key].push(item);
    else out.more[key] = (out.more[key] || 0) + 1;
  };
  const name = (el) => {
    // Never read field values: they can hold private data.
    const text = (el.innerText || "").trim().replace(/\s+/g, " ").slice(0, 40);
    const cls = typeof el.className === "string" && el.className.trim();
    return el.tagName.toLowerCase() + (el.id ? `#${el.id}` : cls ? `.${cls.split(/\s+/)[0]}` : "") +
      (text && !el.matches("textarea,select") ? ` "${text}"` : "");
  };
  // Composed-tree walk, so open shadow roots are included.
  const parent = (el) => el.assignedSlot || el.parentElement ||
    (el.getRootNode() instanceof ShadowRoot ? el.getRootNode().host : null);
  const all = [];
  const walk = (node) => {
    for (const el of node.querySelectorAll("*")) {
      all.push(el);
      if (el.shadowRoot) walk(el.shadowRoot);
    }
  };
  walk(document);

  const hidden = (el) => {
    for (let e = el; e; e = parent(e)) {
      const s = getComputedStyle(e);
      if (s.display === "none" || Number(s.opacity) === 0 || e.inert) return true;
    }
    return getComputedStyle(el).visibility !== "visible";
  };
  const shown = all.filter((el) => {
    const r = el.getBoundingClientRect();
    return r.width > 1 && r.height > 1 && !hidden(el);
  });

  // Sideways scrolling of the page, ignoring content inside its own scroller.
  const scrolls = (el) => {
    for (let e = parent(el); e && e !== document.body && e !== root; e = parent(e)) {
      if (getComputedStyle(e).overflowX !== "visible") return true;
    }
    return false;
  };
  if (root.scrollWidth > vw + 1) {
    for (const el of shown) {
      const r = el.getBoundingClientRect();
      const past = Math.round(r.right + scrollX - vw);
      if (past > 1 && !scrolls(el)) add("wide", `${name(el)} +${past}px`);
    }
    if (!out.wide.length) out.wide.push(`page is ${root.scrollWidth - vw}px too wide, cause not found`);
  }

  // Text cut off by its own box.
  const ownText = (el) => [...el.childNodes].some((n) => n.nodeType === 3 && n.data.trim());
  for (const el of shown) {
    if (!ownText(el)) continue;
    const s = getComputedStyle(el);
    const cut = (v) => v === "hidden" || v === "clip";
    if ((cut(s.overflowX) && el.scrollWidth > el.clientWidth + 1) ||
        (cut(s.overflowY) && el.scrollHeight > el.clientHeight + 2)) add("clipped", name(el));
  }

  // Controls: name, size, reachability.
  const CONTROL = "a[href],button,input:not([type=hidden]),select,textarea,summary," +
    "[role=button],[role=link],[role=checkbox],[role=radio],[role=switch],[role=tab],[role=menuitem]";
  const controls = shown.filter((el) => el.matches(CONTROL));
  const enabled = controls.filter((el) => !el.matches(":disabled,[aria-disabled=true]"));
  // A label is part of the target of its checkbox or radio.
  const box = (el) => {
    const r = el.getBoundingClientRect();
    let [l, t, rt, b] = [r.left, r.top, r.right, r.bottom];
    if (el.matches("input[type=checkbox],input[type=radio]")) {
      for (const lab of el.labels || []) {
        const q = lab.getBoundingClientRect();
        if (q.width && q.height) [l, t, rt, b] = [Math.min(l, q.left), Math.min(t, q.top), Math.max(rt, q.right), Math.max(b, q.bottom)];
      }
    }
    return { l, t, r: rt, b, w: rt - l, h: b - t, x: (l + rt) / 2, y: (t + b) / 2 };
  };
  const boxes = enabled.map((el) => ({ el, ...box(el) }));
  const isSmall = (b) => b.w < 23.5 || b.h < 23.5;
  const inline = (el) => el.matches("a[href]") && getComputedStyle(el).display === "inline" &&
    parent(el) && ownText(parent(el));
  // A 24px circle on a small target may not touch another target or its circle.
  const crowds = (a, b) => {
    if (a.el.contains(b.el) || b.el.contains(a.el)) return false;
    const dx = Math.max(b.l - a.x, 0, a.x - b.r);
    const dy = Math.max(b.t - a.y, 0, a.y - b.b);
    return Math.hypot(dx, dy) < 12 || (isSmall(b) && Math.hypot(a.x - b.x, a.y - b.y) < 24);
  };
  for (const a of boxes) {
    if (isSmall(a) && !inline(a.el) && boxes.some((b) => b !== a && crowds(a, b))) {
      add("small", `${name(a.el)} ${Math.round(a.w)}x${Math.round(a.h)}`);
    }
  }

  const within = (el, host) => {
    for (let e = el; e; e = parent(e)) if (e === host) return true;
    return false;
  };
  for (const el of enabled) {
    const r = el.getClientRects()[0];
    if (!r) continue;
    const x = r.left + r.width / 2;
    const y = r.top + r.height / 2;
    if (x < 0 || y < 0 || x >= vw || y >= vh) continue; // scroll and run again
    let hit = document.elementFromPoint(x, y);
    while (hit && hit.shadowRoot) {
      const deeper = hit.shadowRoot.elementFromPoint(x, y);
      if (!deeper || deeper === hit) break;
      hit = deeper;
    }
    const byLabel = hit && [...(el.labels || [])].some((lab) => within(hit, lab));
    if (hit && !within(hit, el) && !within(el, hit) && !byLabel) add("covered", `${name(el)} under ${name(hit)}`);
  }

  for (const el of controls) {
    const ids = (el.getAttribute("aria-labelledby") || "").split(/\s+/).filter(Boolean);
    const labelled = ids.some((id) => (el.getRootNode().getElementById(id)?.textContent || "").trim());
    const field = el.matches("input,select,textarea");
    const inputButton = el.matches("input[type=submit],input[type=reset],input[type=button]");
    const alt = [...el.querySelectorAll("img[alt],[aria-label],svg title")]
      .some((n) => (n.getAttribute("alt") || n.getAttribute("aria-label") || n.textContent || "").trim());
    const named = labelled || (el.getAttribute("aria-label") || "").trim() || el.title.trim() ||
      [...(el.labels || [])].some((l) => l.textContent.trim()) ||
      (field ? inputButton ? el.value || el.type !== "button" : el.type === "image" && el.alt
        : (el.innerText || "").trim() || alt);
    if (!named) add("unnamed", name(el));
  }

  // Contrast on plain backgrounds. The canvas turns any CSS color into RGBA.
  const ctx = document.createElement("canvas").getContext("2d", { willReadFrequently: true });
  const cache = new Map();
  const rgba = (color) => {
    if (!cache.has(color)) {
      ctx.clearRect(0, 0, 1, 1);
      ctx.fillStyle = "#000";
      ctx.fillStyle = color;
      ctx.fillRect(0, 0, 1, 1);
      const d = ctx.getImageData(0, 0, 1, 1).data;
      cache.set(color, [d[0], d[1], d[2], d[3] / 255]);
    }
    return cache.get(color);
  };
  const over = (a, b) => [0, 1, 2].map((i) => a[i] * a[3] + b[i] * (1 - a[3])).concat(1);
  const lum = (c) => {
    const [r, g, b] = c.map((v) => { v /= 255; return v <= 0.04045 ? v / 12.92 : ((v + 0.055) / 1.055) ** 2.4; });
    return 0.2126 * r + 0.7152 * g + 0.0722 * b;
  };
  const canvasColor = rgba(matchMedia("(prefers-color-scheme: dark)").matches &&
    /dark/.test(getComputedStyle(root).colorScheme) ? "#121212" : "#fff");
  const backdrop = (el) => {
    const layers = [];
    for (let e = el; e; e = parent(e)) {
      const s = getComputedStyle(e);
      if (s.backgroundImage !== "none" || Number(s.opacity) < 1 || s.mixBlendMode !== "normal") return null;
      const c = rgba(s.backgroundColor);
      if (c[3] > 0) layers.push(c);
      if (c[3] === 1) break;
    }
    return layers.reverse().reduce((under, c) => over(c, under), canvasColor);
  };
  for (const el of shown) {
    if (!ownText(el) || el.closest(":disabled,[aria-disabled=true]")) continue;
    const bg = backdrop(el);
    if (!bg) { out.unknownContrast++; continue; }
    const s = getComputedStyle(el);
    const [hi, lo] = [lum(over(rgba(s.color), bg).slice(0, 3)), lum(bg.slice(0, 3))].sort((a, b) => b - a);
    const ratio = (hi + 0.05) / (lo + 0.05);
    const px = parseFloat(s.fontSize);
    const need = px >= 24 || (px >= 18.66 && Number(s.fontWeight) >= 700) ? 3 : 4.5;
    if (ratio < need) add("contrast", `${name(el)} ${ratio.toFixed(2)} needs ${need}`);
  }

  const NOT_TYPED = /^(checkbox|radio|range|button|submit|reset|file|color|image)$/;
  for (const el of enabled) {
    if (!el.matches("input,select,textarea") || NOT_TYPED.test(el.type)) continue;
    const px = parseFloat(getComputedStyle(el).fontSize);
    if (px < 16) add("iosZoom", `${name(el)} ${px}px`);
  }
  return JSON.stringify(out, null, 2);
})();
