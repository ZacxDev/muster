package ui

import (
	"strconv"

	"github.com/ZacxDev/muster/internal/searchrank"
)

// rankJS is the browser's copy of internal/searchrank — window.musterFold and
// window.musterRank — spelled ONCE and embedded in every document that ranks:
// the app shell (appScript: the pickers) and the mirrored
// Rendered view's `/` and `:` menu (composerMenuScript). The Rendered view
// carries appScript too (overlayNavScript, for its side nav), so it holds two
// byte-identical copies; the menu embeds its own anyway, so it never depends
// on another script having run (TestBothDocumentsRankWithOneFunction).
//
// 🔴 ONE SOURCE, BECAUSE TWO COPIES DRIFT. e2e/tests/pickers.spec.ts holds this
// function to internal/searchrank/testdata/cases.json on the app shell, and
// e2e/tests/composer-menu.spec.ts holds it to the same table on the mirrored
// view — two documents, one string.
//
// It assigns the two globals (idempotently) and declares only its own helpers
// (RANK_MARK, RANK_WORD, rankFolded, rankBytes), so it can sit inside any IIFE
// that does not use those names. A var, not a const: it splices searchrank's
// MaxQueryWords and MaxQueryBytes, so the browser's cap is the Go one.
var rankJS = `  // window.musterRank is EVERY search picker's rank — 0 the label starts with
  // the query, 1 a word in it does, 2 it is anywhere in it, 3 its letters are
  // in it in order (or each of its words is), -1 no match — the browser's copy
  // of internal/searchrank.
  // ONE table holds both copies to the same answers: internal/searchrank/
  // testdata/cases.json, read by the Go test and run through this function by
  // e2e/tests/pickers.spec.ts. Tier 3 is the letters-in-order match these
  // pickers always had, kept LAST (searchrank's doc says why it stays).
  // window.musterFold is searchrank.Fold, step for step: NFKD, combining marks
  // and U+FEFF dropped, lower case, final sigma as sigma, white space trimmed
  // (U+0085 included, as Go's unicode.IsSpace does). Code points, never UTF-16
  // units: a letter outside the BMP is one letter here as it is in Go.
  var RANK_MARK = (function () { try { return new RegExp('\\p{M}', 'gu'); } catch (e) { return /[\u0300-\u036f]/g; } })();
  var RANK_WORD = (function () { try { return new RegExp('^[\\p{L}\\p{N}]$', 'u'); } catch (e) { return /^[a-z0-9\u00c0-\uffff]$/i; } })();
  window.musterFold = function (s) {
    s = String(s == null ? '' : s);
    if (s.normalize) s = s.normalize('NFKD');
    return s.replace(RANK_MARK, '').replace(/\uFEFF/g, '').toLowerCase().replace(/\u03c2/g, '\u03c3')
      .replace(/^[\s\u0085]+|[\s\u0085]+$/g, '');
  };
  // rankFolded is tiers 0-3 of folded query q (non-empty) in folded label l,
  // both arrays of code points, by the whole query; -1 when none matches
  // (searchrank tierFolded).
  function rankFolded(l, q) {
    function at(i) {
      if (i + q.length > l.length) return false;
      for (var j = 0; j < q.length; j++) if (l[i + j] !== q[j]) return false;
      return true;
    }
    if (at(0)) return 0;
    var found = false;
    for (var i = 1; i + q.length <= l.length; i++) {
      if (at(i)) {
        found = true;
        if (!RANK_WORD.test(l[i - 1])) return 1;
      }
    }
    if (found) return 2;
    var k = 0;
    for (var m = 0; m < l.length; m++) if (k < q.length && l[m] === q[k]) k++;
    return k === q.length ? 3 : -1;
  }
  // rankBytes is the UTF-8 length of code points cs, as Go's len(string).
  function rankBytes(cs) {
    var n = 0;
    for (var i = 0; i < cs.length; i++) {
      var c = cs[i].codePointAt(0);
      n += c < 0x80 ? 1 : c < 0x800 ? 2 : c < 0x10000 ? 3 : 4;
    }
    return n;
  }
  window.musterRank = function (label, query) {
    var q = Array.from(window.musterFold(query));
    if (!q.length) return 0;
    var l = Array.from(window.musterFold(label));
    var t = rankFolded(l, q);
    if (t >= 0) return t;
    // Several words (split on white space, U+0085 included as Go's
    // strings.Fields does): tier 3 when EACH matches the label on its own, in
    // any order — at most ` + strconv.Itoa(searchrank.MaxQueryWords) + ` words and ` + strconv.Itoa(searchrank.MaxQueryBytes) + ` bytes
    // (searchrank wordsTier, MaxQueryWords and MaxQueryBytes, spliced here).
    // Each side is folded once.
    if (rankBytes(q) > ` + strconv.Itoa(searchrank.MaxQueryBytes) + `) return -1;
    var words = q.join('').split(/[\s\u0085]+/).filter(function (w) { return w; });
    if (words.length < 2 || words.length > ` + strconv.Itoa(searchrank.MaxQueryWords) + `) return -1;
    for (var w = 0; w < words.length; w++) if (rankFolded(l, Array.from(words[w])) < 0) return -1;
    return 3;
  };
`
