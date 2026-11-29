// app.js: giao diện MyPic (group, album, lưới ảnh, trình xem lightGallery, chọn nhiều, thùng rác).
// Quyền: admin (mọi group, quản lý group + link), member (thành viên group: xem, upload, tạo album,
// chỉ xóa ảnh của mình), viewer (chỉ xem). Cả nhóm dùng chung 1 link; tên người dùng hỏi lần đầu (WHO).
'use strict';

const $ = s => document.querySelector(s);
const esc = s => String(s ?? '').replace(/[&<>"']/g, c => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[c]));
const human = b => { const u = ['B', 'KB', 'MB', 'GB', 'TB']; let i = 0; while (b >= 1024 && i < 4) { b /= 1024; i++; } return (i ? b.toFixed(1) : b) + ' ' + u[i]; };
const fmtDate = t => t ? new Date(t * 1000).toLocaleString('vi-VN', { dateStyle: 'medium', timeStyle: 'short' }) : '';
const fmtDur = s => { s = Math.round(s || 0); return Math.floor(s / 60) + ':' + String(s % 60).padStart(2, '0'); };
const PIXEL = 'data:image/gif;base64,R0lGODlhAQABAAAAACH5BAEKAAEALAAAAAABAAEAAAICTAEAOw==';
const PALETTE = ['#0a84ff', '#30d158', '#ff9f0a', '#ff375f', '#bf5af2', '#64d2ff', '#ffd60a', '#ac8e68'];
const ROLE_TXT = { member: 'Thành viên: xem, upload, tạo album', viewer: 'Chỉ xem và tải về', admin: 'Quản trị (toàn quyền)' };

const S = { me: null, groups: [], group: null, albums: [], trash: 0, album: null, items: [], sel: new Set(), selecting: false, view: '', gallery: null, linksGroup: 0 };
// kiểu xem (lưới / danh sách) và sắp xếp: nhớ trên máy này
const SORTS = {
  taken: { label: 'Ngày chụp', key: it => it.taken_at || it.created_at, month: it => it.taken_at || it.created_at },
  upload: { label: 'Thời gian upload', key: it => it.created_at, month: it => it.created_at },
  name: { label: 'Tên file', key: it => it.filename, month: null },
};
const VIEW = {
  get mode() { return localStorage.mpView === 'list' ? 'list' : 'grid'; },
  set mode(v) { localStorage.mpView = v; },
  get sort() { return SORTS[localStorage.mpSortBy] ? localStorage.mpSortBy : 'taken'; },
  get desc() { return localStorage.mpSortDir !== 'asc'; },
  set(by, desc) { localStorage.mpSortBy = by; localStorage.mpSortDir = desc ? 'desc' : 'asc'; },
};
const collator = new Intl.Collator('vi', { numeric: true, sensitivity: 'base' });
function sortItems(items) {
  if (S.view === 'trash') return items; // thùng rác: mới xóa trước
  const s = SORTS[VIEW.sort], dir = VIEW.desc ? -1 : 1;
  return items.sort((a, b) => {
    const ka = s.key(a), kb = s.key(b);
    const c = typeof ka === 'string' ? collator.compare(ka, kb) : ka - kb;
    return (c || collator.compare(a.filename, b.filename)) * dir;
  });
}

const isAdmin = () => S.me && S.me.role === 'admin';
const canWrite = () => S.me && S.me.role !== 'viewer';

async function get(url) {
  const r = await fetch(url, { headers: WHO.headers({ Accept: 'application/json' }) });
  const j = await r.json().catch(() => ({}));
  if (!r.ok) throw new Error(j.error || 'HTTP ' + r.status);
  return j;
}
async function post(url, body) {
  const r = await fetch(url, { method: 'POST', headers: WHO.headers({ 'Content-Type': 'application/json' }), body: JSON.stringify(body) });
  const j = await r.json().catch(() => ({}));
  if (!r.ok) throw new Error(j.error || 'HTTP ' + r.status);
  return j;
}

function toast(msg, ms = 2500) {
  const t = $('#toast'); t.textContent = msg; t.hidden = false;
  clearTimeout(toast.t); toast.t = setTimeout(() => t.hidden = true, ms);
}

// ---------- sheet (hộp thoại dưới đáy)

function sheet(html, bind) {
  $('#sheetBox').innerHTML = html;
  $('#sheet').hidden = false;
  bind && bind($('#sheetBox'));
}
function closeSheet() { $('#sheet').hidden = true; $('#sheetBox').innerHTML = ''; }
$('#sheet').addEventListener('click', e => { if (e.target.id === 'sheet' && !$('#sheet').dataset.lock) closeSheet(); });

function prompt2(title, value = '') {
  return new Promise(res => {
    sheet(`<h3>${esc(title)}</h3><input id="pIn" value="${esc(value)}" autocomplete="off">
      <div class="row"><button id="pNo">Hủy</button><button id="pOk" class="primary">OK</button></div>`, b => {
      const i = b.querySelector('#pIn'); setTimeout(() => i.focus(), 50);
      b.querySelector('#pOk').onclick = () => { const v = i.value.trim(); closeSheet(); res(v || null); };
      b.querySelector('#pNo').onclick = () => { closeSheet(); res(null); };
      i.onkeydown = e => { if (e.key === 'Enter') b.querySelector('#pOk').click(); };
    });
  });
}
function confirm2(title, okText = 'Đồng ý', danger = false) {
  return new Promise(res => {
    sheet(`<h3>${esc(title)}</h3><div class="row"><button id="cNo">Hủy</button>
      <button id="cOk" class="${danger ? 'danger' : 'primary'}">${esc(okText)}</button></div>`, b => {
      b.querySelector('#cOk').onclick = () => { closeSheet(); res(true); };
      b.querySelector('#cNo').onclick = () => { closeSheet(); res(false); };
    });
  });
}
function pickAlbum(title) {
  return new Promise(res => {
    const list = S.albums.map(a => `<button class="albumPick" data-id="${a.id}">${esc(a.name)} <small>${a.count}</small></button>`).join('');
    sheet(`<h3>${esc(title)}</h3><div class="pickList">${list || '<p class="muted">Chưa có album.</p>'}</div>
      <div class="row"><button id="apNew">＋ Album mới</button><button id="apNo">Hủy</button></div>`, b => {
      b.querySelectorAll('.albumPick').forEach(x => x.onclick = () => { closeSheet(); res(+x.dataset.id); });
      b.querySelector('#apNo').onclick = () => { closeSheet(); res(null); };
      b.querySelector('#apNew').onclick = async () => {
        closeSheet();
        const n = await prompt2('Tên album mới');
        if (!n) return res(null);
        try { const r = await post('/api/albums', { name: n, group_id: S.group.id }); await loadAlbums(S.group.id); res(r.id); } catch (e) { toast(e.message); res(null); }
      };
    });
  });
}

// Biệt danh: tự tạo lần đầu (who.js), không bắt nhập. Đổi khi muốn: bấm tên trên thanh trên cùng hoặc menu ⋯.
function showMe() {
  const b = $('#me');
  b.textContent = '👤 ' + WHO.name;
  b.hidden = false;
}
$('#me').onclick = () => editName();

function editName() {
  return new Promise(res => {
    sheet(`<h3>Tên hiển thị của bạn</h3>
      <p class="muted">Tên này hiện cạnh ảnh bạn gửi lên (cả các ảnh đã gửi trước đó). Chỉ lưu trên trình duyệt này,
      không cần tài khoản. Đổi tên không ảnh hưởng tới ảnh của bạn.</p>
      <input id="nIn" value="${esc(WHO.name)}" maxlength="40" autocomplete="nickname">
      <div class="row"><button id="nRnd" title="Tên ngẫu nhiên khác">🎲 Tên khác</button><span style="flex:1"></span>
        <button id="nNo">Hủy</button><button id="nOk" class="primary">Lưu</button></div>`, b => {
      const i = b.querySelector('#nIn');
      b.querySelector('#nRnd').onclick = () => { i.value = WHO.generate(); };
      const ok = async () => {
        const v = i.value.trim().slice(0, 40);
        if (!v) return toast('Tên không được để trống');
        closeSheet();
        if (v === WHO.name) return res(null);
        WHO.name = v; showMe();
        try { S.me = await get('/api/me'); } catch (e) {} // request mang tên mới: server cập nhật biệt danh
        toast('Đã đổi tên thành ' + v);
        if (S.view === 'album' || S.view === 'trash') route();
        res(v);
      };
      b.querySelector('#nOk').onclick = ok;
      i.onkeydown = e => { if (e.key === 'Enter') ok(); };
      b.querySelector('#nNo').onclick = () => { closeSheet(); res(null); };
    });
  });
}

// ---------- điều hướng
// admin:   #/ group · #/g/<id> album của group · #/a/<id> album · #/trash/<id> · #/links/<id> (0 = link quản trị) · #/tools
// khác:    #/ album của group mình · #/a/<id> · #/trash

window.addEventListener('hashchange', route);

async function route() {
  const h = location.hash.slice(1) || '/';
  endSelect();
  if (S.gallery) { try { S.gallery.closeGallery(); } catch (e) {} }
  let m;
  try {
    if ((m = h.match(/^\/a\/(\d+)$/))) await showAlbum(+m[1]);
    else if (isAdmin()) {
      if ((m = h.match(/^\/g\/(\d+)$/))) await showGroup(+m[1]);
      else if ((m = h.match(/^\/trash\/(\d+)$/))) await showTrash(+m[1]);
      else if ((m = h.match(/^\/links\/(\d+)$/))) await showLinks(+m[1]);
      else if (h === '/tools') await showTools();
      else await showGroups();
    } else if (h === '/trash' && canWrite()) await showTrash(S.me.group);
    else await showGroup(S.me.group);
  } catch (e) { $('#view').innerHTML = `<p class="empty">Lỗi: ${esc(e.message)}<br><br><a href="#/">Về trang đầu</a></p>`; }
}

let backHash = '';
function setTop(title, back, actions = '') {
  $('#title').textContent = title;
  backHash = back || '';
  $('#back').hidden = !back;
  $('#topActions').innerHTML = actions;
}
$('#back').onclick = () => { location.hash = backHash || '/'; };

// tên + màu group trên thanh trên cùng
function setChip(g) {
  const c = $('#chip');
  const color = g ? (g.color || '#555') : (isAdmin() ? '#555' : '');
  document.documentElement.style.setProperty('--grp', color || 'transparent');
  if (g && g.name) { c.textContent = (g.archive ? '🗄 ' : '') + g.name; c.hidden = false; }
  else if (isAdmin()) { c.textContent = 'Quản trị'; c.hidden = false; }
  else c.hidden = true;
}

async function loadAlbums(gid) {
  const r = await get('/api/albums' + (isAdmin() ? '?group=' + gid : ''));
  S.albums = r.albums; S.trash = r.trash; S.group = r.group;
}

// ---------- admin: danh sách group

async function showGroups() {
  S.view = 'groups'; S.group = null; S.album = null;
  setChip(null);
  setTop('MyPic', '', `<button id="newGroup" class="icon" title="Group mới">＋</button><button id="menuBtn" class="icon" title="Khác">⋯</button>`);
  $('#fab').hidden = true;
  const r = await get('/api/groups');
  S.groups = r.groups;
  const cards = S.groups.map(g => `
    <a class="album" href="#/g/${g.id}">
      <div class="cover" style="box-shadow:inset 0 0 0 3px ${esc(g.color)}">${g.cover ? `<img src="${esc(g.cover)}" loading="lazy" alt="">` : `<span>${g.archive ? '🗄' : '👥'}</span>`}</div>
      <div class="aname"><span class="dot" style="background:${esc(g.color)}"></span>${esc(g.name)}</div>
      <div class="ameta">${g.albums} album · ${g.items} mục · ${human(g.size)}${g.archive ? '' : ` · ${g.links} link`}</div>
    </a>`).join('');
  $('#view').innerHTML = `<div class="albums">${cards}</div>
    ${S.groups.length <= 1 ? '<p class="empty">Chưa có group nào. Bấm ＋ để tạo group cho từng nhóm bạn, rồi tạo link cho group đó.</p>' : ''}`;
  $('#newGroup').onclick = () => groupSheet(null);
  $('#menuBtn').onclick = () => mainMenu();
}

function groupSheet(g) {
  let color = g ? g.color : PALETTE[S.groups.length % PALETTE.length];
  sheet(`<h3>${g ? 'Sửa group' : 'Group mới'}</h3>
    <label>Tên group<input id="gName" value="${esc(g ? g.name : '')}" placeholder="vd. Lớp 12A" autocomplete="off"></label>
    <label>Màu</label><div class="swatches">${PALETTE.map(c => `<button class="sw${c === color ? ' on' : ''}" data-c="${c}" style="background:${c}" aria-label="${c}"></button>`).join('')}</div>
    <label>Giới hạn dung lượng (GB, 0 = không giới hạn)<input id="gQuota" type="number" min="0" step="0.5" value="${g && g.quota ? +(g.quota / 2 ** 30).toFixed(2) : 0}"></label>
    <label class="chk"><input id="gOpen" type="checkbox"${g && g.open ? ' checked' : ''}> Group mở (vd. Demo công khai): thành viên xóa được ảnh của người khác, xóa là xóa hẳn</label>
    <div class="row"><button id="gNo">Hủy</button><button id="gOk" class="primary">${g ? 'Lưu' : 'Tạo group'}</button></div>`, b => {
    b.querySelectorAll('.sw').forEach(x => x.onclick = () => { color = x.dataset.c; b.querySelectorAll('.sw').forEach(y => y.classList.toggle('on', y === x)); });
    setTimeout(() => b.querySelector('#gName').focus(), 50);
    b.querySelector('#gNo').onclick = closeSheet;
    b.querySelector('#gOk').onclick = async () => {
      const name = b.querySelector('#gName').value.trim();
      if (!name) return toast('Nhập tên group');
      closeSheet();
      try {
        const quota_gb = Math.max(0, +b.querySelector('#gQuota').value || 0), open = b.querySelector('#gOpen').checked;
        if (g) { await post('/api/groups/update', { id: g.id, name, color, quota_gb, open }); route(); }
        else { const r = await post('/api/groups', { name, color, quota_gb, open }); location.hash = '/g/' + r.id; }
      } catch (e) { toast(e.message); }
    };
  });
}

// dung lượng đã dùng / giới hạn + ghi chú cho group mở (vd. Demo công khai)
function groupNote(g) {
  if (!g || (!g.quota && !g.open)) return '';
  const pct = g.quota ? Math.min(100, Math.round((g.used || 0) * 100 / g.quota)) : 0;
  return `<div class="gnote">
    ${g.quota ? `<div><b>Dung lượng:</b> ${human(g.used || 0)} / ${human(g.quota)}</div><div class="bar"><i style="width:${pct}%;${pct > 90 ? 'background:var(--red)' : ''}"></i></div>` : ''}
    ${g.open ? `<p>Đây là group mở: ai có link cũng xem, gửi và <b>xóa được ảnh của nhau</b> (xóa là xóa hẳn, để có chỗ cho ảnh mới). Đừng gửi ảnh, video riêng tư.</p>` : ''}
  </div>`;
}
function groupMenu() {
  const g = S.group;
  sheet(`<h3><span class="dot" style="background:${esc(g.color)}"></span>${esc(g.name)}</h3>
    <div class="pickList">
      ${g.archive ? '<p class="muted">Album của các group đã xóa. Chỉ admin thấy. Mở album → ⋯ → "Chuyển album sang group khác" để lấy ra.</p>'
        : '<button id="gLinks">🔗 Link của group (thành viên / chỉ xem)</button><button id="gEdit">Đổi tên / màu group</button>'}
      <button id="gTrash">Thùng rác của group (${S.trash})</button>
      ${g.archive ? '' : '<button id="gDel" class="danger">Xóa group</button>'}
      <button id="gMain">Menu chung…</button>
    </div>`, b => {
    const on = (id, fn) => { const x = b.querySelector(id); if (x) x.onclick = () => { closeSheet(); fn(); }; };
    on('#gLinks', () => location.hash = '/links/' + g.id);
    on('#gEdit', () => groupSheet(g));
    on('#gTrash', () => location.hash = '/trash/' + g.id);
    on('#gMain', mainMenu);
    on('#gDel', async () => {
      if (!await confirm2(`Xóa group "${g.name}"? Mọi link của group bị thu hồi ngay. Album và ảnh chuyển vào "Lưu trữ" (chỉ admin thấy).`, 'Xóa group', true)) return;
      try { const r = await post('/api/groups/delete', { id: g.id }); toast(`Đã xóa group: ${r.albums} album vào Lưu trữ, thu hồi ${r.links} link`, 4000); location.hash = '/'; } catch (e) { toast(e.message); }
    });
  });
}

function mainMenu() {
  const admin = isAdmin(), w = canWrite();
  sheet(`<h3>${esc(WHO.name || S.me.name)}</h3>
    <p class="muted">${admin ? 'Quản trị' : esc(S.me.group_name) + ' · ' + (w ? 'thành viên' : 'chỉ xem')}</p>
    <div class="pickList">
      <button id="mName">👤 Đổi tên hiển thị: ${esc(WHO.name)}</button>
      ${w ? `<button id="mPicker">Cách chọn file: ${localStorage.pickerMode === 'any' ? 'Mọi loại file' : 'Thư viện ảnh'}</button>` : ''}
      ${admin ? '<button id="mAdmins">🔑 Link quản trị</button><button id="mTools">Công cụ tải hàng loạt về PC</button>' : ''}
      ${w && !admin ? `<button id="mTrash">Thùng rác của bạn (${S.trash})</button>` : ''}
      <button id="mIntro">ℹ️ Giới thiệu MyPic</button>
      <button id="mOut">Đăng xuất</button>
    </div>`, b => {
    const on = (id, fn) => { const x = b.querySelector(id); if (x) x.onclick = () => { closeSheet(); fn(); }; };
    on('#mName', () => editName());
    on('#mPicker', () => { localStorage.pickerMode = localStorage.pickerMode === 'any' ? '' : 'any'; toast('Đã đổi cách chọn file'); });
    on('#mAdmins', () => location.hash = '/links/0');
    on('#mTools', () => location.hash = '/tools');
    on('#mTrash', () => location.hash = '/trash');
    on('#mIntro', () => location.href = '/introduce/');
    on('#mOut', () => location.href = '/logout');
  });
}

// ---------- album của group

async function showGroup(gid) {
  S.view = 'albums'; S.album = null;
  await loadAlbums(gid);
  setChip(S.group);
  const w = canWrite();
  setTop('Album', isAdmin() ? '/' : '', `${w ? '<button id="newAlbum" class="icon" title="Album mới">＋</button>' : ''}<button id="menuBtn" class="icon" title="Khác">⋯</button>`);
  $('#fab').hidden = !w;
  const cards = S.albums.map(a => `
    <a class="album" href="#/a/${a.id}">
      <div class="cover">${a.cover ? `<img src="${esc(a.cover)}" loading="lazy" alt="">` : '<span>📷</span>'}</div>
      <div class="aname">${esc(a.name)}</div>
      <div class="ameta">${a.count} mục · ${human(a.size)}</div>
    </a>`).join('');
  const trashHref = isAdmin() ? '#/trash/' + S.group.id : '#/trash';
  $('#view').innerHTML = (cards ? `<div class="albums">${cards}</div>` : `<p class="empty">${w ? 'Chưa có album. Bấm ＋ để tạo album đầu tiên.' : 'Chưa có album nào.'}</p>`)
    + groupNote(S.group)
    + (w && !S.group.open ? `<p class="foot"><a href="${trashHref}">🗑 Thùng rác${isAdmin() ? '' : ' của bạn'} (${S.trash})</a></p>` : '');
  const na = $('#newAlbum');
  if (na) na.onclick = async () => {
    const n = await prompt2('Tên album mới');
    if (!n) return;
    try { const r = await post('/api/albums', { name: n, group_id: S.group.id }); location.hash = '/a/' + r.id; } catch (e) { toast(e.message); }
  };
  $('#menuBtn').onclick = () => isAdmin() ? groupMenu() : mainMenu();
}

async function showAlbum(id) {
  S.view = 'album';
  $('#view').innerHTML = '<p class="empty">Đang tải…</p>';
  const r = await get('/api/items?album=' + id);
  S.album = r.album; S.items = sortItems(r.items);
  if (!S.group || S.group.id !== r.group.id || !S.albums.some(a => a.id === id)) await loadAlbums(r.group.id);
  S.group = r.group;
  setChip(S.group);
  setTop(S.album.name, isAdmin() ? '/g/' + S.group.id : '/', `<button id="selBtn">Chọn</button><button id="aMenu" class="icon">⋯</button>`);
  $('#fab').hidden = !canWrite();
  renderGrid(canWrite() ? undefined : 'Album trống.');
  $('#selBtn').onclick = () => startSelect();
  $('#aMenu').onclick = () => albumMenu();
}

function albumMenu() {
  const a = S.album, w = canWrite();
  const total = S.items.reduce((s, i) => s + i.size + (i.live && !i.live.embedded ? i.live.size : 0), 0);
  sheet(`<h3>${esc(a.name)}</h3><p class="muted">${S.items.length} mục · ${human(total)}${a.created_by ? ' · tạo bởi ' + esc(a.created_by) : ''}</p>
    <div class="pickList">
      <a class="btn" href="/api/zip?album=${a.id}">Tải cả album (.zip, file gốc)</a>
      ${w ? '<button id="amRename">Đổi tên album</button>' : ''}
      ${isAdmin() ? '<button id="amMove">Chuyển album sang group khác</button>' : ''}
      ${w ? '<button id="amDel" class="danger">Xóa album (chỉ khi rỗng)</button>' : ''}
      ${!isAdmin() ? '<button id="amMain">Menu chung…</button>' : ''}
    </div>`, b => {
    b.querySelector('a.btn').onclick = () => { closeSheet(); toast('Đang tạo file zip…', 4000); };
    const on = (id, fn) => { const x = b.querySelector(id); if (x) x.onclick = () => { closeSheet(); fn(); }; };
    on('#amMain', mainMenu);
    on('#amRename', async () => {
      const n = await prompt2('Tên mới', a.name);
      if (!n) return;
      try { await post('/api/albums/rename', { id: a.id, name: n }); route(); } catch (e) { toast(e.message); }
    });
    on('#amDel', async () => {
      if (!await confirm2(`Xóa album "${a.name}"?`, 'Xóa', true)) return;
      try { await post('/api/albums/delete', { id: a.id }); location.hash = isAdmin() ? '/g/' + S.group.id : '/'; } catch (e) { toast(e.message); }
    });
    on('#amMove', async () => {
      const gs = (await get('/api/groups')).groups.filter(g => g.id !== S.group.id);
      sheet(`<h3>Chuyển "${esc(a.name)}" sang group</h3><div class="pickList">${gs.map(g =>
        `<button class="albumPick" data-id="${g.id}"><span class="dot" style="background:${esc(g.color)}"></span>${esc(g.name)}</button>`).join('')}</div>
        <div class="row"><button id="mvNo">Hủy</button></div>`, bb => {
        bb.querySelector('#mvNo').onclick = closeSheet;
        bb.querySelectorAll('.albumPick').forEach(x => x.onclick = async () => {
          closeSheet();
          try { await post('/api/albums/move', { id: a.id, group_id: +x.dataset.id }); toast('Đã chuyển album'); location.hash = '/g/' + x.dataset.id; } catch (e) { toast(e.message); }
        });
      });
    });
  });
}

async function showTrash(gid) {
  S.view = 'trash'; S.album = null;
  await loadAlbums(gid);
  setChip(S.group);
  setTop(isAdmin() ? 'Thùng rác của group' : 'Thùng rác của bạn', isAdmin() ? '/g/' + gid : '/', `<button id="selBtn">Chọn</button>`);
  $('#fab').hidden = true;
  const r = await get('/api/items?trash=1' + (isAdmin() ? '&group=' + gid : ''));
  S.items = r.items;
  renderGrid(isAdmin() ? 'Thùng rác trống.' : 'Thùng rác trống. Ảnh bạn xóa sẽ nằm ở đây, khôi phục được.');
  $('#selBtn').onclick = () => startSelect();
}

async function showTools() {
  S.view = 'tools';
  setChip(null);
  setTop('Tải hàng loạt về PC', '/');
  $('#fab').hidden = true;
  const o = location.origin;
  $('#view').innerHTML = `<div class="doc">
    <p>Công cụ <b>mypic-pull</b> tải toàn bộ file gốc về máy, theo thư mục <b>Group/Album</b>, tải song song, kiểm SHA-256.
    Chạy lại lần sau chỉ tải file mới.</p>
    <p><a class="btn" href="/dl/mypic-pull-windows-amd64.exe">Windows (.exe)</a>
       <a class="btn" href="/dl/mypic-pull-darwin-arm64">macOS (Apple chip)</a>
       <a class="btn" href="/dl/mypic-pull-linux-amd64">Linux</a></p>
    <p>Windows (PowerShell, trong thư mục chứa file vừa tải):</p>
    <pre>.\\mypic-pull-windows-amd64.exe -url ${esc(o)} -out D:\\MyPic</pre>
    <p>Chương trình hỏi token: dán <b>link quản trị</b> của bạn (link /k/…). Hoặc đặt sẵn biến môi trường
    <code>MYPIC_TOKEN</code>. Tùy chọn: <code>-group "Tên"</code> chỉ tải một group, <code>-album "Tên"</code> chỉ tải một album,
    <code>-j 8</code> tải 8 file song song.</p>
    <p class="muted">Trên trình duyệt: mở album → ⋯ → "Tải cả album (.zip)" (zip không nén lại, file vẫn là bản gốc).</p>
  </div>`;
}

// ---------- lưới

function monthKey(t) {
  const d = new Date(t * 1000);
  return d.getFullYear() * 100 + d.getMonth() + 1;
}

const isDesktop = () => matchMedia('(hover: hover) and (pointer: fine)').matches;

// thanh công cụ của album: sắp xếp + kiểu xem
function toolbar() {
  if (S.view !== 'album') return '';
  const s = SORTS[VIEW.sort];
  const dirTxt = VIEW.sort === 'name' ? (VIEW.desc ? 'Z → A' : 'A → Z') : (VIEW.desc ? 'mới trước' : 'cũ trước');
  return `<div class="tbar">
    <button id="sortBtn" class="tb" title="Sắp xếp">⇅ ${esc(s.label)} · ${dirTxt}</button>
    <span class="seg"><button class="tb${VIEW.mode === 'grid' ? ' on' : ''}" data-vm="grid" title="Lưới">▦</button><button class="tb${VIEW.mode === 'list' ? ' on' : ''}" data-vm="list" title="Danh sách, chi tiết">☰</button></span>
  </div>`;
}

function sortSheet() {
  const opt = (by, desc, txt) => `<button class="albumPick${VIEW.sort === by && VIEW.desc === desc ? ' on' : ''}" data-by="${by}" data-desc="${desc ? 1 : 0}">${txt}</button>`;
  sheet(`<h3>Sắp xếp</h3><div class="pickList">
    ${opt('taken', true, 'Ngày chụp · mới trước')}${opt('taken', false, 'Ngày chụp · cũ trước')}
    ${opt('upload', true, 'Thời gian upload · mới trước')}${opt('upload', false, 'Thời gian upload · cũ trước')}
    ${opt('name', false, 'Tên file · A → Z')}${opt('name', true, 'Tên file · Z → A')}
    </div>`, b => {
    b.querySelectorAll('[data-by]').forEach(x => x.onclick = () => {
      closeSheet();
      VIEW.set(x.dataset.by, x.dataset.desc === '1');
      sortItems(S.items); renderGrid();
    });
  });
}

function itemMeta(it) {
  const e = it.exif || {};
  const dims = it.width ? `${it.width}×${it.height}` : '';
  return {
    size: [human(it.size), dims, it.kind === 'video' ? fmtDur(it.duration) : '', it.live ? (it.live.embedded ? 'Motion Photo' : 'Live Photo') : ''].filter(Boolean).join(' · '),
    shot: [fmtDate(it.taken_at), [e.make, e.model].filter(Boolean).join(' ')].filter(Boolean).join(' · '),
    up: [it.uploader, fmtDate(it.created_at)].filter(Boolean).join(' · '),
  };
}

function renderGrid(emptyMsg) {
  if (!S.items.length) {
    const hint = canWrite() && isDesktop() ? 'Album trống. Kéo thả ảnh, video (hoặc cả thư mục) vào đây, hoặc bấm "＋ Tải lên".' : 'Album trống. Bấm "＋ Tải lên" để thêm ảnh, video.';
    $('#view').innerHTML = `<p class="empty">${esc(emptyMsg || hint)}</p>`;
    return;
  }
  const list = VIEW.mode === 'list' && S.view !== 'trash';
  const monthOf = S.view === 'trash' ? null : SORTS[VIEW.sort].month;
  let html = toolbar(), cur = null;
  S.items.forEach((it, i) => {
    const mk = monthOf ? monthKey(monthOf(it)) : 0;
    if (mk !== cur || i === 0) {
      if (i > 0) html += '</div>';
      if (monthOf) html += `<h4 class="month">Tháng ${mk % 100}/${Math.floor(mk / 100)}</h4>`;
      html += `<div class="${list ? 'list' : 'grid'}">`;
      cur = mk;
    }
    const badge = it.kind === 'video' ? `<span class="badge">▶ ${fmtDur(it.duration)}</span>` : (it.live ? '<span class="badge">◉ LIVE</span>' : '');
    const warn = it.verified === -1 ? '<span class="warn" title="SHA-256 không khớp">⚠</span>' : '';
    const pic = it.thumb ? `<img src="${esc(it.thumb)}" loading="lazy" alt="">` : `<span class="noimg">${it.kind === 'video' ? '🎬' : '🖼'}<small>${esc(it.filename)}</small></span>`;
    if (list) {
      const m = itemMeta(it);
      html += `<div class="cell row${S.sel.has(it.id) ? ' sel' : ''}" data-i="${i}">
        <div class="rthumb">${pic}${badge}</div>
        <div class="rinfo"><b class="rname" title="${esc(it.filename)}">${esc(it.filename)}${warn}</b>
          <span class="rmeta">${esc(m.size)}</span>
          <span class="rmeta">${m.shot ? '📷 ' + esc(m.shot) : ''}</span>
          <span class="rmeta">${m.up ? '⬆ ' + esc(m.up) : ''}</span></div>
        <span class="check">✓</span></div>`;
    } else {
      html += `<div class="cell${S.sel.has(it.id) ? ' sel' : ''}" data-i="${i}">${pic}${badge}${warn}<span class="check">✓</span></div>`;
    }
  });
  html += '</div>';
  $('#view').innerHTML = html;
  const sb = $('#sortBtn');
  if (sb) sb.onclick = sortSheet;
  document.querySelectorAll('[data-vm]').forEach(b => b.onclick = () => { VIEW.mode = b.dataset.vm; renderGrid(); });
  HEIC.fixItems(S.items); // HEIC chưa có thumbnail: giải mã trên máy này rồi gửi lên S3
}

HEIC.onFixed = (id, thumb, preview) => {
  const i = S.items.findIndex(x => x.id === id);
  if (i < 0) return;
  const it = S.items[i];
  it.thumb = it.thumb || thumb; it.preview = it.preview || preview;
  const n = document.querySelector(`.cell[data-i="${i}"] .noimg`);
  if (n) n.outerHTML = `<img src="${esc(it.thumb)}" alt="">`;
  if (S.gallery) S.gallery.galleryItems[i] && Object.assign(S.gallery.galleryItems[i], { src: it.preview, thumb: it.thumb });
};

$('#view').addEventListener('click', e => {
  const c = e.target.closest('.cell');
  if (!c) return;
  const i = +c.dataset.i;
  if (S.selecting) {
    const id = S.items[i].id;
    S.sel.has(id) ? S.sel.delete(id) : S.sel.add(id);
    c.classList.toggle('sel');
    updSel();
  } else openViewer(i);
});

// nhấn giữ để bắt đầu chọn
let pressT = null;
$('#view').addEventListener('pointerdown', e => {
  const c = e.target.closest('.cell');
  if (!c || S.selecting) return;
  pressT = setTimeout(() => { startSelect(); S.sel.add(S.items[+c.dataset.i].id); c.classList.add('sel'); updSel(); pressT = 'fired'; }, 550);
});
['pointerup', 'pointercancel', 'pointermove'].forEach(ev => $('#view').addEventListener(ev, e => {
  if (ev === 'pointermove' && Math.abs(e.movementX) + Math.abs(e.movementY) < 4) return;
  if (pressT && pressT !== 'fired') clearTimeout(pressT);
  if (ev !== 'pointermove' && pressT === 'fired') { setTimeout(() => pressT = null, 50); }
}));
$('#view').addEventListener('click', e => { if (pressT === 'fired') { e.stopImmediatePropagation(); } }, true);
$('#view').addEventListener('contextmenu', e => { if (e.target.closest('.cell')) e.preventDefault(); });

// ---------- chọn nhiều

function startSelect() {
  S.selecting = true; S.sel.clear();
  document.body.classList.add('selecting');
  const t = S.view === 'trash', w = canWrite();
  $('#selbar').hidden = false; $('#fab').hidden = true;
  $('#selbar [data-act=dl]').hidden = t;
  $('#selbar [data-act=move]').hidden = t || !w;
  $('#selbar [data-act=trash]').hidden = t || !w;
  $('#selbar [data-act=restore]').hidden = !t;
  $('#selbar [data-act=purge]').hidden = !t || !isAdmin();
  updSel();
}
function endSelect() {
  if (!S.selecting) return;
  S.selecting = false; S.sel.clear();
  document.body.classList.remove('selecting');
  $('#selbar').hidden = true;
  $('#fab').hidden = !canWrite() || (S.view !== 'album' && S.view !== 'albums');
  document.querySelectorAll('.cell.sel').forEach(c => c.classList.remove('sel'));
}
function updSel() { $('#selCount').textContent = S.sel.size + ' đã chọn'; }

const skippedNote = r => r.skipped ? ` · bỏ qua ${r.skipped} mục của người khác` : '';

$('#selbar').addEventListener('click', async e => {
  const act = e.target.dataset.act;
  if (!act) return;
  const ids = [...S.sel];
  if (act === 'cancel') return endSelect();
  if (act === 'all') { S.items.forEach(i => S.sel.add(i.id)); document.querySelectorAll('.cell').forEach(c => c.classList.add('sel')); return updSel(); }
  if (!ids.length) return toast('Chưa chọn mục nào');
  try {
    if (act === 'dl') {
      if (ids.length === 1) {
        const it = S.items.find(i => i.id === ids[0]);
        location.href = it.download;
        if (it.live) setTimeout(() => location.href = it.live.download, 1200);
      } else { location.href = '/api/zip?ids=' + ids.join(','); toast('Đang tạo file zip…', 4000); }
      return endSelect();
    }
    if (act === 'move') {
      const to = await pickAlbum('Chuyển ' + ids.length + ' mục tới album');
      if (!to) return;
      await post('/api/items/move', { ids, album_id: to });
      toast('Đã chuyển');
    }
    if (act === 'trash') {
      const others = ids.filter(id => { const it = S.items.find(i => i.id === id); return it && !it.can_delete; }).length;
      if (others === ids.length) return toast('Bạn chỉ xóa được ảnh do chính bạn gửi lên', 3500);
      const open = S.group && S.group.open;
      const q = open ? `Xóa hẳn ${ids.length - others} mục? Group này không có thùng rác, xóa là mất luôn.`
        : `Chuyển ${ids.length - others} mục vào thùng rác?${others ? ` (${others} mục của người khác sẽ được giữ lại)` : ''}`;
      if (!await confirm2(q, open ? 'Xóa hẳn' : 'Xóa', true)) return;
      const r = await post('/api/items/trash', { ids });
      toast((r.purged ? `Đã xóa hẳn ${r.purged} mục` : 'Đã chuyển vào thùng rác') + skippedNote(r), 3500);
    }
    if (act === 'restore') { const r = await post('/api/items/restore', { ids }); toast('Đã khôi phục' + skippedNote(r)); }
    if (act === 'purge') {
      if (!await confirm2(`XÓA HẲN ${ids.length} mục khỏi S3? Không khôi phục được.`, 'Xóa hẳn', true)) return;
      const r = await post('/api/items/purge', { ids }); toast('Đã xóa hẳn ' + r.purged + ' mục');
    }
    endSelect(); route();
  } catch (err) { toast(err.message); }
});

// ---------- trình xem (lightGallery)

function caption(it) {
  const e = it.exif || {};
  const bits = [fmtDate(it.taken_at), [e.make, e.model].filter(Boolean).join(' '), it.uploader ? 'gửi bởi ' + it.uploader : ''].filter(Boolean).join(' · ');
  return `<div class="cap"><b>${esc(it.filename)}</b> <span>${human(it.size)}</span><br><small>${esc(bits)}</small></div>`;
}

function slideOf(it) {
  const base = { thumb: it.thumb || PIXEL, downloadUrl: it.download, subHtml: caption(it) };
  if (it.kind === 'video') {
    // khung video theo đúng tỉ lệ của video (mặc định lightGallery là 1280-720, video dọc 9:16 bị thu nhỏ)
    if (it.width > 0 && it.height > 0) base.lgSize = `${it.width}-${it.height}`;
    return Object.assign(base, {
      video: { source: [{ src: it.view, type: 'video/mp4' }], attributes: { preload: 'metadata', controls: true, playsinline: true } },
      poster: it.thumb || '',
    });
  }
  // ảnh: bản xem 2560px (JPEG). Không có thì dùng file gốc (JPEG/PNG; HEIC chỉ Safari xem được)
  // GIF động: dùng file gốc để còn chuyển động (bản xem JPEG chỉ là 1 khung)
  if (/\.gif$/i.test(it.filename) || it.mime === 'image/gif') return Object.assign(base, { src: it.view });
  return Object.assign(base, { src: it.preview || it.view });
}

function openViewer(index) {
  const host = document.createElement('div');
  document.body.appendChild(host);
  const g = lightGallery(host, {
    dynamic: true, dynamicEl: S.items.map(slideOf),
    plugins: [lgZoom, lgThumbnail, lgVideo, lgFullscreen],
    licenseKey: '0000-0000-000-0000',
    download: true, counter: true, closable: true, escKey: true, keyPress: true, loop: false,
    speed: 300, hideBarsDelay: 3000, showZoomInOutIcons: true, actualSize: true,
    thumbnail: true, animateThumb: true, thumbWidth: 80, thumbHeight: '60px', toggleThumb: true,
    autoplayFirstVideo: false, gotoNextSlideOnVideoEnd: false,
    mobileSettings: { controls: false, showCloseIcon: true, download: true, rotate: false },
    strings: { closeGallery: 'Đóng', download: 'Tải file gốc', playVideo: 'Phát' },
  });
  S.gallery = g;
  const outer = () => document.querySelector('.lg-container.lg-show') || document.querySelector('.lg-container');
  host.addEventListener('lgAfterOpen', () => {
    const tb = outer().querySelector('.lg-toolbar');
    tb.insertAdjacentHTML('beforeend',
      '<button type="button" class="lg-icon lg-live" title="Phát Live Photo" hidden>LIVE</button>' +
      '<button type="button" class="lg-icon lg-info" title="Thông tin">ⓘ</button>');
    tb.querySelector('.lg-info').onclick = () => infoSheet(S.items[g.index]);
    tb.querySelector('.lg-live').onclick = () => playLive(g.index);
    updLive(g.index);
  });
  host.addEventListener('lgAfterSlide', e => { updLive(e.detail.index); });
  host.addEventListener('lgAfterClose', () => { g.destroy(); host.remove(); if (S.gallery === g) S.gallery = null; });
  g.openGallery(index);

  function updLive(i) {
    const b = outer() && outer().querySelector('.lg-live');
    if (b) b.hidden = !S.items[i].live;
    if (S.items[i].live) setTimeout(() => attachLive(i), 50);
  }
  function slideEl(i) { return outer().querySelector(`.lg-item:nth-child(${i + 1})`) || outer().querySelector('.lg-current'); }
  function attachLive(i) {
    // nhấn giữ vào ảnh để phát Live Photo (giống app Ảnh)
    const s = slideEl(i);
    if (!s || s.dataset.liveBound) return;
    s.dataset.liveBound = '1';
    let t = null;
    s.addEventListener('pointerdown', () => { t = setTimeout(() => playLive(i, true), 350); });
    ['pointerup', 'pointercancel', 'pointerleave'].forEach(ev => s.addEventListener(ev, () => { clearTimeout(t); stopLive(s); }));
  }
  function stopLive(s) { const v = s && s.querySelector('video.livev'); if (v && v.dataset.hold) v.remove(); }
  function playLive(i, hold) {
    const it = S.items[i], s = slideEl(i);
    if (!it.live || !s) return;
    const img = s.querySelector('.lg-object');
    const wrap = img ? img.parentElement : s;
    wrap.querySelectorAll('video.livev').forEach(v => v.remove());
    const v = document.createElement('video');
    v.className = 'livev'; v.src = it.live.view; v.playsInline = true; v.setAttribute('playsinline', '');
    if (hold) v.dataset.hold = '1';
    if (img) { const r = img.getBoundingClientRect(), pr = wrap.getBoundingClientRect(); Object.assign(v.style, { left: (r.left - pr.left) + 'px', top: (r.top - pr.top) + 'px', width: r.width + 'px', height: r.height + 'px' }); }
    v.onended = () => v.remove();
    v.onerror = () => { v.remove(); toast('Trình duyệt không phát được video Live Photo (HEVC). Tải file về để xem.', 4000); };
    wrap.appendChild(v);
    v.play().catch(() => { v.muted = true; v.play().catch(() => v.remove()); });
  }
}

function infoSheet(it) {
  const e = it.exif || {};
  const row = (k, v) => v ? `<tr><th>${k}</th><td>${v}</td></tr>` : '';
  const exp = e.exposure ? (e.exposure < 1 ? '1/' + Math.round(1 / e.exposure) : e.exposure) + 's' : '';
  const shot = [e.fnumber ? 'f/' + e.fnumber : '', exp, e.iso ? 'ISO ' + e.iso : '', e.focal ? e.focal + 'mm' : '', e.focal35 ? `(${e.focal35}mm FF)` : ''].filter(Boolean).join(' · ');
  const gps = (e.lat != null && e.lon != null)
    ? `<a href="https://www.google.com/maps?q=${e.lat},${e.lon}" target="_blank" rel="noopener">${e.lat}, ${e.lon}</a>${e.alt != null ? ` · ${e.alt} m` : ''}`
    : '<span class="muted">không có</span>';
  const ver = it.verified === 1 ? '✓ khớp (file trên S3 đúng từng byte)' : it.verified === -1 ? '⚠ KHÔNG khớp' : 'đang kiểm…';
  sheet(`<h3>${esc(it.filename)}</h3><table class="info">
    ${row('Người gửi', esc(it.uploader) + (it.mine ? ' <span class="muted">(bạn)</span>' : ''))}
    ${row('Dung lượng', human(it.size))}
    ${row('Kích thước', it.width ? `${it.width} × ${it.height}` : '')}
    ${row('Thời lượng', it.kind === 'video' ? fmtDur(it.duration) : '')}
    ${row('Ngày chụp', esc(fmtDate(it.taken_at)) + (e.offset ? ` <span class="muted">(${esc(e.offset)})</span>` : ''))}
    ${row('Máy', esc([e.make, e.model].filter(Boolean).join(' ')))}
    ${row('Ống kính', esc(e.lens))}
    ${row('Thông số', esc(shot))}
    ${row('Codec', esc(e.codec))}
    ${row('GPS', gps)}
    ${row('Kiểu file', esc(it.mime))}
    ${row(it.live && it.live.embedded ? 'Motion Photo' : 'Live Photo', it.live ? (it.live.embedded ? 'video nhúng trong ảnh' : esc(it.live.filename)) + ' · ' + human(it.live.size) : '')}
    ${row('Kiểm tra', ver)}
    ${row('Upload lúc', esc(fmtDate(it.created_at)))}
    </table>
    <div class="pickList">
      <a class="btn primary" href="${esc(it.download)}">⬇ Tải file gốc</a>
      ${it.live ? `<a class="btn" href="${esc(it.live.download)}">⬇ Tải video ${it.live.embedded ? 'Motion Photo (.mp4)' : 'Live Photo'}</a>` : ''}
      <a class="btn" href="${esc(it.view)}" target="_blank" rel="noopener">Mở file gốc (tab mới)</a>
      <button id="iClose">Đóng</button>
    </div>`, b => { b.querySelector('#iClose').onclick = closeSheet; });
}

// ---------- upload

$('#fab').onclick = async () => {
  if (!canWrite()) return;
  let aid = S.view === 'album' && S.album ? S.album.id : null;
  if (!aid) { aid = await pickAlbum('Tải lên vào album'); if (!aid) return; }
  HEIC.preload(); // nạp sẵn libheif lúc rảnh (không phải Safari)
  const p = $('#picker');
  // Thư viện ảnh: liệt kê cả image/heic để iOS giữ nguyên HEIC (không tự đổi sang JPEG)
  if (localStorage.pickerMode === 'any') p.removeAttribute('accept');
  else p.setAttribute('accept', 'image/*,image/heic,image/heif,video/*,video/quicktime');
  p.dataset.album = aid;
  p.value = '';
  p.click();
  pickWait(true);
};
$('#picker').onchange = e => {
  pickWait(false);
  const files = [...e.target.files];
  if (!files.length) return toast('Không nhận được file nào từ thư viện ảnh. Nếu bạn đã chọn rất nhiều video, hãy thử chọn ít hơn.', 6000);
  UP.add(files, +e.target.dataset.album);
  $('#uploads').hidden = false; $('#uploads').classList.remove('min');
  toast(`Đã nhận ${files.length} file, đang tải lên`);
};
$('#picker').addEventListener('cancel', () => pickWait(false)); // bấm Hủy trong thư viện ảnh (Safari 16.4+, Chrome)

// Điện thoại: sau khi bấm ✓ trong thư viện ảnh, iPhone phải chép từng file ra (có khi chuyển định dạng,
// hoặc tải từ iCloud về trước) rồi trang mới nhận được. Chọn nhiều video lớn có thể mất vài phút mà
// không có dấu hiệu gì, hoặc iOS bỏ cuộc không báo. Hiện thông báo chờ (nằm dưới thư viện ảnh khi
// đang chọn, lộ ra khi thư viện đóng lại), tắt khi nhận được file / bấm Hủy / bấm Đóng.
function pickWait(on) {
  const b = $('#pickwait');
  clearTimeout(pickWait.t);
  if (!on || isDesktop()) { b.hidden = true; return; }
  b.hidden = false;
  pickWait.t = setTimeout(() => { b.hidden = true; }, 15 * 60 * 1000);
}
$('#pickwaitClose').onclick = () => pickWait(false);

// ---------- kéo thả để upload (máy tính): file lẻ hoặc cả thư mục, thả vào bất kỳ đâu trên trang

const MEDIA_EXT = /\.(jpe?g|png|gif|webp|avif|heic|heif|hif|dng|tiff?|bmp|mov|mp4|m4v|3gp|mkv|webm|avi)$/i;
const isMedia = f => !/^\./.test(f.name) && (/^(image|video)\//.test(f.type) || MEDIA_EXT.test(f.name));
const dragHasFiles = e => e.dataTransfer && Array.from(e.dataTransfer.types || []).includes('Files');
const canDrop = () => canWrite() && (S.view === 'album' || S.view === 'albums') && !S.selecting && $('#sheet').hidden;
let dragDepth = 0;

function showDrop(on) {
  const d = $('#drop');
  d.hidden = !on;
  if (on) d.querySelector('b').textContent = S.view === 'album' && S.album
    ? `Thả để tải lên album "${S.album.name}"` : 'Thả để tải lên (chọn album sau)';
}
window.addEventListener('dragenter', e => {
  if (!dragHasFiles(e) || !canDrop()) return;
  e.preventDefault();
  if (dragDepth++ === 0) showDrop(true);
});
window.addEventListener('dragover', e => {
  if (!dragHasFiles(e)) return;
  e.preventDefault(); // không cho trình duyệt mở file khi thả nhầm
  e.dataTransfer.dropEffect = canDrop() ? 'copy' : 'none';
});
window.addEventListener('dragleave', e => {
  if (!dragHasFiles(e) || dragDepth === 0) return;
  if (--dragDepth === 0) showDrop(false);
});
window.addEventListener('drop', e => {
  if (!dragHasFiles(e)) return;
  e.preventDefault();
  dragDepth = 0; showDrop(false);
  if (!canDrop()) return toast(canWrite() ? 'Mở một album rồi thả file vào' : 'Link chỉ xem, không tải lên được');
  // lấy entry NGAY trong sự kiện drop (sau await thì DataTransfer không còn đọc được)
  const entries = Array.from(e.dataTransfer.items || []).map(i => i.webkitGetAsEntry && i.webkitGetAsEntry()).filter(Boolean);
  const plain = Array.from(e.dataTransfer.files || []);
  (async () => {
    const all = entries.length ? await readEntries(entries) : plain;
    const files = all.filter(isMedia);
    if (!files.length) return toast('Không có file ảnh / video');
    if (all.length > files.length) toast(`Bỏ qua ${all.length - files.length} file không phải ảnh / video`, 3500);
    await startUpload(files);
  })().catch(err => toast(err.message));
});

// đọc đệ quy thư mục được thả vào
async function readEntries(entries) {
  const out = [];
  const walk = async ent => {
    if (ent.isFile) { out.push(await new Promise((res, rej) => ent.file(res, rej))); return; }
    if (!ent.isDirectory) return;
    const reader = ent.createReader();
    for (;;) {
      const batch = await new Promise((res, rej) => reader.readEntries(res, rej));
      if (!batch.length) break;
      for (const b of batch) await walk(b);
    }
  };
  for (const ent of entries) await walk(ent).catch(() => {});
  return out;
}

async function startUpload(files) {
  let aid = S.view === 'album' && S.album ? S.album.id : null;
  if (!aid) { aid = await pickAlbum(`Tải ${files.length} file lên album`); if (!aid) return; }
  HEIC.preload();
  UP.add(files, aid);
  $('#uploads').hidden = false; $('#uploads').classList.remove('min');
  toast(`Đang tải lên ${files.length} file`);
}

let renderT = null;
UP.onChange = () => { if (!renderT) renderT = requestAnimationFrame(() => { renderT = null; renderUploads(); }); };
let refreshT = null;
UP.onItemDone = () => {
  clearTimeout(refreshT);
  refreshT = setTimeout(async () => {
    try {
      if (S.view === 'album' && S.album) { const r = await get('/api/items?album=' + S.album.id); if (!S.selecting) { S.items = sortItems(r.items); renderGrid(); } }
      if (S.group) await loadAlbums(S.group.id);
    } catch (e) {}
  }, 800);
};

function renderUploads() {
  const q = UP.queue;
  if (!q.length) { $('#uploads').hidden = true; return; }
  const doneN = q.filter(j => ['xong', 'đã có'].includes(j.status)).length;
  const errN = q.filter(j => j.status === 'lỗi').length;
  const tot = q.reduce((s, j) => s + j.total, 0), sent = q.reduce((s, j) => s + j.sent, 0);
  $('#upSummary').textContent = `${doneN}/${q.length} xong · ${human(sent)} / ${human(tot)}${errN ? ` · ${errN} lỗi` : ''}${UP.busy() ? '' : ' ✓'}`;
  $('#upList').innerHTML = q.map((j, i) => {
    const pct = j.total ? Math.round(j.sent * 100 / j.total) : 100;
    const acts = j.status === 'lỗi' || j.status === 'đã hủy' ? `<button data-up="retry" data-i="${i}">Thử lại</button>`
      : j.status === 'đã có' ? `<button data-up="force" data-i="${i}">Vẫn gửi</button>`
      : (j.status !== 'xong' ? `<button data-up="cancel" data-i="${i}">Hủy</button>` : '');
    return `<div class="up ${j.status === 'lỗi' ? 'err' : ''}">
      <div class="upn">${esc(j.file.name)} <small>${human(j.total)}</small></div>
      <div class="bar"><i style="width:${pct}%"></i></div>
      <div class="ups">${esc(j.status)}${j.status === 'đang gửi' ? ' ' + pct + '%' : ''} ${esc(j.note)} ${acts}</div></div>`;
  }).join('') + (UP.busy() ? '<p class="muted">Giữ màn hình mở cho tới khi xong.</p>' : '<button data-up="clear">Ẩn danh sách</button>');
}
$('#upList').addEventListener('click', e => {
  const b = e.target.closest('[data-up]');
  if (!b) return;
  const j = UP.queue[+b.dataset.i];
  if (b.dataset.up === 'cancel') UP.cancel(j);
  if (b.dataset.up === 'retry') UP.retryJob(j);
  if (b.dataset.up === 'force') UP.forceJob(j);
  if (b.dataset.up === 'clear') { UP.clearDone(); if (!UP.queue.length) $('#uploads').hidden = true; }
});
$('#upHead').onclick = () => $('#uploads').classList.toggle('min');

// ---------- link (admin): theo group, hoặc link quản trị (group 0)

async function showLinks(gid) {
  S.view = 'links'; S.linksGroup = gid;
  let g = null;
  if (gid) { await loadAlbums(gid); g = S.group; }
  setChip(g);
  setTop(gid ? 'Link của group' : 'Link quản trị', gid ? '/g/' + gid : '/', '<button id="lkNew" class="primary">＋ Link mới</button>');
  $('#fab').hidden = true;
  const r = await get('/api/links?group=' + gid);
  const rows = r.links.map(l => `<div class="lk">
      <div><b>${esc(l.name)}</b>${l.name === r.me ? ' <small>(bạn đang dùng)</small>' : ''}</div>
      <div class="muted">${esc(ROLE_TXT[l.role] || l.role)}</div>
      <div class="lkb"><button data-lk="share" data-u="${esc(l.url)}" data-n="${esc(l.name)}">Chia sẻ / sao chép</button>
      ${l.name === r.me ? '' : `<button class="danger" data-lk="del" data-n="${esc(l.name)}">Thu hồi</button>`}</div></div>`).join('');
  $('#view').innerHTML = `<div class="doc">${gid
    ? `<p class="muted">Gửi link cho nhóm <b>${esc(g.name)}</b>. Cả nhóm dùng chung 1 link. Không cần đăng ký: mỗi người tự có một biệt danh ngẫu nhiên (vd. Happy Fox), đổi được bất cứ lúc nào.<br>
       <b>Thành viên</b>: xem, upload, tạo / đổi tên album, chuyển ảnh, chỉ xóa ảnh của mình.<br><b>Chỉ xem</b>: xem và tải về.<br>
       Thu hồi link thì người đang dùng mất quyền ngay.</p>`
    : '<p class="muted">Link quản trị có toàn quyền với mọi group. Chỉ giữ cho bạn.</p>'}
    ${rows || '<p class="empty">Chưa có link.</p>'}</div>`;
  $('#lkNew').onclick = () => newLinkSheet(gid, g);
}

$('#view').addEventListener('click', async e => {
  const b = e.target.closest('[data-lk]');
  if (!b) return;
  if (b.dataset.lk === 'share') return shareLink(b.dataset.n, b.dataset.u);
  if (b.dataset.lk === 'del') {
    if (!await confirm2(`Thu hồi link "${b.dataset.n}"? Người đang dùng link này sẽ mất quyền truy cập.`, 'Thu hồi', true)) return;
    try { await post('/api/links/delete', { name: b.dataset.n }); toast('Đã thu hồi'); showLinks(S.linksGroup); } catch (err) { toast(err.message); }
  }
});

async function shareLink(name, url) {
  if (navigator.share) {
    try { await navigator.share({ title: 'MyPic - ' + name, text: 'Link xem và gửi ảnh:', url }); return; }
    catch (e) { if (e.name === 'AbortError') return; }
  }
  try { await navigator.clipboard.writeText(url); toast('Đã sao chép link'); } catch (e) { prompt2('Sao chép link này', url); }
}

function linkCreated(l) {
  sheet(`<h3>Đã tạo link "${esc(l.name)}"</h3>
    <p class="muted">${esc(ROLE_TXT[l.role] || l.role)}${l.group_name ? ' · group <b>' + esc(l.group_name) + '</b>' : ''}</p>
    <input readonly value="${esc(l.url)}" onclick="this.select()">
    <div class="row"><button id="lkC">Đóng</button><button id="lkS" class="primary">Chia sẻ / sao chép</button></div>`, b => {
    b.querySelector('#lkS').onclick = () => shareLink(l.name, l.url);
    b.querySelector('#lkC').onclick = closeSheet;
  });
}

function newLinkSheet(gid, g) {
  const slug = s => s.trim().replace(/\s+/g, '-');
  sheet(`<h3>Link mới${g ? ' cho group ' + esc(g.name) : ' (quản trị)'}</h3>
    <label>Tên link<input id="lkName" value="${esc(g ? slug(g.name) : '')}" autocomplete="off" placeholder="vd. lop-12a"></label>
    ${gid ? `<label>Quyền<select id="lkRole"><option value="member">${ROLE_TXT.member}</option><option value="viewer">${ROLE_TXT.viewer}</option></select></label>` : ''}
    <div class="row"><button id="lkNo">Hủy</button><button id="lkOk" class="primary">Tạo link</button></div>`, b => {
    const nameIn = b.querySelector('#lkName'), roleIn = b.querySelector('#lkRole');
    if (roleIn && g) roleIn.onchange = () => { nameIn.value = slug(g.name) + (roleIn.value === 'viewer' ? '-xem' : ''); };
    setTimeout(() => nameIn.focus(), 50);
    b.querySelector('#lkNo').onclick = closeSheet;
    b.querySelector('#lkOk').onclick = async () => {
      const name = slug(nameIn.value);
      if (!name) return toast('Nhập tên link');
      closeSheet();
      try {
        const l = await post('/api/links', { name, role: gid ? roleIn.value : 'admin', group_id: gid });
        await showLinks(gid);
        linkCreated(l);
      } catch (err) { toast(err.message); }
    };
  });
}

// ---------- khởi động

(async () => {
  try { S.me = await get('/api/me'); } catch (e) { $('#view').innerHTML = '<p class="empty">Bạn cần mở bằng link được chia sẻ.</p>'; return; }
  if (!isAdmin()) setChip({ name: S.me.group_name, color: S.me.color });
  showMe();
  if (WHO.fresh && !isAdmin()) toast(`Xin chào, ${WHO.name}! Bấm vào tên trên cùng nếu muốn đổi.`, 5000);
  route();
})();
