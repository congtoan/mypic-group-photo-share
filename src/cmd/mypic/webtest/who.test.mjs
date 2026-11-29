// Kiểm tra who.js (biệt danh tự tạo + danh tính ẩn danh). Chạy: node --test src/cmd/mypic/webtest/
// Nằm ngoài web/ để không bị nhúng vào file chạy và phục vụ ra ngoài.
import test from 'node:test';
import assert from 'node:assert/strict';
import vm from 'node:vm';
import fs from 'node:fs';
import { webcrypto } from 'node:crypto';

const SRC = fs.readFileSync(new URL('../web/who.js', import.meta.url), 'utf8') + '\n;globalThis.WHO = WHO;';

// Nạp who.js như một lần mở trang, với localStorage giả (Map). Cùng Map = cùng trình duyệt.
function load(storage = new Map()) {
  const localStorage = {
    getItem: k => (storage.has(k) ? storage.get(k) : null),
    setItem: (k, v) => storage.set(k, String(v)),
    removeItem: k => storage.delete(k),
  };
  const ctx = { crypto: webcrypto, document: { cookie: '' }, location: { protocol: 'https:' }, Uint8Array, Uint32Array,
    window: { localStorage } };
  vm.createContext(ctx);
  vm.runInContext(SRC, ctx);
  return { WHO: ctx.WHO, storage, ctx };
}

const FORMAT = /^[A-Z][a-z]+ [A-Z][a-z]+$/;

test('lần đầu: tự tạo biệt danh "Tính từ + Tên", không cần nhập', () => {
  const { WHO, storage } = load();
  assert.match(WHO.name, FORMAT);
  const [adj, noun] = WHO.name.split(' ');
  assert.ok(WHO._pools.ADJECTIVES.includes(adj), adj);
  assert.ok(Object.values(WHO._pools.NAMES).flat().includes(noun), noun);
  assert.equal(WHO.fresh, true);
  assert.equal(WHO.auto, true);
  assert.match(WHO.device, /^[0-9a-f]{32}$/);
  assert.equal(storage.get('mpName'), WHO.name);
});

test('mở lại trang: giữ nguyên biệt danh và danh tính, không tạo mới', () => {
  const first = load();
  const again = load(first.storage);
  assert.equal(again.WHO.name, first.WHO.name);
  assert.equal(again.WHO.device, first.WHO.device);
  assert.equal(again.WHO.fresh, false);
});

test('đổi biệt danh: tên mới được giữ, danh tính không đổi', () => {
  const { WHO, storage } = load();
  const dev = WHO.device;
  WHO.name = '  Minh Anh  ';
  assert.equal(WHO.name, 'Minh Anh');
  assert.equal(WHO.auto, false);
  assert.equal(WHO.device, dev);
  const again = load(storage);
  assert.equal(again.WHO.name, 'Minh Anh'); // không bị ghi đè bằng tên ngẫu nhiên
  assert.equal(again.WHO.device, dev);
  assert.equal(again.WHO.fresh, false);
});

test('tên người dùng đã đặt từ bản cũ được giữ (tương thích)', () => {
  const storage = new Map([['mpName', 'Bảo'], ['mpDevice', 'ab'.repeat(16)]]);
  const { WHO } = load(storage);
  assert.equal(WHO.name, 'Bảo');
  assert.equal(WHO.device, 'ab'.repeat(16));
  assert.equal(WHO.fresh, false);
});

test('dữ liệu hỏng: tạo lại biệt danh / danh tính hợp lệ', () => {
  const { WHO } = load(new Map([['mpName', '   '], ['mpDevice', 'not-a-hex-id']]));
  assert.match(WHO.name, FORMAT);
  assert.match(WHO.device, /^[0-9a-f]{32}$/);
});

test('không nhận tên rỗng; tên dài bị cắt còn 40 ký tự', () => {
  const { WHO } = load();
  const before = WHO.name;
  WHO.name = '   ';
  assert.equal(WHO.name, before);
  WHO.name = 'x'.repeat(100);
  assert.equal(WHO.name.length, 40);
});

test('header gửi lên server: id + biệt danh đã mã hóa', () => {
  const { WHO } = load();
  WHO.name = 'Cozy Sunflower';
  const h = WHO.headers({ Accept: 'application/json' });
  assert.equal(h['X-MyPic-Device'], WHO.device);
  assert.equal(h['X-MyPic-Name'], 'Cozy%20Sunflower');
  assert.equal(h.Accept, 'application/json');
});

test('tên sinh ra đa dạng và luôn đúng dạng', () => {
  const { WHO } = load();
  const seen = new Set();
  for (let i = 0; i < 200; i++) { const n = WHO.generate(); assert.match(n, FORMAT); seen.add(n); }
  assert.ok(seen.size > 50, 'quá ít biến thể: ' + seen.size);
});
