package ui

import (
	"html"
	"strconv"
	"strings"

	g "maragu.dev/gomponents"

	"github.com/ZacxDev/muster/web"
)

// A PDF ATTACHMENT, DRAWN ON THE DEVICE (docs/attention.md "Attachments and
// context"). An ask's or a task's PDF is a viewer item (image_viewer.go): its
// first page is its thumbnail, and a tap opens every page in the shared
// viewer — swipe, arrows, zoom, a page counter, Back closes it. The Android
// app's WebView cannot show a PDF, and a link it hands to a separate tab has
// no session; this keeps the file inside the page.
//
// 🔴 THE SERVER NEVER PARSES A PDF. The browser fetches the bytes from muster's
// own authorised route (same origin, the session's cookies) as an ArrayBuffer
// and pdf.js — Mozilla's library, vendored at web/static/vendor/pdfjs/ with its
// licence, version pinned by TestTheVendoredPDFLibraryIsPinned — parses them in
// a same-origin worker and paints a <canvas>. Configured with no scripting (no
// enableScripting, no annotation or form layer, so no link in the file is
// live), XFA off, no WebAssembly, and isEvalSupported off; this version has no
// eval path at all, which the pin test checks in the bytes. The file is never
// put in an <iframe>, <object> or <embed>.
//
// 🔴 A SCANNED PAGE NEEDS THE JAVASCRIPT DECODERS. With WebAssembly off, pdf.js
// decodes CCITT fax, JBIG2 and JPEG 2000 images (what a scanner writes) only
// through its two "nowasm" fallbacks, imported by the worker from wasmUrl;
// without them such a page draws blank. They are vendored beside the library
// (web/static/vendor/pdfjs/wasm/, pinned by the same test).
//
// 🔴 A HOSTILE FILE IS BOUNDED: an image over pdfMaxImagePixels is not decoded
// (maxImageSize) and a large one is downscaled in the worker
// (canvasMaxAreaInBytes); one canvas is at most MAX_PX; the viewer draws at
// most pdfMaxPages slides whatever page count the file claims.
//
// ⚠ THE CSP IS UNCHANGED. The worker is a same-origin static file, which
// script-src 'self' already admits (worker-src falls back to it); the bytes
// are a fetch, which connect-src 'self' admits; a canvas needs nothing.
//
// ONLY A DOCUMENT THAT SHOWS A PDF LOADS THE LIBRARY. This small script rides
// beside the viewer on every shell document (appScripts); it imports pdf.js
// (about 1.9 MB with its worker, cached immutable) the first time a PDF
// scrolls into view or is opened, and a page with no PDF never does. The bytes
// of the last two files it read are kept for the page's life, so opening a
// PDF whose thumbnail was just drawn does not fetch it again.
//
// THE THUMBNAIL is page 1, rendered lazily (an IntersectionObserver, one at a
// time) at the device's pixel ratio, with the page count replacing the size.
// While it loads, or if it cannot, the item is the chip it always was; the tap
// still opens the viewer, which says when it cannot show the file and keeps
// its Download.

// PDFAttr marks a viewer item (ImageViewerAttr) that is a PDF.
const PDFAttr = "data-image-viewer-pdf"

// pdfIcon is the chip's page glyph, hidden once page 1 has drawn.
var pdfIcon = strings.Replace(askFileIcon, "<svg ", "<svg data-pdf-icon ", 1)

// PDFItemHTML is a PDF as a viewer item: a link to url (the authorised route,
// for a long press; the viewer takes the tap) drawn as a chip of class with
// its name and size, which the script turns into page 1 and a page count.
// attrs are the surface's own attributes. Every value is escaped.
func PDFItemHTML(url, name, size, class, attrs string) string {
	esc := html.EscapeString
	if attrs != "" {
		attrs = " " + attrs
	}
	return `<a` + attrs + ` href="` + esc(url) + `" hx-boost="false" class="` + class + `" title="` + esc(name+" ("+size+")") +
		`" ` + ImageViewerAttr + ` ` + PDFAttr + ` ` + ImageViewerCaptionAttr + `="` + esc(name) + `">` +
		`<span data-pdf-thumb hidden></span>` + pdfIcon + `<span class="min-w-0 truncate">` + esc(name) +
		`</span><span class="shrink-0 tabular-nums text-fg2" data-pdf-pages>` + esc(size) + `</span></a>`
}

// pdfViewerScript is the tag for pdfViewerScriptSrc (appScripts).
func pdfViewerScript() g.Node { return staticScript(pdfViewerScriptSrc) }

// pdfMaxImagePixels is the largest image (width × height) pdf.js decodes;
// pdfCanvasMaxBytes the largest it draws without downscaling in the worker.
const (
	pdfMaxImagePixels = 4096 * 4096
	pdfCanvasMaxBytes = 4096 * 4096 * 4
)

// pdfWasmDir is where the worker imports its JavaScript image decoders from
// (pdf.js's wasmUrl; a directory, so it carries no ?v=).
const pdfWasmDir = "/static/vendor/pdfjs/wasm/"

