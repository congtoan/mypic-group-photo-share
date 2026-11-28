// upload.js: hàng đợi upload. File gốc PUT thẳng lên S3 (presigned URL), không qua server.
// File > part_size: multipart, 3 phần song song, mỗi phần tự thử lại; tải lại trang và chọn lại
// cùng file thì chạy tiếp các phần còn thiếu. SHA-256 tính trên file gốc để server đối chiếu.
'use strict';

const UP = (() => {
  const FILES_PARALLEL = 2, PARTS_PARALLEL = 3, RETRIES = 6;
  const queue = [];
  let running = 0, wakeLock = null, onChange = () => {}, onItemDone = () => {};

  async function post(url, body) {
    const r = await fetch(url, { method: 'POST', headers: WHO.headers({ 'Content-Type': 'application/json' }), body: JSON.stringify(body) });
    const j = await r.json().catch(() => ({}));
    if (!r.ok) { const e = new Error(j.error || ('HTTP ' + r.status)); e.status = r.status; throw e; }
    return j;
  }

  function put(url, body, contentType, onProgress, job) {
    return new Promise((res, rej) => {
      const x = new XMLHttpRequest();
      x.open('PUT', url);
      if (contentType) x.setRequestHeader('Content-Type', contentType);
      x.upload.onprogress = e => onProgress && onProgress(e.loaded);
      x.onload = () => (x.status >= 200 && x.status < 300) ? res() : rej(new Error('S3 HTTP ' + x.status));
      x.onerror = () => rej(new Error('lỗi mạng'));
      x.onabort = () => rej(new Error('đã hủy'));
      if (job) job.xhrs.add(x), x.addEventListener('loadend', () => job.xhrs.delete(x));
      x.send(body);
    });
  }

  const sleep = ms => new Promise(r => setTimeout(r, ms));

  async function retry(fn, job, what) {
    for (let i = 1; ; i++) {
      if (job.cancelled) throw new Error('đã hủy');
      try { return await fn(); } catch (e) {
        if (job.cancelled || i >= RETRIES || (e.status && e.status < 500 && e.status !== 409)) throw e;
        job.note = `${what}: ${e.message}, thử lại ${i}/${RETRIES - 1}…`; onChange();
        await sleep(Math.min(30000, 1000 * 2 ** i));
        job.note = '';
      }
    }
  }

  function add(files, albumId) {
    for (const f of files) {
      queue.push({ file: f, albumId, status: 'chờ', sent: 0, total: f.size, note: '', xhrs: new Set(), cancelled: false });
    }
    onChange(); pump();
  }

  async function lockScreen() {
    try { if ('wakeLock' in navigator && !wakeLock) wakeLock = await navigator.wakeLock.request('screen'); } catch (e) {}
  }
  document.addEventListener('visibilitychange', () => { if (document.visibilityState === 'visible' && busy()) { wakeLock = null; lockScreen(); } });

  function busy() { return queue.some(j => j.status === 'chờ' || j.status === 'đang gửi' || j.status === 'chuẩn bị' || j.status === 'đang ghép'); }

  function pump() {
    while (running < FILES_PARALLEL) {
      const j = queue.find(j => j.status === 'chờ');
      if (!j) break;
      running++;
      lockScreen();
      run(j).catch(e => { j.status = j.cancelled ? 'đã hủy' : 'lỗi'; j.note = e.message; })
        .finally(() => {
          running--; onChange(); pump();
          if (!busy() && wakeLock) { wakeLock.release().catch(() => {}); wakeLock = null; }
        });
    }
    onChange();
  }

  async function run(j) {
    const f = j.file;
    j.status = 'chuẩn bị'; onChange();
    const meta = await META.meta(f);
    const init = await retry(() => post('/api/upload/init', {
      album_id: j.albumId, filename: f.name, size: f.size, mime: f.type || '', last_modified: f.lastModified || 0, force: !!j.force,
    }), j, 'khởi tạo');
    if (init.duplicate) { j.status = 'đã có'; j.dupId = init.id; j.sent = j.total; return; }
    j.id = init.id;

    // thumbnail + bản xem (lỗi thì bỏ qua, file gốc vẫn upload)
    const th = await META.thumbs(f);
    let hasThumb = false, hasPreview = false;
    try { if (th.thumb) { await retry(() => put(init.thumb_put, th.thumb, 'image/jpeg', null, j), j, 'thumbnail'); hasThumb = true; } } catch (e) {}
    try { if (th.preview) { await retry(() => put(init.preview_put, th.preview, 'image/jpeg', null, j), j, 'bản xem'); hasPreview = true; } } catch (e) {}

    j.status = 'đang gửi'; onChange();
    const hasher = await hashwasm.createSHA256();
    hasher.init();
    if (init.mode === 'single') {
      const buf = new Uint8Array(await f.arrayBuffer());
      hasher.update(buf);
      await retry(() => put(init.put, f, f.type || 'application/octet-stream', n => { j.sent = n; onChange(); }, j), j, 'gửi');
      j.sent = f.size;
    } else {
      await multipart(j, init, hasher);
    }
    const sha256 = hasher.digest('hex');
    j.status = 'đang ghép'; onChange();
    await retry(() => post('/api/upload/complete', {
      id: j.id, sha256, width: th.width, height: th.height, duration: th.duration || 0,
      taken_at: meta.taken_at, exif: meta.exif, has_thumb: hasThumb, has_preview: hasPreview, live_id: meta.live_id,
    }), j, 'hoàn tất');
    j.status = 'xong'; j.sent = j.total;
    onItemDone(j);
  }

  async function multipart(j, init, hasher) {
    const f = j.file, ps = init.part_size, n = Math.ceil(f.size / ps);
    const done = new Set(init.done_parts || []);
    const urls = {};
    const partSent = {};
    const update = () => {
      let s = 0;
      for (let i = 1; i <= n; i++) s += done.has(i) ? Math.min(ps, f.size - (i - 1) * ps) : (partSent[i] || 0);
      j.sent = s; onChange();
    };
    async function url(i) {
      if (!urls[i]) {
        const want = [];
        for (let k = i; k <= n && want.length < 20; k++) if (!done.has(k) && !urls[k]) want.push(k);
        const r = await retry(() => post('/api/upload/parts', { id: j.id, parts: want }), j, 'xin chữ ký');
        Object.assign(urls, r.urls);
      }
      return urls[i];
    }
    const inflight = new Set();
    let failure = null;
    update();
    for (let i = 1; i <= n; i++) {
      if (failure) throw failure;
      const start = (i - 1) * ps, end = Math.min(f.size, start + ps);
      const blob = f.slice(start, end);
      // SHA-256 phải đi theo thứ tự byte: đọc tuần tự, gửi song song
      hasher.update(new Uint8Array(await blob.arrayBuffer()));
      if (done.has(i)) continue;
      while (inflight.size >= PARTS_PARALLEL) { await Promise.race(inflight); if (failure) throw failure; }
      const p = (async () => {
        await retry(async () => {
          partSent[i] = 0;
          const u = await url(i);
          await put(u, blob, null, x => { partSent[i] = x; update(); }, j);
        }, j, 'phần ' + i);
        done.add(i); delete partSent[i]; update();
      })().catch(e => { failure = failure || e; }).finally(() => inflight.delete(p));
      inflight.add(p);
    }
    await Promise.all(inflight);
    if (failure) throw failure;
  }

  function cancel(j) {
    j.cancelled = true;
    j.xhrs.forEach(x => x.abort());
    if (j.id && j.status !== 'xong') post('/api/upload/abort', { id: j.id }).catch(() => {});
    j.status = 'đã hủy'; onChange();
  }
  function retryJob(j) { j.status = 'chờ'; j.note = ''; j.cancelled = false; j.sent = 0; pump(); }
  function forceJob(j) { j.force = true; retryJob(j); }
  function clearDone() {
    for (let i = queue.length - 1; i >= 0; i--) if (['xong', 'đã có', 'đã hủy'].includes(queue[i].status)) queue.splice(i, 1);
    onChange();
  }

  window.addEventListener('beforeunload', e => { if (busy()) { e.preventDefault(); e.returnValue = ''; } });

  return {
    queue, add, cancel, retryJob, forceJob, clearDone, busy,
    set onChange(fn) { onChange = fn; }, set onItemDone(fn) { onItemDone = fn; },
  };
})();
