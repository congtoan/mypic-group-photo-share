// who.js: người dùng ẩn danh trên trình duyệt này. Cả nhóm dùng chung 1 link, nên mỗi trình duyệt có:
// - id người dùng (mpDevice): chuỗi ngẫu nhiên 128 bit, cố định, không hiện trên giao diện.
//   Server dùng nó để biết ảnh nào "của mình" (chỉ xóa được ảnh của mình). Đây KHÔNG phải đăng nhập:
//   quyền vẫn do link chia sẻ quyết định.
// - biệt danh (mpName): tên hiển thị cạnh ảnh đã gửi, tự tạo lần đầu (vd. "Happy Fox"), đổi được bất cứ lúc nào.
//   Đổi biệt danh không đổi id, ảnh cũ vẫn là của mình.
// Gửi kèm mọi request API qua header X-MyPic-Device / X-MyPic-Name.
'use strict';

const WHO = (() => {
  // Tính từ thân thiện, trung tính (không nói về ngoại hình / tính cách nhạy cảm của người dùng)
  const ADJECTIVES = ['Happy', 'Curious', 'Sleepy', 'Lucky', 'Gentle', 'Little', 'Sunny', 'Playful', 'Clever', 'Cozy',
    'Cheerful', 'Friendly', 'Merry', 'Bright', 'Breezy', 'Jolly'];
  const NAMES = {
    animals: ['Fox', 'Panda', 'Koala', 'Owl', 'Rabbit', 'Otter', 'Hedgehog', 'Squirrel', 'Penguin', 'Deer'],
    insects: ['Butterfly', 'Bee', 'Firefly', 'Ladybug', 'Dragonfly', 'Cricket'],
    nature: ['Sunflower', 'Clover', 'Maple', 'Willow', 'Daisy', 'Lotus', 'Fern', 'Acorn'],
    ocean: ['Dolphin', 'Octopus', 'Seahorse', 'Turtle', 'Starfish', 'Whale', 'Coral'],
  };
  const ALL_NAMES = [].concat(...Object.values(NAMES));
  const MAX = 40;

  const rand = n => { const a = new Uint32Array(1); crypto.getRandomValues(a); return a[0] % n; };
  const pick = arr => arr[rand(arr.length)];
  const generate = () => pick(ADJECTIVES) + ' ' + pick(ALL_NAMES);
  const clean = v => (typeof v === 'string' ? v.replace(/[\u0000-\u001f\u007f]/g, '').trim().slice(0, MAX) : '');

  let store;
  try { store = window.localStorage; store.getItem('x'); } catch (e) { store = null; } // trình duyệt chặn lưu trữ
  const mem = {};
  const get = k => (store ? store.getItem(k) : mem[k]) || '';
  const set = (k, v) => { if (store) store.setItem(k, v); else mem[k] = v; };
  const del = k => { if (store) store.removeItem(k); else delete mem[k]; };

  // id người dùng: tạo một lần, không bao giờ đổi
  let dev = get('mpDevice');
  if (!/^[0-9a-f]{32}$/.test(dev)) {
    const a = new Uint8Array(16);
    crypto.getRandomValues(a);
    dev = Array.from(a, b => b.toString(16).padStart(2, '0')).join('');
    set('mpDevice', dev);
  }
  // cookie dự phòng cho link tải trực tiếp (không gửi được header)
  try { document.cookie = 'mpdev=' + dev + '; path=/; max-age=34560000; samesite=lax' + (location.protocol === 'https:' ? '; secure' : ''); } catch (e) {}

  // biệt danh: tên người dùng tự đặt luôn được giữ; chỉ tạo mới khi chưa có hoặc dữ liệu hỏng
  let fresh = false;
  if (!clean(get('mpName'))) {
    set('mpName', generate());
    set('mpNameAuto', '1');
    fresh = true;
  }

  return {
    device: dev,
    fresh,                                    // true nếu biệt danh vừa được tạo ở lần tải trang này
    get auto() { return get('mpNameAuto') === '1'; }, // biệt danh do máy tạo, chưa sửa
    get name() { return clean(get('mpName')); },
    set name(v) {
      v = clean(v);
      if (!v) return;
      set('mpName', v);
      del('mpNameAuto');
    },
    generate,
    headers(h = {}) {
      h['X-MyPic-Device'] = dev;
      h['X-MyPic-Name'] = encodeURIComponent(clean(get('mpName')));
      return h;
    },
    _pools: { ADJECTIVES, NAMES },
  };
})();
