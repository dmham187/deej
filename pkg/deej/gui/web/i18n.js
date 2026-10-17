/* Minimal translation support for the settings page (ADR-0009, section 8).
 *
 * All texts live in locales/<code>.json as flat "key": "text" pairs with {name} placeholders.
 * locales/languages.json lists the available languages. English is always loaded and is the fallback
 * for every key a language lacks. To add a language: add locales/<code>.json and an entry in languages.json.
 */
(function () {
  'use strict';

  var DEFAULT_LANGUAGE = 'en';

  var messages = {};
  var fallback = {};
  var current = DEFAULT_LANGUAGE;

  function fetchJSON(url) {
    return fetch(url, { cache: 'no-store' }).then(function (resp) {
      if (!resp.ok) {
        throw new Error(url + ': ' + resp.status);
      }
      return resp.json();
    });
  }

  // picks the best language from the browser's preferences: full code first (pt-br), then the base (pt)
  function pickLanguage(preferred, available) {
    var codes = available.map(function (l) { return l.code.toLowerCase(); });

    for (var i = 0; i < preferred.length; i++) {
      var wanted = String(preferred[i]).toLowerCase();

      if (codes.indexOf(wanted) !== -1) {
        return available[codes.indexOf(wanted)].code;
      }

      var base = wanted.split('-')[0];

      for (var j = 0; j < codes.length; j++) {
        if (codes[j] === base || codes[j].split('-')[0] === base) {
          return available[j].code;
        }
      }
    }

    return DEFAULT_LANGUAGE;
  }

  function load() {
    return fetchJSON('locales/en.json').then(function (en) {
      fallback = en;
      messages = en;

      return fetchJSON('locales/languages.json').catch(function () { return { languages: [] }; });
    }).then(function (list) {
      var preferred = (navigator.languages && navigator.languages.length) ? navigator.languages : [navigator.language || DEFAULT_LANGUAGE];
      var code = pickLanguage(preferred, list.languages || []);

      if (code === DEFAULT_LANGUAGE) {
        return DEFAULT_LANGUAGE;
      }

      return fetchJSON('locales/' + code + '.json').then(function (data) {
        messages = data;
        return code;
      }).catch(function () {
        // a missing or broken translation must never break the page
        return DEFAULT_LANGUAGE;
      });
    }).then(function (code) {
      current = code;
      document.documentElement.lang = code;
    });
  }

  function has(key) {
    return Object.prototype.hasOwnProperty.call(messages, key) || Object.prototype.hasOwnProperty.call(fallback, key);
  }

  function t(key, params) {
    var text = Object.prototype.hasOwnProperty.call(messages, key) ? messages[key] :
      (Object.prototype.hasOwnProperty.call(fallback, key) ? fallback[key] : key);

    if (params) {
      text = text.replace(/\{(\w+)\}/g, function (match, name) {
        return Object.prototype.hasOwnProperty.call(params, name) ? String(params[name]) : match;
      });
    }

    return text;
  }

  // fills in every element that carries data-i18n (text), data-i18n-title, data-i18n-aria-label or
  // data-i18n-placeholder
  function apply(root) {
    var scope = root || document;

    scope.querySelectorAll('[data-i18n]').forEach(function (node) {
      node.textContent = t(node.getAttribute('data-i18n'));
    });

    ['title', 'aria-label', 'placeholder'].forEach(function (attr) {
      scope.querySelectorAll('[data-i18n-' + attr + ']').forEach(function (node) {
        node.setAttribute(attr, t(node.getAttribute('data-i18n-' + attr)));
      });
    });
  }

  window.i18n = {
    load: load,
    t: t,
    has: has,
    apply: apply,
    pickLanguage: pickLanguage,
    language: function () { return current; }
  };
})();
