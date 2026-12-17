// Champion and item icons come from Riot's Data Dragon. If one fails to
// load (new champion, odd id, offline), drop the image so the initials
// placeholder behind it shows instead of a broken image.
document.addEventListener("error", function (e) {
  var el = e.target;
  if (el && el.tagName === "IMG") {
    if (el.parentElement && (el.parentElement.classList.contains("icon") || el.parentElement.hasAttribute("data-initials"))) {
      el.remove();
    } else {
      el.style.visibility = "hidden";
    }
  }
}, true);

// Hover details: anything with data-tip shows it in a small card that
// follows the pointer (first line bold, one line per newline). Keyboard
// focus shows it too.
(function () {
  var tip = null, cur = null;
  function place(x, y) {
    var r = tip.getBoundingClientRect();
    var left = x + 14, top = y + 16;
    if (left + r.width > innerWidth - 8) left = x - r.width - 14;
    if (top + r.height > innerHeight - 8) top = y - r.height - 14;
    tip.style.left = Math.max(8, left) + "px";
    tip.style.top = Math.max(8, top) + "px";
  }
  function show(el, x, y) {
    if (!tip) {
      tip = document.createElement("div");
      tip.className = "tip";
      tip.setAttribute("role", "tooltip");
      document.body.appendChild(tip);
    }
    cur = el;
    tip.textContent = el.getAttribute("data-tip");
    tip.hidden = false;
    place(x, y);
  }
  function hide() { if (tip) tip.hidden = true; cur = null; }
  document.addEventListener("mousemove", function (e) {
    var el = e.target.closest && e.target.closest("[data-tip]");
    if (!el) { if (cur) hide(); return; }
    if (el !== cur) show(el, e.clientX, e.clientY); else place(e.clientX, e.clientY);
  });
  document.addEventListener("focusin", function (e) {
    var el = e.target.closest && e.target.closest("[data-tip]");
    if (!el) return;
    var r = el.getBoundingClientRect();
    show(el, r.right, r.bottom);
  });
  document.addEventListener("focusout", hide);
  document.addEventListener("scroll", hide, true);
})();

// Champ select and in game: follow the server's event stream, swapping in
// each board it sends, and count the phase timer down between updates.
// When a game starts, the champ select page moves to the in-game page, and
// when the next champ select starts, the in-game page moves back. Only a
// change does it, so either page can still be opened by hand.
(function () {
  var root = document.querySelector("[data-stream]");
  if (!root) return;
  var renderedAt = Date.now();
  var follow = { "/champ-select": ["game", "/in-game"], "/in-game": ["select", "/champ-select"] }[location.pathname];
  function stage() {
    var el = root.querySelector("[data-phase]");
    var p = el ? el.getAttribute("data-phase") : "";
    if (p === "ChampSelect") return "select";
    if (/^(GameStart|InProgress|Reconnect)$/.test(p)) return "game";
    return "other";
  }
  var lastStage = stage();

  function tick() {
    var els = root.querySelectorAll("[data-left]");
    for (var i = 0; i < els.length; i++) {
      var left = Math.max(0, +els[i].getAttribute("data-left") - (Date.now() - renderedAt));
      var s = Math.ceil(left / 1000);
      els[i].textContent = s >= 60 ? Math.floor(s / 60) + ":" + ("0" + (s % 60)).slice(-2) : String(s);
      els[i].classList.toggle("low", s <= 10);
    }
  }
  tick();
  setInterval(tick, 250);

  if (!window.EventSource) return;
  var src = new EventSource(root.getAttribute("data-stream"));
  src.addEventListener("board", function (e) {
    // Keep rune pages the way I left them (open or folded) across updates.
    var open = {}, had = {};
    root.querySelectorAll("details[data-key]").forEach(function (d) {
      had[d.getAttribute("data-key")] = true;
      open[d.getAttribute("data-key")] = d.open;
    });
    root.innerHTML = e.data;
    root.querySelectorAll("details[data-key]").forEach(function (d) {
      var k = d.getAttribute("data-key");
      if (had[k]) d.open = open[k];
    });
    renderedAt = Date.now();
    tick();
    root.classList.remove("offline");
    var now = stage();
    if (follow && now !== lastStage && now === follow[0]) { location.href = follow[1]; return; }
    lastStage = now;
  });
  // EventSource reconnects by itself (say, after serve restarts); until
  // then, show that the board may be out of date.
  src.addEventListener("error", function () { root.classList.add("offline"); });
  src.addEventListener("open", function () { root.classList.remove("offline"); });
})();

// Header: when the tabs don't fit beside the account and sync controls,
// show only their icons (the current tab keeps its name) rather than let
// the last ones scroll out of sight.
(function () {
  var top = document.querySelector(".top-inner"), nav = document.querySelector("header .nav");
  if (!top || !nav) return;
  function fit() {
    top.classList.remove("nav-compact");
    if (nav.scrollWidth > nav.clientWidth + 1) top.classList.add("nav-compact");
  }
  fit();
  if (window.ResizeObserver) new ResizeObserver(fit).observe(top);
  else addEventListener("resize", fit);
  if (document.fonts && document.fonts.ready) document.fonts.ready.then(fit);
})();

