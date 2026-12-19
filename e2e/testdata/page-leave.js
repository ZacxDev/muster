  var pageOffs = [];
  function pageOn(t, type, fn, opts) {
    t.addEventListener(type, fn, opts);
    pageOffs.push(function () { t.removeEventListener(type, fn, opts); });
    if (t === window && type === 'pagehide') pageOffs.push(function () { fn.call(window, { type: 'pagehide', persisted: false }); });
  }
  function pageEvery(fn, ms) { var id = setInterval(fn, ms); pageOffs.push(function () { clearInterval(id); }); return id; }
  function pageLater(fn, ms) { var id = setTimeout(fn, ms); pageOffs.push(function () { clearTimeout(id); }); return id; }
  function pageClose(o) { pageOffs.push(function () { try { o.close(); } catch (e) {} }); return o; }
  function pageLeave(fn) { pageOffs.push(fn); }
  document.addEventListener('muster:page-leave', function pageLeft() {
    document.removeEventListener('muster:page-leave', pageLeft);
    var fs = pageOffs;
    pageOffs = [];
    for (var i = fs.length - 1; i >= 0; i--) { try { fs[i](); } catch (e) {} }
  });