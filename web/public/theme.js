// Applied before first paint so the page never flashes the wrong theme. Kept
// as a file (not inline) because the panel's CSP forbids inline scripts.
(function () {
  try {
    var pref = localStorage.getItem("resberry-theme") || "system";
    var dark = pref === "dark" || (pref === "system" && window.matchMedia("(prefers-color-scheme: dark)").matches);
    document.documentElement.classList.toggle("dark", dark);
  } catch (e) {}
})();