// Rune pages: Import puts the page in the League client. It's a click
// only; nothing imports by itself. The board is replaced on every update,
// so the click is caught on the document.
document.addEventListener("click", function (e) {
  var btn = e.target.closest && e.target.closest("button[data-import]");
  if (!btn) return;
  var status = btn.parentElement.querySelector("[data-import-status]");
  btn.disabled = true;
  if (status) { status.textContent = "Importing…"; status.className = "muted small"; }
  var body = new URLSearchParams({ champ: btn.getAttribute("data-import") });
  fetch("/champ-select/runes", { method: "POST", headers: { "X-Draftsmith": "import" }, body: body })
    .then(function (r) { return r.text().then(function (t) { return { ok: r.ok, text: t.trim() }; }); })
    .then(function (res) {
      if (status) { status.textContent = res.ok ? "Imported ✓" : res.text; status.className = "small " + (res.ok ? "pos" : "neg"); }
    })
    .catch(function () { if (status) { status.textContent = "Couldn't reach the dashboard"; status.className = "small neg"; } })
    .then(function () { btn.disabled = false; });
});

// In the desktop app, tell the window which theme is showing (picked in
// settings, or the system's) so its title bar matches. Browsers don't
// have the hook and skip this.
(function () {
  if (typeof window.draftsmithTheme !== "function") return;
  var mq = matchMedia("(prefers-color-scheme: dark)");
  function report() {
    var t = document.documentElement.getAttribute("data-theme");
    window.draftsmithTheme(t ? t === "dark" : mq.matches);
  }
  report();
  mq.addEventListener("change", report);
})();

// New games: the stats pages (overview, matches, champions) reload when
// a sync brings new games or standings. When a game you just played is
// archived, the in-game page shows its summary by itself, the champ
// select page goes there unless a new draft or game is already on, and
// other pages offer it in a toast. Times are the server's, on this same PC.
//
// The same poll lights the Live tab during a draft or game, and when a
// champ select starts, any other page moves to it (the Live pages follow
// their own stream).
(function () {
  var loaded = Date.now();
  var live = location.pathname === "/champ-select" || location.pathname === "/in-game";
  var dot = document.querySelector(".live-dot");
  var lastPhase = null;
  var stats = /^\/(matches|champions(\/[^\/]+)?)?$/.test(location.pathname);
  var KEY = "ds-postgame"; // a summary to offer once the reload is done
  var seen = "", waiting = false;

  function summaryURL(id) { return "/matches/" + encodeURIComponent(id); }
  function toast(id) {
    var url = summaryURL(id);
    if (location.pathname === url || location.pathname === "/in-game") return;
    var old = document.querySelector(".toast");
    if (old) old.remove();
    var t = document.createElement("div");
    t.className = "toast";
    t.setAttribute("role", "status");
    t.innerHTML = '<strong>Your game is in.</strong> <a href="' + url + '">See the summary</a> <button type="button" aria-label="Dismiss">×</button>';
    t.querySelector("button").onclick = function () { t.remove(); };
    document.body.appendChild(t);
  }
  // Don't reload under someone typing in a filter; do it when they leave it.
  function typing() {
    var a = document.activeElement;
    return !document.hidden && a && /^(INPUT|SELECT|TEXTAREA)$/.test(a.tagName);
  }
  document.addEventListener("focusout", function () {
    setTimeout(function () { if (waiting && !typing()) location.reload(); }, 0);
  });

  try {
    var pending = sessionStorage.getItem(KEY);
    if (pending) { sessionStorage.removeItem(KEY); seen = pending; toast(pending); }
  } catch (e) {}

  function check() {
    fetch("/updates", { cache: "no-store" }).then(function (r) { return r.json(); }).then(function (u) {
      if (dot) {
        dot.hidden = !u.phase;
        dot.parentElement.title = u.phase === "select" ? "Champ select is on" : u.phase === "game" ? "In game" : "Champ select and in game";
      }
      var started = u.phase === "select" && lastPhase !== null && lastPhase !== "select";
      lastPhase = u.phase || "";
      if (started && !live && !typing()) { location.href = "/champ-select"; return; }
      var p = u.post || {};
      var fresh = p.id && p.id !== seen && p.ms >= loaded;
      if (fresh) seen = p.id;
      if (fresh && location.pathname === "/champ-select" && !u.busy) { location.href = "/in-game"; return; }
      if (stats && u.data >= loaded) {
        if (!typing()) {
          if (fresh) { try { sessionStorage.setItem(KEY, p.id); } catch (e) {} }
          location.reload();
          return;
        }
        waiting = true;
      }
      if (fresh) toast(p.id);
    }).catch(function () {});
  }
  check();
  setInterval(check, 4000);
})();