// pdfViewerScriptSrc is window.__musterPDF: open(url) a document's pages for
// the viewer, and the thumbnails.
var pdfViewerScriptSrc = staticJS("pdf-viewer", `
(function () {
  'use strict';
  var P = window.__musterPDF;
  if (!P) {
    var LIB = '`+web.Asset("/static/vendor/pdfjs/pdf.min.mjs")+`', WORKER = '`+web.Asset("/static/vendor/pdfjs/pdf.worker.min.mjs")+`';
    var ITEM = '[`+PDFAttr+`]';
    // MAX_PX caps one canvas (~24 MB of pixels): the viewer keeps at most three.
    var MAX_PX = 6e6;
    var lib = null, worker = null;
    function load() {
      if (!lib) {
        lib = import(LIB).then(function (m) {
          m.GlobalWorkerOptions.workerSrc = WORKER;
          worker = new m.PDFWorker();
          return m;
        });
        lib.catch(function () { lib = null; });
      }
      return lib;
    }
    // bytes is url's bytes, fetched once: the last two files read are kept.
    var bufs = [];
    function bytes(url) {
      for (var i = 0; i < bufs.length; i++) if (bufs[i].url === url) return bufs[i].p;
      var b = { url: url, p: fetch(url, { credentials: 'same-origin' }).then(function (r) {
        if (!r.ok) throw new Error('HTTP ' + r.status);
        return r.arrayBuffer();
      }) };
      b.p.catch(function () { bufs = bufs.filter(function (x) { return x !== b; }); });
      bufs.push(b); if (bufs.length > 2) bufs.shift();
      return b.p;
    }
    // open is url's pages: { n, render(i, canvas, w, h) → { promise, cancel }, close() }.
    function open(url) {
      return Promise.all([load(), bytes(url)]).then(function (v) {
        // isEvalSupported: this version has no eval path; kept so an older
        // copy dropped in here could not turn one on. The bytes are a copy:
        // the worker takes the array it is given.
        var t = v[0].getDocument({
          data: new Uint8Array(v[1].slice(0)), worker: worker,
          isEvalSupported: false, enableXfa: false, useWasm: false, wasmUrl: '`+pdfWasmDir+`',
          maxImageSize: `+strconv.Itoa(pdfMaxImagePixels)+`, canvasMaxAreaInBytes: `+strconv.Itoa(pdfCanvasMaxBytes)+`
        });
        return t.promise.then(function (d) {
          return {
            n: d.numPages,
            render: function (i, canvas, w, h) {
              var stop = false, task = null;
              var p = d.getPage(i).then(function (page) {
                if (stop) throw new Error('cancelled');
                var one = page.getViewport({ scale: 1 });
                var s = Math.min(w / one.width, h / one.height) * Math.min(window.devicePixelRatio || 1, 3);
                var area = one.width * one.height * s * s;
                if (area > MAX_PX) s *= Math.sqrt(MAX_PX / area);
                var vp = page.getViewport({ scale: s });
                canvas.width = Math.max(1, Math.floor(vp.width)); canvas.height = Math.max(1, Math.floor(vp.height));
                task = page.render({ canvas: canvas, viewport: vp });
                return task.promise;
              });
              return { promise: p, cancel: function () { stop = true; if (task) task.cancel(); } };
            },
            // The loading task owns the document; the shared worker stays.
            close: function () { t.destroy(); }
          };
        });
      });
    }

    // --- thumbnails -----------------------------------------------------------
    var drawn = {}, queue = Promise.resolve();
    function paint(el, n, src) {
      var box = el.querySelector('[data-pdf-thumb]');
      if (!box) return;
      var c = document.createElement('canvas');
      c.width = src.width; c.height = src.height;
      c.getContext('2d').drawImage(src, 0, 0);
      c.style.cssText = 'display:block;height:64px;width:auto;max-width:96px;margin:6px 0;border-radius:4px';
      c.setAttribute('data-pdf-thumb-canvas', '');
      box.textContent = ''; box.appendChild(c); box.hidden = false;
      var ic = el.querySelector('[data-pdf-icon]'); if (ic) ic.style.display = 'none';
      var pg = el.querySelector('[data-pdf-pages]'); if (pg) pg.textContent = n === 1 ? '1 page' : n + ' pages';
      el.setAttribute('data-pdf-thumb-ready', String(n));
    }
    function thumb(el) {
      var url = el.getAttribute('href');
      if (!url || !el.isConnected) return Promise.resolve();
      if (drawn[url]) { paint(el, drawn[url].n, drawn[url].c); return Promise.resolve(); }
      return open(url).then(function (h) {
        var c = document.createElement('canvas');
        return h.render(1, c, 96, 64).promise.then(function () {
          drawn[url] = { n: h.n, c: c };
          paint(el, h.n, c);
        }).finally(h.close);
      }).catch(function () { el.setAttribute('data-pdf-thumb-failed', ''); });
    }
    var io = 'IntersectionObserver' in window ? new IntersectionObserver(function (es) {
      es.forEach(function (e) {
        if (!e.isIntersecting) return;
        io.unobserve(e.target);
        queue = queue.then(function () { return thumb(e.target); });
      });
    }, { rootMargin: '200px' }) : null;
    // scan wires every item not wired yet: a morph that redraws an item drops
    // the mark, and the next scan paints it again from drawn.
    function scan() {
      if (!io) return;
      var l = document.querySelectorAll(ITEM + ':not([data-pdf-thumb-wired])');
      for (var i = 0; i < l.length; i++) { l[i].setAttribute('data-pdf-thumb-wired', ''); io.observe(l[i]); }
    }
    document.addEventListener('htmx:afterSettle', scan);
    P = window.__musterPDF = { open: open, scan: scan };
  }
  if (document.readyState === 'loading') document.addEventListener('DOMContentLoaded', P.scan); else P.scan();
})();
`)
