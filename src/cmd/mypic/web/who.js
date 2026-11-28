// who.js: người dùng trên máy này. Cả nhóm dùng chung 1 link, nên mỗi trình duyệt có:
// - tên tự đặt (hỏi lần đầu) → hiện cạnh ảnh đã gửi;
// - id thiết bị ngẫu nhiên → biết ảnh nào là "của mình" (chỉ xóa được ảnh của mình).
// Gửi kèm mọi request API qua header X-MyPic-Name / X-MyPic-Device.
'use strict';

const WHO = (() => {
  let dev = localStorage.mpDevice || '';
  if (!/^[0-9a-f]{32}$/.test(dev)) {
    const a = new Uint8Array(16);
    crypto.getRandomValues(a);
    dev = Array.from(a, b => b.toString(16).padStart(2, '0')).join('');
    localStorage.mpDevice = dev;
  }
  // cookie dự phòng cho link tải trực tiếp (không gửi được header)
  document.cookie = 'mpdev=' + dev + '; path=/; max-age=34560000; samesite=lax' + (location.protocol === 'https:' ? '; secure' : '');
  return {
    device: dev,
    get name() { return localStorage.mpName || ''; },
    set name(v) { localStorage.mpName = v; },
    headers(h = {}) {
      h['X-MyPic-Device'] = dev;
      h['X-MyPic-Name'] = encodeURIComponent(localStorage.mpName || '');
      return h;
    },
  };
})();
