/* muster UI kit v1 — docs/ui-kit.md#kitjs. Additive only: a member here is a
   promise to every plugin that calls it. */
(function () {
  'use strict';
  if (window.MusterKit) { return; }

  var VERSION = '1.3.0';

  function onReady(fn) {
    if (document.readyState === 'loading') {
      document.addEventListener('DOMContentLoaded', fn, { once: true });
    } else {
      fn();
    }
  }

  // --- the icon sprite ----------------------------------------------------
  // A browser will not draw <use href> from another origin, so the sprite
  // travels INSIDE this script (internal/uikit fills SPRITE from icons.go when
  // it serves kit.js) and is put in the page once. No request, no CORS: any
  // page that can load this script draws the icons.
  var SPRITE = __MU_SPRITE__;
  var ready = new Promise(function (resolve) {
    onReady(function () {
      if (!document.querySelector('svg[data-mu-sprite]')) {
        var svg = new DOMParser().parseFromString(SPRITE, 'image/svg+xml').documentElement;
        if (svg && svg.nodeName.toLowerCase() === 'svg') {
          var node = document.importNode(svg, true);
          node.setAttribute('data-mu-sprite', '');
          document.body.insertBefore(node, document.body.firstChild);
        }
      }
      resolve();
    });
  });

  var SVGNS = 'http://www.w3.org/2000/svg';
  function icon(name) {
    var svg = document.createElementNS(SVGNS, 'svg');
    svg.setAttribute('class', 'mu-icon');
    svg.setAttribute('aria-hidden', 'true');
    svg.setAttribute('focusable', 'false');
    var use = document.createElementNS(SVGNS, 'use');
    use.setAttribute('href', '#mu-' + name);
    svg.appendChild(use);
    return svg;
  }

  // --- tooltips -----------------------------------------------------------
  var TIP_SELECTOR = '.mu-icon-btn, [data-mu-tooltip]';
  var tipEl = null;
  var tipFor = null;

  function tipText(el) {
    if (el._muTip != null) { return el._muTip; }
    return el.getAttribute('data-mu-tooltip') || el.getAttribute('aria-label') || '';
  }

  function hideTip() {
    if (tipEl) { tipEl.remove(); }
    if (tipFor) { tipFor.removeAttribute('aria-describedby'); }
    tipEl = null;
    tipFor = null;
  }

  function showTip(el) {
    var text = tipText(el);
    if (!text) { return; }
    hideTip();
    tipEl = document.createElement('div');
    tipEl.className = 'mu-tooltip';
    tipEl.id = 'mu-tooltip';
    tipEl.setAttribute('role', 'tooltip');
    tipEl.textContent = text;
    document.body.appendChild(tipEl);
    tipFor = el;
    // A description, not the name: an aria-label stays the accessible name.
    if (el._muTip != null || el.hasAttribute('data-mu-tooltip')) { el.setAttribute('aria-describedby', 'mu-tooltip'); }
    var r = el.getBoundingClientRect();
    var t = tipEl.getBoundingClientRect();
    var top = r.top - t.height - 8;
    if (top < 4) { top = r.bottom + 8; }
    var left = Math.max(4, Math.min(window.innerWidth - t.width - 4, r.left + r.width / 2 - t.width / 2));
    tipEl.style.top = top + 'px';
    tipEl.style.left = left + 'px';
  }

  function tipTarget(node) {
    if (!node || !node.closest) { return null; }
    var el = node.closest(TIP_SELECTOR + ', [data-mu-tip-bound]');
    return el && !el.hasAttribute('data-mu-tip-off') ? el : null;
  }

  function tooltip(el, text) {
    if (text != null) { el._muTip = String(text); }
    el.setAttribute('data-mu-tip-bound', '');
    el.removeAttribute('data-mu-tip-off');
    return function () {
      if (tipFor === el) { hideTip(); }
      delete el._muTip;
      el.removeAttribute('data-mu-tip-bound');
      el.setAttribute('data-mu-tip-off', '');
    };
  }

  document.addEventListener('pointerover', function (e) { var el = tipTarget(e.target); if (el && el !== tipFor) { showTip(el); } });
  document.addEventListener('pointerout', function (e) { if (tipFor && !tipFor.contains(e.relatedTarget)) { hideTip(); } });
  document.addEventListener('focusin', function (e) { var el = tipTarget(e.target); if (el && el.matches(':focus-visible')) { showTip(el); } });
  document.addEventListener('focusout', function () { hideTip(); });
  document.addEventListener('keydown', function (e) { if (e.key === 'Escape') { hideTip(); } });

  // --- toggles ------------------------------------------------------------
  function toggle(el, pressed) {
    var next = pressed == null ? el.getAttribute('aria-pressed') !== 'true' : !!pressed;
    el.setAttribute('aria-pressed', next ? 'true' : 'false');
    el.dispatchEvent(new CustomEvent('mu-toggle', { bubbles: true, detail: { pressed: next } }));
    return next;
  }

  // --- focus trap ---------------------------------------------------------
  var FOCUSABLE = 'a[href], area[href], button:not([disabled]), input:not([disabled]):not([type="hidden"]), select:not([disabled]), textarea:not([disabled]), [tabindex]:not([tabindex="-1"]), [contenteditable="true"]';

  function focusables(container) {
    return Array.prototype.filter.call(container.querySelectorAll(FOCUSABLE), function (n) {
      return !n.hidden && n.getClientRects().length > 0;
    });
  }

  function trapFocus(container) {
    var before = document.activeElement;
    function onKey(e) {
      if (e.key !== 'Tab') { return; }
      var f = focusables(container);
      if (!f.length) { e.preventDefault(); container.focus(); return; }
      var first = f[0];
      var last = f[f.length - 1];
      if (e.shiftKey && (document.activeElement === first || !container.contains(document.activeElement))) {
        e.preventDefault(); last.focus();
      } else if (!e.shiftKey && (document.activeElement === last || !container.contains(document.activeElement))) {
        e.preventDefault(); first.focus();
      }
    }
    document.addEventListener('keydown', onKey, true);
    var f = focusables(container);
    if (f.length) { f[0].focus(); } else { if (!container.hasAttribute('tabindex')) { container.setAttribute('tabindex', '-1'); } container.focus(); }
    return function release() {
      document.removeEventListener('keydown', onKey, true);
      if (before && before.focus && document.contains(before)) { before.focus(); }
    };
  }

  // --- sheets -------------------------------------------------------------
  function openSheet(el, opts) {
    if (!el || el._muOpen) { return; }
    var backdrop = document.createElement('div');
    backdrop.className = 'mu-backdrop';
    el.parentNode.insertBefore(backdrop, el);
    el.hidden = false;
    var release = trapFocus(el);
    function onKey(e) { if (e.key === 'Escape') { e.preventDefault(); closeSheet(el); } }
    backdrop.addEventListener('click', function () { closeSheet(el); });
    document.addEventListener('keydown', onKey);
    el._muOpen = { backdrop: backdrop, release: release, onKey: onKey, onClose: opts && opts.onClose };
  }

  function closeSheet(el) {
    var st = el && el._muOpen;
    if (!st) { return; }
    el._muOpen = null;
    el.hidden = true;
    st.backdrop.remove();
    document.removeEventListener('keydown', st.onKey);
    st.release();
    if (typeof st.onClose === 'function') { st.onClose(); }
  }

  // --- menus --------------------------------------------------------------
  var openMenu = null;

  function menuItems(menu) { return Array.prototype.slice.call(menu.querySelectorAll('.mu-menu__item:not([disabled])')); }

  function closeMenu(refocus) {
    if (!openMenu) { return; }
    var m = openMenu;
    openMenu = null;
    m.menu.hidden = true;
    m.trigger.setAttribute('aria-expanded', 'false');
    if (refocus) { m.trigger.focus(); }
  }

  function placeMenu(trigger, menu) {
    var r = trigger.getBoundingClientRect();
    var parent = menu.offsetParent || document.body;
    var p = parent.getBoundingClientRect();
    menu.style.top = (r.bottom - p.top + 4) + 'px';
    var left = r.left - p.left;
    menu.style.left = Math.max(0, Math.min(left, p.width - menu.offsetWidth)) + 'px';
  }

  function openMenuFor(trigger) {
    var menu = document.getElementById(trigger.getAttribute('data-mu-menu'));
    if (!menu) { return; }
    if (openMenu && openMenu.menu === menu) { closeMenu(true); return; }
    closeMenu(false);
    menu.hidden = false;
    placeMenu(trigger, menu);
    trigger.setAttribute('aria-expanded', 'true');
    openMenu = { trigger: trigger, menu: menu };
    var items = menuItems(menu);
    if (items.length) { items[0].focus(); }
  }

  document.addEventListener('keydown', function (e) {
    if (!openMenu) { return; }
    var items = menuItems(openMenu.menu);
    var i = items.indexOf(document.activeElement);
    if (e.key === 'Escape') { e.preventDefault(); closeMenu(true); }
    else if (e.key === 'ArrowDown') { e.preventDefault(); items[(i + 1) % items.length].focus(); }
    else if (e.key === 'ArrowUp') { e.preventDefault(); items[(i - 1 + items.length) % items.length].focus(); }
    else if (e.key === 'Home') { e.preventDefault(); items[0].focus(); }
    else if (e.key === 'End') { e.preventDefault(); items[items.length - 1].focus(); }
    else if (e.key === 'Tab') { closeMenu(false); }
  });

  // --- toasts -------------------------------------------------------------
  var KIND_ICON = { info: 'info', success: 'check', warning: 'warning', error: 'error' };

  function region() {
    var r = document.querySelector('.mu-toast-region');
    if (!r) {
      r = document.createElement('div');
      r.className = 'mu-toast-region';
      r.setAttribute('aria-live', 'polite');
      r.setAttribute('role', 'status');
      document.body.appendChild(r);
    }
    return r;
  }

  function toast(message, opts) {
    opts = opts || {};
    var kind = KIND_ICON[opts.kind] ? opts.kind : 'info';
    var timeout = opts.timeout != null ? opts.timeout : (kind === 'error' ? 0 : 5000);
    var el = document.createElement('div');
    el.className = 'mu-toast' + (kind === 'info' ? '' : ' mu-toast--' + kind);
    if (kind === 'error') { el.setAttribute('role', 'alert'); }
    el.appendChild(icon(KIND_ICON[kind]));
    var text = document.createElement('div');
    text.style.flex = '1 1 auto';
    text.textContent = String(message);
    el.appendChild(text);
    var timer = null;
    function dismiss() {
      if (timer) { clearTimeout(timer); timer = null; }
      el.remove();
    }
    if (opts.action && opts.action.label) {
      var a = document.createElement('button');
      a.type = 'button';
      a.className = 'mu-btn mu-btn--ghost mu-btn--sm';
      a.textContent = String(opts.action.label);
      a.addEventListener('click', function () { if (typeof opts.action.onClick === 'function') { opts.action.onClick(); } dismiss(); });
      el.appendChild(a);
    }
    var close = document.createElement('button');
    close.type = 'button';
    close.className = 'mu-btn mu-btn--ghost mu-btn--sm';
    close.setAttribute('aria-label', 'Dismiss');
    close.appendChild(icon('close'));
    close.addEventListener('click', dismiss);
    el.appendChild(close);
    region().appendChild(el);
    if (timeout > 0) { timer = setTimeout(dismiss, timeout); }
    return dismiss;
  }

  // --- wiring -------------------------------------------------------------
  function scan(root) {
    root = root || document;
    Array.prototype.forEach.call(root.querySelectorAll('.mu-icon-btn'), function (b) {
      if (!b.getAttribute('aria-label') && !b.getAttribute('aria-labelledby')) {
        b.setAttribute('data-mu-unlabelled', '');
        if (window.console) { console.warn('muster kit: a .mu-icon-btn needs an aria-label', b); }
      }
    });
    Array.prototype.forEach.call(root.querySelectorAll('[data-mu-menu]'), function (t) {
      t.setAttribute('aria-haspopup', 'menu');
      t.setAttribute('aria-controls', t.getAttribute('data-mu-menu'));
      if (!t.hasAttribute('aria-expanded')) { t.setAttribute('aria-expanded', 'false'); }
    });
    Array.prototype.forEach.call(root.querySelectorAll('[data-mu-sheet]'), function (t) {
      t.setAttribute('aria-haspopup', 'dialog');
      t.setAttribute('aria-controls', t.getAttribute('data-mu-sheet'));
    });
  }

  document.addEventListener('click', function (e) {
    var t = e.target && e.target.closest ? e.target : null;
    if (!t) { return; }
    var tog = t.closest('[data-mu-toggle]');
    if (tog && !tog.disabled && tog.getAttribute('aria-disabled') !== 'true') { toggle(tog); }
    var mt = t.closest('[data-mu-menu]');
    if (mt) { e.preventDefault(); openMenuFor(mt); return; }
    if (openMenu) {
      if (t.closest('.mu-menu__item') && openMenu.menu.contains(t)) { closeMenu(true); }
      else if (!openMenu.menu.contains(t)) { closeMenu(false); }
    }
    var st = t.closest('[data-mu-sheet]');
    if (st) { e.preventDefault(); openSheet(document.getElementById(st.getAttribute('data-mu-sheet'))); return; }
    var close = t.closest('[data-mu-close]');
    var sheet = close && close.closest('.mu-sheet');
    if (sheet) { closeSheet(sheet); }
  });

  onReady(function () { scan(document); });

  // --- the muster this script came from (1.3) ------------------------------
  // <muster-chat> frames that muster's chat, and MusterKit.pdf() loads that
  // muster's pdf.js: both need its origin, read once from this script's URL.
  // document.currentScript is null when kit.js runs as a module or from a
  // handler; the last <script src=".../ui-kit/v1/kit.js"> then names it. With
  // neither, MUSTER is '' and the chat and the PDF reader say so (they never
  // guess this page's own origin).
  var MUSTER = (function () {
    var el = document.currentScript;
    if (!el || !el.src) {
      var all = document.querySelectorAll('script[src*="/ui-kit/v1/kit.js"]');
      el = all.length ? all[all.length - 1] : null;
    }
    try { return el && el.src ? new URL(el.src, location.href).origin : ''; } catch (e) { return ''; }
  })();
  var NO_MUSTER = 'The UI kit was not loaded with a <script src> from its muster, so it cannot find its server.';

  // --- MusterKit.pdf(): the PDF reader (1.3) ---------------------------------
  // Mozilla's pdf.js, the copy muster vendors, with its worker started from
  // the fetched bytes (a worker must be same-origin, so it is built from a
  // blob). Resolves to the pdfjsLib module. The two files are the only kit
  // files muster serves with CORS (docs/ui-kit.md "Reading PDFs").
  var pdfLib = null;
  function pdf() {
    if (!MUSTER) { return Promise.reject(new Error(NO_MUSTER)); }
    if (!pdfLib) {
      pdfLib = import(MUSTER + '/ui-kit/v1/pdf.mjs').then(function (lib) {
        return fetch(MUSTER + '/ui-kit/v1/pdf.worker.mjs', { credentials: 'omit' }).then(function (r) {
          if (!r.ok) { throw new Error('pdf.js worker: HTTP ' + r.status); }
          return r.blob();
        }).then(function (b) {
          var url = URL.createObjectURL(new Blob([b], { type: 'text/javascript' }));
          lib.GlobalWorkerOptions.workerPort = new Worker(url, { type: 'module' });
          return lib;
        });
      });
      pdfLib.catch(function () { pdfLib = null; });
    }
    return pdfLib;
  }

  // --- <muster-chat>: muster's own chat, inside a preview (1.3) --------------
  // docs/ui-kit.md "<muster-chat>". The element asks its OWN origin (the
  // preview gateway) for a chat token, then frames muster's chat page and
  // talks to it by postMessage: to muster's origin only, and only messages
  // from muster's origin AND from that frame are read. The page keeps its
  // documents: it sends the chat an index (setContext), declares tools
  // (defineTool) and answers the chat's tool calls in the page.
  var CHAT_NOT_SET_UP = "Chat isn't set up on this server";
  var CHAT_NOT_PREVIEW = 'Chat works when this page is opened as a muster preview.';
  if (window.customElements && !window.customElements.get('muster-chat')) {
    var chatStyle = null;
    var MusterChat = function () { return Reflect.construct(HTMLElement, [], MusterChat); };
    MusterChat.prototype = Object.create(HTMLElement.prototype);
    MusterChat.prototype.constructor = MusterChat;
    Object.setPrototypeOf(MusterChat, HTMLElement);
    // chatState is the element's state, made on first use (setContext and
    // defineTool may come before the element is in the page).
    var chatState = function (el) {
      if (!el._mu) { el._mu = { frame: null, token: '', chat: '', context: { instructions: '', documents: [] }, tools: {}, queued: [], ready: false }; }
      return el._mu;
    };
    MusterChat.prototype.connectedCallback = function () {
      if (this._started) { return; }
      this._started = true;
      if (!chatStyle) {
        chatStyle = document.createElement('style');
        chatStyle.textContent = 'muster-chat{display:block;position:relative;min-height:20rem;overflow:hidden}' +
          'muster-chat>iframe{position:absolute;inset:0;width:100%;height:100%;border:0;background:transparent}' +
          'muster-chat>.mu-chat-note{position:absolute;inset:0;display:flex;align-items:center;justify-content:center;' +
          'padding:1rem;text-align:center;margin:0}';
        document.head.appendChild(chatStyle);
      }
      var self = this;
      var st = chatState(this);
      this._mu.note = document.createElement('p');
      this._mu.note.className = 'mu-chat-note mu-help';
      this._mu.note.setAttribute('role', 'status');
      this.appendChild(this._mu.note);
      if (!MUSTER) { this._state('unavailable', NO_MUSTER); return; }
      this._note('Opening the chat…');
      window.addEventListener('message', function (e) {
        // 🔴 Only muster, and only this element's own frame.
        if (!st.frame || e.origin !== MUSTER || e.source !== st.frame.contentWindow) { return; }
        self._onMessage(e.data);
      });
      this._token().then(function (j) {
        if (!j) { return; }
        if (j.state === 'not_set_up') { self._state('not_set_up', CHAT_NOT_SET_UP); return; }
        st.token = j.token;
        var f = document.createElement('iframe');
        f.title = self.getAttribute('label') || 'Chat';
        f.setAttribute('sandbox', 'allow-scripts allow-same-origin allow-forms allow-popups allow-popups-to-escape-sandbox');
        f.setAttribute('allow', '');
        f.setAttribute('referrerpolicy', 'no-referrer');
        f.src = MUSTER + '/embed/preview-chat?origin=' + encodeURIComponent(location.origin);
        st.frame = f;
        self.appendChild(f);
      });
    };
    MusterChat.prototype._note = function (text) {
      var n = this._mu.note;
      n.textContent = text || '';
      n.hidden = !text;
    };
    MusterChat.prototype._state = function (state, message) {
      if (state !== 'ready') { this._note(message || ''); }
      if (state === 'not_set_up' && this._mu.frame) { this._mu.frame.remove(); this._mu.frame = null; }
      this._mu.lastState = state;
      this._mu.lastMessage = message || state;
      if (state !== 'ready') {
        // An image read waiting for a chat that will not open is refused.
        var w = this._mu.imageWaits || []; this._mu.imageWaits = [];
        w.forEach(function (f) { f(message || state); });
      }
      this.dispatchEvent(new CustomEvent('muster-chat-state', { bubbles: true, detail: { state: state, message: message || '' } }));
    };
    // _token asks the preview's own origin (the gateway) for a chat token.
    MusterChat.prototype._token = function () {
      var self = this;
      return fetch('/__muster/chat-token', { method: 'POST', credentials: 'same-origin', headers: { 'Accept': 'application/json' } })
        .then(function (r) {
          var ct = r.headers.get('Content-Type') || '';
          if (ct.indexOf('application/json') !== 0) { self._state('unavailable', CHAT_NOT_PREVIEW); return null; }
          return r.json().then(function (j) {
            if (r.status === 410) { self._state('closed', 'This preview has closed, so its chat has ended.'); return null; }
            if (!r.ok) { self._state('unavailable', 'The chat is not available just now.'); return null; }
            return j;
          });
        })
        .catch(function () { self._state('unavailable', CHAT_NOT_PREVIEW); return null; });
    };
    MusterChat.prototype._post = function (m) {
      // Nothing reaches the frame before its init (which carries the latest
      // context and tools itself).
      if (!this._mu || !this._mu.frame || !this._mu.inited && m.type !== 'muster-chat:init') { return; }
      if (m.type === 'muster-chat:init') { this._mu.inited = true; }
      m.v = 1;
      this._mu.frame.contentWindow.postMessage(m, MUSTER);
    };
    MusterChat.prototype._specs = function () {
      var t = this._mu.tools, out = [];
      Object.keys(t).forEach(function (k) { out.push(t[k].spec); });
      return out;
    };
    MusterChat.prototype._onMessage = function (m) {
      var st = this._mu, self = this;
      if (!m || typeof m !== 'object' || typeof m.type !== 'string') { return; }
      switch (m.type) {
        case 'muster-chat:ready':
          this._post({ type: 'muster-chat:init', token: st.token, chat: st.chat, context: st.context, tools: this._specs() });
          break;
        case 'muster-chat:chat':
          st.chat = String(m.chat || '');
          break;
        case 'muster-chat:state':
          if (m.state === 'ready') {
            st.ready = true;
            this._note('');
            var q = st.queued; st.queued = [];
            q.forEach(function (text) { self._post({ type: 'muster-chat:ask', text: text }); });
            var iw = st.imageWaits || []; st.imageWaits = [];
            iw.forEach(function (f) { f(null); });
          }
          this._state(String(m.state), String(m.message || ''));
          break;
        case 'muster-chat:need-token':
          this._token().then(function (j) {
            if (j && j.token) { st.token = j.token; self._post({ type: 'muster-chat:token', token: j.token }); }
          });
          break;
        case 'muster-chat:read-image-result':
          var pending = (st.images || {})[m.id];
          if (pending) {
            delete st.images[m.id];
            if (m.ok && m.fields) { pending.resolve(m.fields); } else { pending.reject(new Error(String(m.error || 'the image was not read'))); }
          }
          break;
        case 'muster-chat:tool-call':
          var tool = st.tools[m.name], id = String(m.id);
          var answer = function (ok, content) {
            if (typeof content !== 'string') {
              try { content = JSON.stringify(content); } catch (e) { content = String(content); }
            }
            self._post({ type: 'muster-chat:tool-result', id: id, ok: ok, content: content == null ? '' : content });
          };
          if (!tool) { answer(false, 'no such tool: ' + m.name); break; }
          Promise.resolve().then(function () { return tool.run(m.input || {}); })
            .then(function (r) { answer(true, r); }, function (err) { answer(false, String(err && err.message || err)); });
          this.dispatchEvent(new CustomEvent('muster-chat-tool', { bubbles: true, detail: { name: m.name, input: m.input || {} } }));
          break;
      }
    };
    // setContext({instructions, documents}): what the chat is told about the
    // page on every question. documents is an INDEX (id, name, pages, kind,
    // fields): their text stays in the page and reaches the chat through
    // tools.
    MusterChat.prototype.setContext = function (ctx) {
      var st = chatState(this);
      st.context = { instructions: String(ctx && ctx.instructions || ''), documents: (ctx && Array.isArray(ctx.documents)) ? ctx.documents : [] };
      this._post({ type: 'muster-chat:context', context: st.context });
    };
    // defineTool({name, description, input_schema}, run): a tool the chat's
    // model may call; run(input) answers it, in the page (a string, or any
    // value, sent as JSON; a throw is a failed call).
    MusterChat.prototype.defineTool = function (spec, run) {
      var st = chatState(this);
      if (!spec || typeof spec.name !== 'string' || typeof run !== 'function') { throw new TypeError('defineTool({name, description, input_schema}, run)'); }
      st.tools[spec.name] = { spec: { name: spec.name, description: String(spec.description || ''), input_schema: spec.input_schema || { type: 'object', properties: {} } }, run: run };
      this._post({ type: 'muster-chat:tools', tools: this._specs() });
    };
    // ask(text): asks the chat text, as if typed (queued until it is ready).
    MusterChat.prototype.ask = function (text) {
      var st = chatState(this);
      if (!st.ready) { st.queued.push(String(text)); return; }
      this._post({ type: 'muster-chat:ask', text: String(text) });
    };
    // readImage(blob): muster reads an image (a receipt, an invoice) with its
    // vision model, once, on this chat's token, key and daily cap, and
    // resolves to {vendor, date, total, currency, model} ("" for a field it
    // could not read). The image is not kept. Waits for the chat to open;
    // rejects when it cannot (not set up, closed).
    MusterChat.prototype.readImage = function (blob) {
      var self = this, st = chatState(this);
      return new Promise(function (resolve, reject) {
        if (!blob || !/^image\/(png|jpeg|webp|gif)$/.test(blob.type || '')) { reject(new TypeError('readImage takes a PNG, JPEG, WebP or GIF image')); return; }
        var send = function () {
          var r = new FileReader();
          r.onerror = function () { reject(new Error('the image could not be read in this page')); };
          r.onload = function () {
            var data = String(r.result || '').replace(/^data:[^,]*,/, '');
            var id = 'img' + Date.now().toString(36) + Math.random().toString(36).slice(2);
            st.images = st.images || {};
            st.images[id] = { resolve: resolve, reject: reject };
            self._post({ type: 'muster-chat:read-image', id: id, media_type: blob.type, data: data });
          };
          r.readAsDataURL(blob);
        };
        if (st.ready) { send(); return; }
        // A chat that already settled in another state will not open: refuse
        // now rather than wait.
        if (st.lastState && st.lastState !== 'ready') { reject(new Error(String(st.lastMessage))); return; }
        st.imageWaits = st.imageWaits || [];
        st.imageWaits.push(function (why) { if (why) { reject(new Error(String(why))); } else { send(); } });
      });
    };
    window.customElements.define('muster-chat', MusterChat);
  }

  window.MusterKit = Object.freeze({
    version: VERSION,
    ready: ready,
    icon: icon,
    tooltip: tooltip,
    toggle: toggle,
    trapFocus: trapFocus,
    openSheet: openSheet,
    closeSheet: closeSheet,
    toast: toast,
    scan: scan,
    pdf: pdf,
    origin: MUSTER
  });
})();
