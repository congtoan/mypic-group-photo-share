// heic.js: xem HEIC trên trình duyệt không tự đọc được (Chrome, Firefox) bằng libheif (WebAssembly).
// - Thư viện (~1.5 MB) KHÔNG nạp khi tải trang: chỉ nạp khi gặp HEIC cần giải mã, hoặc nạp sẵn lúc rảnh
//   khi bấm "Tải lên" trên trình duyệt không phải Safari. Trình duyệt tự cache file JS/WASM.
// - Ảnh giải mã xong: tạo thumbnail 640px + bản xem 2560px (JPEG), lưu Cache Storage của máy và gửi lên S3,
//   nên lần sau (trên mọi máy) xem ngay, không phải giải mã lại.
'use strict';

const HEIC = (() => {
  const LIB = '/vendor/libheif/';
  const CACHE = 'mypic-heic-v1';
  const isHeic = (name, mime) => /\.(heic|heif|hif)$/i.test(name || '') || /^image\/hei[cf]/i.test(mime || '');
  const isSafari = /^((?!chrome|chromium|android|crios|fxios|edg).)*safari/i.test(navigator.userAgent);

  let libP = null;
  function load() {
    // bản build này không tự tải được .wasm trên trình duyệt: tải song song với JS rồi đưa vào wasmBinary
    const wasmP = libP ? null : fetch(LIB + 'libheif.wasm').then(r => { if (!r.ok) throw new Error('wasm HTTP ' + r.status); return r.arrayBuffer(); });
    if (!libP) libP = new Promise((res, rej) => {
      const s = document.createElement('script');
      s.src = LIB + 'libheif.js'; s.async = true;
      s.onload = async () => {
        let wasmBinary;
        try { wasmBinary = await wasmP; } catch (e) { libP = null; return rej(e); }
        // HeifDecoder chỉ có sau khi hàm khởi tạo trả về VÀ WASM đã sẵn sàng (thứ tự tùy trình duyệt)
        let mod = null, ready = false;
        const done = () => { if (mod && ready) res(mod); };
        try {
          mod = libheif({ wasmBinary, locateFile: f => LIB + f, onRuntimeInitialized() { ready = true; done(); } });
          done();
        } catch (e) { rej(e); }
      };
      s.onerror = () => { libP = null; rej(new Error('không tải được libheif')); };
      document.head.appendChild(s);
    });
    return libP;
  }
  function preload() {
    if (isSafari) return; // Safari tự đọc HEIC
    (window.requestIdleCallback || (f => setTimeout(f, 1500)))(() => load().catch(() => {}));
  }

  // Giải mã → canvas kích thước gốc. Thử trình duyệt trước (Safari), không được mới dùng libheif.
  async function toCanvas(blob) {
    try {
      const bmp = await createImageBitmap(blob);
      const c = document.createElement('canvas');
      c.width = bmp.width; c.height = bmp.height;
      c.getContext('2d').drawImage(bmp, 0, 0);
      bmp.close && bmp.close();
      return c;
    } catch (e) { /* trình duyệt không đọc được HEIC */ }
    const lib = await load();
    const dec = new lib.HeifDecoder();
    const imgs = dec.decode(new Uint8Array(await blob.arrayBuffer()));
    try {
      if (!imgs.length) throw new Error('file HEIC không có ảnh');
      const im = imgs[0]; // ảnh chính
      const w = im.get_width(), h = im.get_height();
      const c = document.createElement('canvas');
      c.width = w; c.height = h;
      const ctx = c.getContext('2d');
      const data = ctx.createImageData(w, h);
      await new Promise((ok, ko) => im.display(data, d => d ? ok() : ko(new Error('giải mã HEIC lỗi'))));
      ctx.putImageData(data, 0, 0);
      return c;
    } finally {
      imgs.forEach(i => { try { i.free(); } catch (e) {} });
      try { if (dec.decoder) lib.heif_context_free(dec.decoder); } catch (e) {}
    }
  }

  function jpeg(c, q) { return new Promise(r => c.toBlob(r, 'image/jpeg', q)); }
  function scale(src, max) {
    const k = Math.min(1, max / Math.max(src.width, src.height));
    const c = document.createElement('canvas');
    c.width = Math.max(1, Math.round(src.width * k)); c.height = Math.max(1, Math.round(src.height * k));
    const x = c.getContext('2d'); x.imageSmoothingQuality = 'high';
    x.drawImage(src, 0, 0, c.width, c.height);
    return c;
  }
  // { width, height, thumb, preview } giống META.thumbs
  async function thumbs(blob) {
    const full = await toCanvas(blob);
    const w = full.width, h = full.height;
    const pc = scale(full, 2560);
    full.width = full.height = 0;
    const preview = await jpeg(pc, 0.86);
    const tc = scale(pc, 640);
    const thumb = await jpeg(tc, 0.8);
    pc.width = pc.height = tc.width = tc.height = 0; // giải phóng bộ nhớ (iOS)
    return { width: w, height: h, thumb, preview };
  }

  // ---------- ảnh đã upload nhưng chưa có thumbnail / bản xem (vd. HEIC gửi từ Chrome trước đây)

  const busy = new Set(), failed = new Set();
  let onFixed = () => {};
  const key = (id, k) => `/__heic/${id}/${k}.jpg`;

  async function fromCache(id) {
    if (!('caches' in window)) return null;
    try {
      const c = await caches.open(CACHE);
      const [t, p] = await Promise.all([c.match(key(id, 't')), c.match(key(id, 'p'))]);
      if (!t || !p) return null;
      return { thumb: await t.blob(), preview: await p.blob(), width: 0, height: 0 };
    } catch (e) { return null; }
  }
  async function toCache(id, r) {
    if (!('caches' in window)) return;
    try {
      const c = await caches.open(CACHE);
      const h = { headers: { 'Content-Type': 'image/jpeg' } };
      await c.put(key(id, 't'), new Response(r.thumb, h));
      await c.put(key(id, 'p'), new Response(r.preview, h));
    } catch (e) {}
  }
  async function jpost(url, body) {
    const r = await fetch(url, { method: 'POST', headers: WHO.headers({ 'Content-Type': 'application/json' }), body: JSON.stringify(body) });
    const j = await r.json().catch(() => ({}));
    if (!r.ok) throw new Error(j.error || 'HTTP ' + r.status);
    return j;
  }
  async function put(url, blob) {
    const r = await fetch(url, { method: 'PUT', headers: { 'Content-Type': 'image/jpeg' }, body: blob });
    if (!r.ok) throw new Error('S3 HTTP ' + r.status);
  }

  async function fixOne(it) {
    let r = await fromCache(it.id);
    if (!r) {
      const resp = await fetch(it.view);
      if (!resp.ok) throw new Error('tải ảnh gốc HTTP ' + resp.status);
      r = await thumbs(await resp.blob());
      await toCache(it.id, r);
    }
    onFixed(it.id, URL.createObjectURL(r.thumb), URL.createObjectURL(r.preview));
    // gửi lên S3 cho lần sau / máy khác
    const d = await jpost('/api/items/derive', { id: it.id });
    if (!d.done) {
      await put(d.thumb_put, r.thumb);
      await put(d.preview_put, r.preview);
      await jpost('/api/items/derived', { id: it.id, width: r.width, height: r.height });
    }
  }

  let queue = [], running = false;
  function fixItems(items) {
    const need = items.filter(it => it.kind === 'image' && (!it.thumb || !it.preview) && isHeic(it.filename, it.mime) &&
      !busy.has(it.id) && !failed.has(it.id));
    if (!need.length) return;
    need.forEach(it => busy.add(it.id));
    queue.push(...need);
    run();
  }
  async function run() {
    if (running) return;
    running = true;
    while (queue.length) {
      const it = queue.shift(); // lần lượt từng ảnh: đỡ tốn RAM trên điện thoại
      try { await fixOne(it); } catch (e) { failed.add(it.id); console.warn('HEIC', it.filename, e); }
      busy.delete(it.id);
    }
    running = false;
  }

  return { isHeic, load, preload, thumbs, fixItems, set onFixed(fn) { onFixed = fn; } };
})();
