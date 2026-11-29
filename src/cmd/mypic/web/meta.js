// meta.js: đọc metadata (EXIF ảnh, metadata video QuickTime), Live Photo content identifier,
// tạo thumbnail 640px và bản xem 2560px ngay trên máy người upload.
'use strict';

const META = (() => {
  const THUMB = 640, PREVIEW = 2560;

  const isVideo = f => /^video\//.test(f.type) || /\.(mov|mp4|m4v)$/i.test(f.name);

  async function readBytes(blob, start, end) {
    return new Uint8Array(await blob.slice(start, end).arrayBuffer());
  }
  function latin1(u8) {
    let s = '';
    for (let i = 0; i < u8.length; i += 8192) s += String.fromCharCode.apply(null, u8.subarray(i, i + 8192));
    return s;
  }

  // Apple MakerNote: "Apple iOS\0" + 2 byte version + "MM", IFD tại offset 14, offset tính từ đầu MakerNote.
  // Tag 0x0011 = ContentIdentifier (UUID nối ảnh với video của Live Photo).
  function appleContentId(u8) {
    const sig = 'Apple iOS\0';
    const s = latin1(u8);
    let p = s.indexOf(sig);
    while (p >= 0) {
      try {
        const dv = new DataView(u8.buffer, u8.byteOffset + p, u8.byteLength - p);
        if (dv.getUint16(12) === 0x4d4d) {
          const n = dv.getUint16(14);
          for (let i = 0; i < n && i < 200; i++) {
            const o = 16 + i * 12;
            const tag = dv.getUint16(o), type = dv.getUint16(o + 2), cnt = dv.getUint32(o + 4);
            if (tag === 0x11 && type === 2 && cnt > 4 && cnt < 100) {
              const vo = dv.getUint32(o + 8);
              const str = latin1(new Uint8Array(dv.buffer, dv.byteOffset + vo, cnt)).replace(/\0.*$/s, '');
              if (/^[0-9A-F-]{36}$/i.test(str)) return str.toUpperCase();
            }
          }
        }
      } catch (e) { /* bỏ qua */ }
      p = s.indexOf(sig, p + 1);
    }
    return '';
  }

  function exifDateToUnix(d, off) {
    // "2026:11:28 10:20:30" + "+07:00"
    const m = /^(\d{4}):(\d\d):(\d\d) (\d\d):(\d\d):(\d\d)/.exec(d || '');
    if (!m) return 0;
    const iso = `${m[1]}-${m[2]}-${m[3]}T${m[4]}:${m[5]}:${m[6]}`;
    const t = off && /^[+-]\d\d:\d\d$/.test(off) ? Date.parse(iso + off) : Date.parse(iso); // không có múi giờ: giờ máy
    return isNaN(t) ? 0 : Math.round(t / 1000);
  }

  function gpsDec(v, ref) {
    if (Array.isArray(v)) v = v[0] + (v[1] || 0) / 60 + (v[2] || 0) / 3600;
    if (typeof v !== 'number' || isNaN(v)) return null;
    if (ref === 'S' || ref === 'W') v = -v;
    return Math.round(v * 1e7) / 1e7;
  }

  async function imageMeta(f) {
    const out = { exif: {}, taken_at: 0, live_id: '' };
    try {
      const x = await exifr.parse(f, {
        tiff: true, exif: true, gps: true, ifd1: false, interop: false, xmp: false, icc: false, iptc: false,
        jfif: false, ihdr: false, translateKeys: true, translateValues: false, reviveValues: false, mergeOutput: true,
      }) || {};
      const e = {};
      const put = (k, v) => { if (v !== undefined && v !== null && v !== '') e[k] = v; };
      put('make', x.Make); put('model', x.Model); put('lens', x.LensModel); put('software', x.Software);
      put('date', x.DateTimeOriginal || x.CreateDate); put('offset', x.OffsetTimeOriginal || x.OffsetTime);
      put('exposure', x.ExposureTime); put('fnumber', x.FNumber); put('iso', x.ISO || x.ISOSpeedRatings);
      put('focal', x.FocalLength); put('focal35', x.FocalLengthIn35mmFormat);
      put('lat', gpsDec(x.GPSLatitude, x.GPSLatitudeRef)); put('lon', gpsDec(x.GPSLongitude, x.GPSLongitudeRef));
      if (typeof x.GPSAltitude === 'number') put('alt', Math.round(x.GPSAltitude * 10) / 10);
      put('orientation', x.Orientation);
      out.exif = e;
      out.taken_at = exifDateToUnix(e.date, e.offset);
    } catch (err) { out.exif = { error: String(err && err.message || err) }; }
    try { out.live_id = appleContentId(await readBytes(f, 0, Math.min(f.size, 1 << 20))); } catch (e) {}
    return out;
  }

  // Video QuickTime/MP4: tìm metadata dạng chữ trong moov (đầu hoặc cuối file).
  async function videoMeta(f) {
    const out = { exif: {}, taken_at: 0, live_id: '' };
    try {
      const head = await readBytes(f, 0, Math.min(f.size, 2 << 20));
      const tail = f.size > (2 << 20) ? await readBytes(f, Math.max(2 << 20, f.size - (8 << 20)), f.size) : new Uint8Array();
      const s = latin1(head) + latin1(tail);
      const e = {};
      const g = /([+-]\d{1,2}\.\d{3,})([+-]\d{1,3}\.\d{3,})([+-]\d+(?:\.\d+)?)?\//.exec(s);
      if (g) { e.lat = +g[1]; e.lon = +g[2]; if (g[3]) e.alt = +g[3]; }
      const d = /(\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d(?:[+-]\d\d:?\d\d|Z))/.exec(s);
      if (d) {
        e.date = d[1];
        const t = Date.parse(d[1].replace(/([+-]\d\d)(\d\d)$/, '$1:$2'));
        if (!isNaN(t)) out.taken_at = Math.round(t / 1000);
      }
      const mk = /com\.apple\.quicktime\.make/.test(s) && /Apple/.test(s);
      if (mk) e.make = 'Apple';
      const md = /(iPhone[ A-Za-z0-9]{0,24}|iPad[ A-Za-z0-9()]{0,24})/.exec(s);
      if (md) e.model = md[1].trim();
      if (/hvc1|hev1/.test(s)) e.codec = 'HEVC'; else if (/avc1/.test(s)) e.codec = 'H.264';
      if (s.includes('com.apple.quicktime.content.identifier')) {
        const u = /[0-9A-F]{8}-[0-9A-F]{4}-[0-9A-F]{4}-[0-9A-F]{4}-[0-9A-F]{12}/i.exec(s);
        if (u) out.live_id = u[0].toUpperCase();
      }
      out.exif = e;
    } catch (err) { out.exif = { error: String(err && err.message || err) }; }
    return out;
  }

  function canvasBlob(c, q) {
    return new Promise(res => c.toBlob(b => res(b), 'image/jpeg', q));
  }
  function scaleTo(src, sw, sh, max) {
    const k = Math.min(1, max / Math.max(sw, sh));
    const c = document.createElement('canvas');
    c.width = Math.max(1, Math.round(sw * k)); c.height = Math.max(1, Math.round(sh * k));
    const ctx = c.getContext('2d');
    ctx.imageSmoothingQuality = 'high';
    ctx.drawImage(src, 0, 0, c.width, c.height);
    return c;
  }

  // Ảnh: trình duyệt tự xoay theo EXIF Orientation khi vẽ <img>. Safari đọc được HEIC.
  async function imageThumbs(f) {
    const url = URL.createObjectURL(f);
    try {
      const img = new Image();
      img.decoding = 'async';
      img.src = url;
      await img.decode();
      const w = img.naturalWidth, h = img.naturalHeight;
      const pc = scaleTo(img, w, h, PREVIEW);
      const preview = await canvasBlob(pc, 0.86);
      const tc = scaleTo(pc, pc.width, pc.height, THUMB);
      const thumb = await canvasBlob(tc, 0.8);
      pc.width = pc.height = tc.width = tc.height = 0; // giải phóng bộ nhớ canvas (iOS)
      return { width: w, height: h, thumb, preview };
    } catch (e) {
      // HEIC trên Chrome/Firefox: giải mã bằng libheif (WASM), nạp khi cần
      if (HEIC.isHeic(f.name, f.type)) { try { return await HEIC.thumbs(f); } catch (e2) { console.warn('HEIC', f.name, e2); } }
      return { width: 0, height: 0, thumb: null, preview: null };
    } finally { URL.revokeObjectURL(url); }
  }

  function once(el, ev, ms) {
    return new Promise((res, rej) => {
      const t = setTimeout(() => rej(new Error('timeout ' + ev)), ms);
      el.addEventListener(ev, () => { clearTimeout(t); res(); }, { once: true });
      el.addEventListener('error', () => { clearTimeout(t); rej(new Error('video error')); }, { once: true });
    });
  }

  async function videoThumbs(f) {
    const url = URL.createObjectURL(f);
    const v = document.createElement('video');
    v.muted = true; v.playsInline = true; v.preload = 'auto';
    v.setAttribute('playsinline', ''); v.setAttribute('muted', '');
    try {
      v.src = url;
      await once(v, 'loadedmetadata', 15000);
      const dur = isFinite(v.duration) ? v.duration : 0;
      // Safari trên iPhone không giải mã khung hình của video ngoài màn hình nếu chưa play:
      // phát (tắt tiếng) rồi dừng ngay để có khung hình, sau đó mới tua tới 0.5s.
      try { await Promise.race([v.play(), new Promise(r => setTimeout(r, 3000))]); } catch (e) {}
      try { v.pause(); } catch (e) {}
      try { await once(v, 'loadeddata', 8000); } catch (e) {}
      v.currentTime = Math.min(0.5, dur / 3 || 0);
      await once(v, 'seeked', 8000);
      const w = v.videoWidth, h = v.videoHeight;
      const tc = scaleTo(v, w, h, THUMB);
      const thumb = await canvasBlob(tc, 0.8);
      tc.width = tc.height = 0;
      // không vẽ được (thumb rỗng): để server tạo thumbnail bằng ffmpeg sau khi upload xong
      return { width: w, height: h, duration: dur, thumb, preview: null };
    } catch (e) {
      return { width: v.videoWidth || 0, height: v.videoHeight || 0, duration: isFinite(v.duration) ? v.duration : 0, thumb: null, preview: null };
    } finally {
      v.removeAttribute('src'); v.load();
      URL.revokeObjectURL(url);
    }
  }

  return {
    isVideo,
    meta: f => isVideo(f) ? videoMeta(f) : imageMeta(f),
    thumbs: f => isVideo(f) ? videoThumbs(f) : imageThumbs(f),
  };
})();
