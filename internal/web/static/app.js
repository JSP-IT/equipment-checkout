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

  // On narrow screens a button opens the menu, and Escape closes it.
  var menuButton = document.querySelector(".menu-button");
  if (menuButton) {
    menuButton.addEventListener("click", function () {
      menuButton.setAttribute("aria-expanded", String(menuButton.getAttribute("aria-expanded") !== "true"));
    });
    menuButton.parentNode.addEventListener("keydown", function (event) {
      if (event.key === "Escape" && menuButton.getAttribute("aria-expanded") === "true") {
        menuButton.setAttribute("aria-expanded", "false");
        menuButton.focus();
      }
    });
  }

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

  // The suite bar of JSP-IT Business Suite: the bell with the number of unread notifications and the
  // administrators' messages. The register's server asks the dashboard; on any error nothing is shown.
  var suiteBar = {
    item: null,
    banners: null,
    shown: -1,
    dismissed: {},
    key: ""
  };

  function csrfToken() {
    var meta = document.querySelector('meta[name="csrf-token"]');
    return meta ? meta.getAttribute("content") : "";
  }

  function webAddress(link) {
    return typeof link === "string" && /^https?:\/\//i.test(link);
  }

  function hideSuiteBar() {
    suiteBar.item.hidden = true;
    suiteBar.banners.hidden = true;
    suiteBar.banners.textContent = "";
    suiteBar.key = "";
  }

  function showBell(bar) {
    var link = document.getElementById("suite-bell");
    var badge = link.querySelector(".suite-badge");
    var unread = typeof bar.unread === "number" && bar.unread > 0 ? Math.floor(bar.unread) : 0;
    if (webAddress(bar.panelUrl)) {
      link.href = bar.panelUrl;
    }
    if (unread > 0) {
      badge.querySelector(".suite-badge-count").textContent = unread > 99 ? "99+" : String(unread);
      badge.querySelector(".suite-badge-text").textContent = String(bar.unreadText || unread);
      badge.hidden = false;
    } else {
      badge.hidden = true;
    }
    // Tell a screen reader only when the number grows while the page is open.
    if (suiteBar.shown >= 0 && unread > suiteBar.shown) {
      document.getElementById("suite-bell-live").textContent = String(bar.unreadText || unread);
    }
    suiteBar.shown = unread;
    suiteBar.item.hidden = false;
  }

  function dismissMessage(id, banner) {
    suiteBar.dismissed[id] = true;
    banner.remove();
    if (!suiteBar.banners.querySelector(".suite-banner")) {
      suiteBar.banners.hidden = true;
    }
    var main = document.getElementById("main");
    if (main) {
      main.setAttribute("tabindex", "-1");
      main.focus();
    }
    fetch("/suite-bar/messages/" + encodeURIComponent(id) + "/dismiss", {
      method: "POST",
      credentials: "same-origin",
      headers: { "X-CSRF-Token": csrfToken() }
    }).catch(function () {});
  }

  function showBanners(messages) {
    var box = suiteBar.banners;
    var list = (Array.isArray(messages) ? messages : []).filter(function (m) {
      return m && typeof m.id === "number" && typeof m.text === "string" && !suiteBar.dismissed[m.id];
    });
    // Draw again only when the messages change, so that focus stays where it is.
    var key = JSON.stringify(list);
    if (key === suiteBar.key) {
      return;
    }
    suiteBar.key = key;
    box.textContent = "";
    list.forEach(function (m) {
      var warning = m.severity === "warning";
      var banner = document.createElement("div");
      banner.className = "suite-banner flash " + (warning ? "flash-warning" : "flash-info");
      var text = document.createElement("p");
      var label = document.createElement("strong");
      label.textContent = box.getAttribute(warning ? "data-warning" : "data-info") + ": ";
      text.appendChild(label);
      text.appendChild(document.createTextNode(m.text));
      if (webAddress(m.link)) {
        text.appendChild(document.createTextNode(" "));
        var more = document.createElement("a");
        more.href = m.link;
        more.textContent = box.getAttribute("data-read-more");
        text.appendChild(more);
      }
      banner.appendChild(text);
      var button = document.createElement("button");
      button.type = "button";
      button.className = "outline secondary";
      button.textContent = box.getAttribute("data-dismiss");
      button.addEventListener("click", function () {
        dismissMessage(m.id, banner);
      });
      banner.appendChild(button);
      box.appendChild(banner);
    });
    box.hidden = list.length === 0;
  }

  // The page follows the language chosen in the suite. The server has saved it already, so this page is loaded again to
  // be in it, unless the person has begun to do something here: then the next page is in the new language.
  var touched = false;
  ["input", "change", "submit"].forEach(function (type) {
    document.addEventListener(type, function () { touched = true; }, true);
  });
  window.addEventListener("beforeunload", function () { touched = true; });

  // Fields filled in before this script ran, or by the browser.
  function hasEdits() {
    return Array.prototype.some.call(document.querySelectorAll("input, textarea, select"), function (field) {
      if (field.type === "checkbox" || field.type === "radio") {
        return field.checked !== field.defaultChecked;
      }
      if (field.tagName === "SELECT") {
        var preset = Array.prototype.some.call(field.options, function (option) { return option.defaultSelected; });
        return Array.prototype.some.call(field.options, function (option, i) {
          return option.selected !== (preset || field.multiple ? option.defaultSelected : i === 0);
        });
      }
      return field.type !== "hidden" && field.value !== field.defaultValue;
    });
  }

  function followLanguage(language) {
    if (language !== "fi" && language !== "en") {
      return;
    }
    try {
      if (language === document.documentElement.lang) {
        sessionStorage.removeItem("suite-language");
        return;
      }
      // Once for each page, so that it can never go round.
      var page = location.pathname + location.search;
      if (!suiteBar.banners.hasAttribute("data-reload") || touched || hasEdits() ||
          sessionStorage.getItem("suite-language") === page) {
        return;
      }
      sessionStorage.setItem("suite-language", page);
    } catch (e) {
      return;
    }
    location.reload();
  }

  function loadSuiteBar(first) {
    var controller = window.AbortController ? new AbortController() : null;
    var timer = controller ? setTimeout(function () { controller.abort(); }, 3000) : null;
    fetch("/suite-bar", {
      credentials: "same-origin",
      headers: { Accept: "application/json" },
      signal: controller ? controller.signal : undefined
    }).then(function (response) {
      if (response.status !== 200) {
        throw new Error("no suite bar");
      }
      return response.json();
    }).then(function (bar) {
      if (!bar || typeof bar !== "object") {
        throw new Error("no suite bar");
      }
      showBell(bar);
      showBanners(bar.messages);
      if (first) {
        followLanguage(bar.language);
      }
    }).catch(function () {
      hideSuiteBar();
    }).then(function () {
      if (timer) {
        clearTimeout(timer);
      }
    });
  }

  document.addEventListener("DOMContentLoaded", function () {
    suiteBar.item = document.getElementById("suite-bell-item");
    suiteBar.banners = document.getElementById("suite-banners");
    if (!suiteBar.item || !suiteBar.banners || !window.fetch) {
      return;
    }
    loadSuiteBar(true);
    // Every five minutes while the page is open and visible.
    setInterval(function () {
      if (!document.hidden) {
        loadSuiteBar(false);
      }
    }, 5 * 60 * 1000);
  });
})();
