(function () {
  try {
    var t = localStorage.getItem("lever:theme");
    var d =
      t === "dark" ||
      (t !== "light" && matchMedia("(prefers-color-scheme: dark)").matches);
    if (d) document.documentElement.classList.add("dark");
    document.documentElement.style.colorScheme = d ? "dark" : "light";
  } catch (_) {}
})();
