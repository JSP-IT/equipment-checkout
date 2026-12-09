// Small progressive enhancements. Every page also works without JavaScript.
(function () {
  "use strict";

  // htmx requests carry the CSRF token in a header.
  document.addEventListener("htmx:configRequest", function (event) {
    var meta = document.querySelector('meta[name="csrf-token"]');
    if (meta) {
      event.detail.headers["X-CSRF-Token"] = meta.getAttribute("content");
    }
  });

  // Forms with data-confirm ask before they are sent (delete, anonymise, revoke).
  document.addEventListener("submit", function (event) {
    var form = event.target;
    var message = form.getAttribute && form.getAttribute("data-confirm");
    if (message && !window.confirm(message)) {
      event.preventDefault();
    }
  }, true);

  document.addEventListener("click", function (event) {
    var target = event.target.closest && event.target.closest("[data-print],[data-copy]");
    if (!target) {
      return;
    }
    // Buttons with data-print print the page (the label sheet).
    if (target.hasAttribute("data-print")) {
      window.print();
      return;
    }
    // Buttons with data-copy copy the text of the element they name (a new secret or token).
    var source = document.getElementById(target.getAttribute("data-copy"));
    if (source && navigator.clipboard) {
      navigator.clipboard.writeText(source.textContent.trim()).then(function () {
        target.textContent = target.getAttribute("data-copied") || target.textContent;
      });
    }
  });

  // The borrower search above the checkout form narrows the list of borrowers.
  document.addEventListener("input", function (event) {
    var input = event.target;
    if (!input.matches || !input.matches("input[data-filter-select]")) {
      return;
    }
    var select = document.getElementById(input.getAttribute("data-filter-select"));
    if (!select) {
      return;
    }
    var words = input.value.toLowerCase().split(/\s+/).filter(Boolean);
    var first = null;
    Array.prototype.forEach.call(select.options, function (option) {
      if (!option.value) {
        return;
      }
      var text = option.textContent.toLowerCase();
      var match = words.every(function (w) { return text.indexOf(w) >= 0; });
      option.hidden = !match;
      option.disabled = !match;
      if (match && !first) {
        first = option;
      }
    });
    if (select.selectedOptions.length && select.selectedOptions[0].hidden) {
      select.value = "";
    }
    if (first && words.length && !select.value) {
      select.value = first.value;
    }
  });
})();
