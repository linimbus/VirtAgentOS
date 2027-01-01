/* VirtAgentOS Web console - dependency-free SPA */
(function () {
  'use strict';

  const state = {
    user: null,
    timers: [],
    reload: null,
    screenshotUrl: null,
    screenshotFor: null,
    screenshotLoading: false,
    serialLog: '',
    pendingISO: null,
  };

  // ---------- VNC console (RFB over WebSocket via virtagent) ----------
  let vncState = null; // { id, name, client }
  let vncModal = null;

  function ensureVncModal() {
    if (vncModal) return;
    vncModal = document.createElement('div');
    vncModal.id = 'vnc-modal';
    vncModal.className = 'vnc-modal';
    vncModal.innerHTML = `
      <div class="vnc-dialog" role="dialog" aria-modal="true" aria-label="VNC 控制台">
        <div class="vnc-head">
          <div class="row" style="gap:8px">
            <strong>VNC 控制台</strong>
            <span id="vnc-vm-name" class="muted small"></span>
            <span id="vnc-status" class="badge badge-stopped">未连接</span>
          </div>
          <div class="actions">
            <button class="btn btn-sm" id="vnc-reconnect" type="button">连接</button>
            <button class="btn btn-sm" id="vnc-disconnect" type="button">断开</button>
            <button class="btn btn-sm" id="vnc-close" type="button">关闭</button>
          </div>
        </div>
        <div class="vnc-stage" id="vnc-stage">
          <canvas id="vnc-canvas" tabindex="0" aria-label="VNC 画面"></canvas>
          <div id="vnc-placeholder" class="vnc-placeholder">未连接</div>
        </div>
        <div class="vnc-foot">
          <button class="btn btn-sm" id="vnc-cad" type="button">Ctrl+Alt+Del</button>
          <button class="btn btn-sm" id="vnc-fullscreen" type="button">全屏</button>
          <span class="small muted" id="vnc-info">点击画面后可直接使用键盘与鼠标（支持右键和滚轮）</span>
        </div>
      </div>`;
    document.body.appendChild(vncModal);
    document.getElementById('vnc-close').onclick = closeVncConsole;
    document.getElementById('vnc-reconnect').onclick = function () { connectVnc(); };
    document.getElementById('vnc-disconnect').onclick = function () {
      if (vncState && vncState.client) vncState.client.disconnect();
    };
    document.getElementById('vnc-cad').onclick = function () {
      if (vncState && vncState.client) vncState.client.sendCtrlAltDel();
    };
    document.getElementById('vnc-fullscreen').onclick = function () {
      const el = document.getElementById('vnc-stage');
      if (!el) return;
      if (document.fullscreenElement) document.exitFullscreen().catch(function () {});
      else if (el.requestFullscreen) el.requestFullscreen().catch(function () {});
    };
    vncModal.addEventListener('mousedown', function (ev) {
      if (ev.target === vncModal) closeVncConsole();
    });
  }

  function setVncStatus(kind, text) {
    const el = document.getElementById('vnc-status');
    if (!el) return;
    const map = {
      idle: ['badge-stopped', '未连接'],
      connecting: ['badge-queued', '连接中'],
      handshake: ['badge-queued', '握手中'],
      ready: ['badge-running', '已连接'],
      closed: ['badge-crashed', '已断开'],
    };
    const m = map[kind] || ['badge-stopped', kind];
    el.className = 'badge ' + m[0];
    el.textContent = text || m[1];
  }

  function connectVnc() {
    if (!vncState || !vncModal) return;
    if (vncState.client) {
      try { vncState.client.disconnect(); } catch (e) { /* ignore */ }
      vncState.client = null;
    }
    const canvas = document.getElementById('vnc-canvas');
    const placeholder = document.getElementById('vnc-placeholder');
    placeholder.style.display = 'grid';
    placeholder.textContent = '正在连接 VNC 控制台…';
    canvas.classList.remove('vnc-ready');
    setVncStatus('connecting');
    const proto = location.protocol === 'https:' ? 'wss:' : 'ws:';
    const url = proto + '//' + location.host + '/api/v1/vms/' + encodeURIComponent(vncState.id) + '/vnc';
    const client = new window.VirtAgentVNC(canvas, url, {
      onState: function (st, detail) {
        if (st === 'ready') {
          setVncStatus('ready', '已连接');
          canvas.classList.add('vnc-ready');
          placeholder.style.display = 'none';
          canvas.focus();
        } else if (st === 'closed') {
          setVncStatus('closed');
          canvas.classList.remove('vnc-ready');
          placeholder.style.display = 'grid';
          placeholder.textContent = detail || 'VNC 连接已断开';
        } else if (st === 'connecting') {
          setVncStatus('connecting');
        } else if (st === 'handshake') {
          setVncStatus('handshake');
        }
      },
      onReady: function (info) {
        const el = document.getElementById('vnc-info');
        if (el) el.textContent = '已连接 ' + info.width + '×' + info.height + ' · 点击画面后可使用键盘与鼠标（支持右键/滚轮）';
      },
    });
    vncState.client = client;
    window.__virtagentVnc = client;
    client.connect();
  }

  function openVncConsole(vmId, vmName) {
    ensureVncModal();
    if (vncState && vncState.client) {
      try { vncState.client.disconnect(); } catch (e) { /* ignore */ }
    }
    vncState = { id: vmId, name: vmName || vmId, client: null };
    document.getElementById('vnc-vm-name').textContent = vncState.name;
    document.getElementById('vnc-info').textContent = '点击画面后可直接使用键盘与鼠标（支持右键和滚轮）';
    document.getElementById('vnc-canvas').classList.remove('vnc-ready');
    const ph = document.getElementById('vnc-placeholder');
    ph.style.display = 'grid';
    ph.textContent = '正在连接 VNC 控制台…';
    setVncStatus('connecting');
    vncModal.classList.add('open');
    document.body.style.overflow = 'hidden';
    connectVnc();
  }
  window.openVncConsole = openVncConsole;

  function closeVncConsole() {
    if (vncState && vncState.client) {
      try { vncState.client.disconnect(); } catch (e) { /* ignore */ }
    }
    vncState = null;
    if (vncModal) vncModal.classList.remove('open');
    document.body.style.overflow = '';
    window.__virtagentVnc = null;
  }

  // ---------- utilities ----------
  function esc(v) {
    return String(v == null ? '' : v)
      .replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;')
      .replace(/"/g, '&quot;').replace(/'/g, '&#39;');
  }
  function fmtTime(s) {
    if (!s) return '-';
    const d = new Date(s);
    if (isNaN(d.getTime())) return String(s);
    return d.toLocaleString('zh-CN', { hour12: false });
  }
  function fmtBytes(n) {
    n = Number(n || 0);
    if (n < 1024) return n + ' B';
    const units = ['KiB', 'MiB', 'GiB', 'TiB'];
    let i = -1;
    do { n /= 1024; i++; } while (n >= 1024 && i < units.length - 1);
    return n.toFixed(1) + ' ' + units[i];
  }
  function fmtRate(n) {
    n = Number(n || 0);
    if (!isFinite(n) || n <= 0) return '0 B/s';
    const units = ['B/s', 'KiB/s', 'MiB/s', 'GiB/s'];
    let i = 0;
    while (n >= 1024 && i < units.length - 1) { n /= 1024; i++; }
    return n.toFixed(i === 0 ? 0 : 1) + ' ' + units[i];
  }
  function fmtFreq(mhz) {
    const v = Number(mhz || 0);
    if (!isFinite(v) || v <= 0) return '—';
    return v >= 1000 ? (v / 1000).toFixed(2) + ' GHz' : v.toFixed(0) + ' MHz';
  }
  function fmtUptime(sec) {
    sec = Number(sec || 0);
    if (!isFinite(sec) || sec <= 0) return '—';
    const d = Math.floor(sec / 86400);
    const h = Math.floor((sec % 86400) / 3600);
    const m = Math.floor((sec % 3600) / 60);
    if (d > 0) return d + ' 天 ' + h + ' 小时';
    if (h > 0) return h + ' 小时 ' + m + ' 分';
    return m + ' 分 ' + Math.floor(sec % 60) + ' 秒';
  }
  function fmtTimeShort(s) {
    const d = new Date(s);
    if (isNaN(d.getTime())) return '';
    return d.toLocaleTimeString('zh-CN', { hour12: false, hour: '2-digit', minute: '2-digit', second: '2-digit' });
  }
  function statusBadge(s) {
    const map = {
      running: '运行中', stopped: '已停止', paused: '已暂停', crashed: '异常退出',
      'shutting-down': '关机中', failed: '失败', unknown: '未知',
      queued: '排队中', succeeded: '成功', cancelled: '已取消',
      ok: '正常', degraded: '降级', error: '错误',
    };
    const cls = String(s || 'unknown').toLowerCase();
    return `<span class="badge badge-${esc(cls)}">${esc(map[cls] || s)}</span>`;
  }
  function toast(msg, kind) {
    const wrap = document.getElementById('toasts');
    if (!wrap) return;
    const el = document.createElement('div');
    el.className = 'toast ' + (kind === 'error' ? 'error' : kind === 'ok' ? 'ok' : '');
    el.textContent = msg;
    wrap.appendChild(el);
    setTimeout(() => el.remove(), kind === 'error' ? 6000 : 3500);
  }
  window.go = function (hash) { location.hash = hash; };
  window.refreshCurrentView = function () { if (state.reload) state.reload(); };
  window.doLogout = async function () {
    try { await api('/auth/logout', { method: 'POST', noRedirect: true }); } catch (e) { /* ignore */ }
    state.user = null;
    location.hash = '#/login';
    renderRoute();
  };

  function clearTimers() {
    state.timers.forEach((t) => clearInterval(t));
    state.timers = [];
    state.reload = null;
  }
  function addTimer(fn, ms) {
    const t = setInterval(fn, ms);
    state.timers.push(t);
    return t;
  }
  async function api(path, opts) {
    opts = opts || {};
    const init = { method: opts.method || 'GET', credentials: 'same-origin', headers: {} };
    if (opts.body !== undefined && opts.body !== null) {
      if (opts.body instanceof FormData) {
        init.body = opts.body;
      } else {
        init.headers['Content-Type'] = 'application/json';
        init.body = JSON.stringify(opts.body);
      }
    }
    let res;
    try {
      res = await fetch('/api/v1' + path, init);
    } catch (e) {
      throw new Error('无法连接管理 API：' + e.message);
    }
    const ct = res.headers.get('content-type') || '';
    let data = null;
    if (ct.includes('application/json')) {
      data = await res.json().catch(() => null);
    }
    if (res.status === 401 && !opts.noRedirect) {
      state.user = null;
      if (location.hash !== '#/login') location.hash = '#/login';
      renderLogin();
      throw new Error((data && data.error && data.error.message) || '未登录或登录已过期');
    }
    if (!res.ok) {
      const msg = (data && data.error && data.error.message) || ('请求失败 (HTTP ' + res.status + ')');
      const err = new Error(msg);
      err.status = res.status;
      err.data = data;
      throw err;
    }
    return data;
  }
  async function pollTask(id, onUpdate) {
    while (true) {
      let t;
      try { t = await api('/tasks/' + encodeURIComponent(id)); }
      catch (e) { if (onUpdate) onUpdate({ status: 'failed', error: e.message, progress: 0 }); throw e; }
      if (onUpdate) onUpdate(t);
      if (['succeeded', 'failed', 'cancelled'].includes(t.status)) return t;
      await new Promise((r) => setTimeout(r, 500));
    }
  }

  // ---------- shell ----------
  const NAV = [
    { key: 'vms', hash: '#/vms', icon: '▣', label: '虚拟机' },
    { key: 'images', hash: '#/images', icon: '◈', label: '镜像' },
    { key: 'files', hash: '#/files', icon: '▤', label: '文件管理' },
    { key: 'network', hash: '#/network', icon: '⇄', label: '网络' },
    { key: 'tasks', hash: '#/tasks', icon: '≡', label: '任务中心' },
    { key: 'schedules', hash: '#/schedules', icon: '◷', label: '定时任务' },
    { key: 'update', hash: '#/update', icon: '⟳', label: '系统更新' },
    { key: 'monitor', hash: '#/monitor', icon: '◉', label: '资源监控' },
    { key: 'system', hash: '#/system', icon: '♥', label: '系统状态' },
  ];
  function renderShell(active, title, content) {
    const app = document.getElementById('app');
    app.innerHTML = `
      <div class="layout">
        <aside class="sidebar">
          <div class="brand">
            <div class="brand-logo">V</div>
            <div>
              <div class="brand-name">VirtAgentOS</div>
              <div class="brand-sub">P0 · 虚拟化底座</div>
            </div>
          </div>
          ${NAV.map((n) => `<button class="nav-item ${n.key === active ? 'active' : ''}" onclick="go('${n.hash}')"><span class="nav-icon">${n.icon}</span><span>${n.label}</span></button>`).join('')}
          <div class="sidebar-foot">
            libvirt + QEMU/KVM<br />Go 管理服务 · 内嵌 Web
          </div>
        </aside>
        <div class="main">
          <header class="topbar">
            <div class="topbar-title">${esc(title)}</div>
            <div class="topbar-right">
              <span class="user-chip">${esc(state.user ? state.user.username : '')} · ${esc(state.user ? state.user.role : '')}</span>
              <button class="btn btn-sm btn-ghost" onclick="doLogout()">退出登录</button>
            </div>
          </header>
          <main class="content">${content}</main>
        </div>
      </div>`;
  }
  function showLoading() {
    document.getElementById('app').innerHTML = '<div class="login-wrap"><div class="muted">正在加载 VirtAgentOS…</div></div>';
  }

  // ---------- login ----------
  function renderLogin() {
    clearTimers();
    document.getElementById('app').innerHTML = `
      <div class="login-wrap">
        <div class="card login-card">
          <div class="login-brand">
            <div class="brand-logo">V</div>
            <div>
              <h1>VirtAgentOS</h1>
              <div class="brand-sub">智能虚拟化管理系统 · P0 控制台</div>
            </div>
          </div>
          <p class="subtitle">登录以管理 KVM 虚拟机、镜像、网络与任务。</p>
          <form id="login-form">
            <div class="field">
              <label>用户名</label>
              <input id="login-user" autocomplete="username" value="admin" required />
            </div>
            <div class="field">
              <label>密码</label>
              <input id="login-pass" type="password" autocomplete="current-password" required />
            </div>
            <div id="login-error" class="form-error" style="display:none;margin-bottom:12px"></div>
            <button class="btn btn-primary" type="submit" id="login-btn">登录</button>
          </form>
          <div class="login-hint">首次启动默认账号 admin / virtagent123，可用环境变量 VIRTAGENT_ADMIN_PASSWORD 修改。</div>
        </div>
      </div>`;
    const form = document.getElementById('login-form');
    form.onsubmit = async (ev) => {
      ev.preventDefault();
      const btn = document.getElementById('login-btn');
      const errEl = document.getElementById('login-error');
      errEl.style.display = 'none';
      btn.disabled = true; btn.textContent = '登录中…';
      try {
        const data = await api('/auth/login', {
          method: 'POST', noRedirect: true,
          body: { username: document.getElementById('login-user').value.trim(), password: document.getElementById('login-pass').value },
        });
        state.user = data.user;
        toast('登录成功', 'ok');
        if (location.hash && location.hash !== '#/login') renderRoute(); else go('#/vms');
      } catch (e) {
        errEl.textContent = e.message; errEl.style.display = 'block';
        btn.disabled = false; btn.textContent = '登录';
      }
    };
  }

  // ---------- VMs ----------
  async function viewVMs() {
    renderShell('vms', '虚拟机', `
      <div class="page-head">
        <div><h1>虚拟机</h1><p>创建、启动、停止和查看 KVM 虚拟机</p></div>
        <div class="actions"><button class="btn btn-primary" onclick="go('#/vms/new')">＋ 创建虚拟机</button></div>
      </div>
      <div id="vm-list"><div class="empty">加载中…</div></div>`);
    const load = async () => {
      const el = document.getElementById('vm-list');
      if (!el) return;
      try {
        const data = await api('/vms');
        const vms = data.vms || [];
        if (!vms.length) {
          el.innerHTML = `<div class="card empty"><div style="font-size:32px;margin-bottom:8px">▣</div>还没有虚拟机<br /><button class="btn btn-primary mt-16" onclick="go('#/vms/new')">创建第一台虚拟机</button></div>`;
          return;
        }
        el.innerHTML = `
          <div class="table-wrap"><table>
            <thead><tr><th>名称</th><th>状态</th><th>配置</th><th>网络</th><th>VNC</th><th>创建时间</th><th class="right">操作</th></tr></thead>
            <tbody>${vms.map((vm) => {
              const active = vm.runtime && vm.runtime.active;
              const id = encodeURIComponent(vm.id);
              return `<tr>
                <td><a href="#/vms/${id}"><strong>${esc(vm.name)}</strong></a>${vm.description ? `<div class="small muted">${esc(vm.description)}</div>` : ''}</td>
                <td>${statusBadge(vm.state)}${vm.lastError ? `<div class="small" style="color:#fca5a5">${esc(vm.lastError)}</div>` : ''}</td>
                <td>${vm.vcpus} vCPU · ${vm.memoryMiB} MiB · ${vm.diskSizeGiB} GiB</td>
                <td>${esc(vm.network)}</td>
                <td>${vm.vncPort ? '<span class="mono">:' + vm.vncPort + '</span>' : '<span class="muted">-</span>'}</td>
                <td class="small muted">${fmtTime(vm.createdAt)}</td>
                <td class="right"><div class="actions" style="justify-content:flex-end">
                  ${active
                    ? `<button class="btn btn-sm" onclick="vmAction('${id}','stop')">关机</button>
                       <button class="btn btn-sm" onclick="vmAction('${id}','force-stop')">强制停止</button>
                       <button class="btn btn-sm" onclick="vmAction('${id}','reboot')">重启</button>`
                    : `<button class="btn btn-sm btn-primary" onclick="vmAction('${id}','start')">启动</button>`}
                  <button class="btn btn-sm" onclick="vmClone('${id}','${esc(vm.name)}')">克隆</button>
                  <button class="btn btn-sm btn-danger" onclick="vmDelete('${id}','${esc(vm.name)}')">删除</button>
                </div></td>
              </tr>`;
            }).join('')}</tbody>
          </table></div>`;
      } catch (e) {
        el.innerHTML = `<div class="card"><div class="form-error">${esc(e.message)}</div></div>`;
      }
    };
    state.reload = load;
    await load();
    addTimer(load, 3000);
  }

  let vmFormCtx = { images: [], nets: [], isos: [], pci: [] };

  function optsHtml(pairs, selected) {
    return pairs.map(([v, label]) => `<option value="${esc(v)}" ${String(v) === String(selected == null ? '' : selected) ? 'selected' : ''}>${esc(label)}</option>`).join('');
  }
  const DISK_FORMATS = [['qcow2', 'qcow2'], ['raw', 'raw']];
  const DISK_BUSES = [['virtio', 'virtio'], ['scsi', 'scsi'], ['sata', 'sata'], ['ide', 'ide'], ['usb', 'usb']];
  const DISK_CACHES = [['', '默认'], ['none', 'none'], ['writeback', 'writeback'], ['writethrough', 'writethrough'], ['unsafe', 'unsafe'], ['directsync', 'directsync']];
  const DISK_IOS = [['', '默认'], ['threads', 'threads'], ['native', 'native'], ['io_uring', 'io_uring']];
  const DISK_DISCARDS = [['ignore', 'ignore'], ['unmap', 'unmap']];
  const NIC_MODELS = [['virtio', 'virtio'], ['e1000', 'e1000'], ['e1000e', 'e1000e'], ['vmxnet3', 'vmxnet3'], ['rtl8139', 'rtl8139']];

  function diskImageOpts(selected) {
    let html = `<option value="">无（空白磁盘）</option>`;
    const known = new Set(['']);
    vmFormCtx.images.forEach((im) => {
      known.add(im.id);
      html += `<option value="${esc(im.id)}" ${im.id === selected ? 'selected' : ''}>${esc(im.name)}（虚拟 ${fmtBytes(im.virtualSizeBytes)}）</option>`;
    });
    if (selected && !known.has(selected)) html += `<option value="${esc(selected)}" selected>当前镜像 ${esc(selected)}</option>`;
    return html;
  }
  function vmDiskRowHtml(d, isEdit, allowRemove) {
    d = d || {};
    const path = d.path || '';
    return `<div class="vm-row vm-disk-row">
      <input type="hidden" class="d-path" value="${esc(path)}" />
      <div class="field"><label>容量 (GiB)</label><input class="d-size" type="number" min="1" max="65536" value="${esc(d.sizeGiB || 5)}" required /></div>
      <div class="field"><label>格式</label><select class="d-format" ${path ? 'disabled' : ''}>${optsHtml(DISK_FORMATS, d.format || 'qcow2')}</select></div>
      <div class="field"><label>总线</label><select class="d-bus">${optsHtml(DISK_BUSES, d.bus || 'virtio')}</select></div>
      <div class="field"><label>缓存</label><select class="d-cache">${optsHtml(DISK_CACHES, d.cache || '')}</select></div>
      <div class="field"><label>IO</label><select class="d-io">${optsHtml(DISK_IOS, d.io || '')}</select></div>
      <div class="field"><label>Discard</label><select class="d-discard">${optsHtml(DISK_DISCARDS, d.discard || 'ignore')}</select></div>
      <div class="field"><label>基础镜像</label><select class="d-image">${diskImageOpts(d.imageId || '')}</select></div>
      <div class="field"><label class="check-row"><input class="d-readonly" type="checkbox" ${d.readonly ? 'checked' : ''} /> <span>只读</span></label></div>
      ${path ? `<div class="small muted mono vm-row-path">${esc(path)}</div>` : ''}
      ${allowRemove ? `<div class="field"><button type="button" class="btn btn-sm btn-danger" onclick="this.closest('.vm-disk-row').remove()">移除</button></div>` : ''}
    </div>`;
  }
  function vmNICRowHtml(n, isEdit, allowRemove) {
    n = n || {};
    const mac = n.mac || '';
    const netOpts = vmFormCtx.nets.length ? vmFormCtx.nets : [{ name: 'va-br0' }];
    return `<div class="vm-row vm-nic-row">
      <div class="field"><label>网络</label><select class="n-network">${netOpts.map((b) => `<option value="${esc(b.name)}" ${(n.network || '') === b.name ? 'selected' : ''}>${esc(b.name)}${b.cidr ? ' · ' + esc(b.cidr) : ''}</option>`).join('')}</select></div>
      <div class="field"><label>网卡型号</label><select class="n-model">${optsHtml(NIC_MODELS, n.model || 'virtio')}</select></div>
      <div class="field"><label>MAC 地址</label><input class="n-mac" value="${esc(mac)}" placeholder="留空自动生成" ${mac ? 'readonly' : ''} /></div>
      ${allowRemove ? `<div class="field"><button type="button" class="btn btn-sm btn-danger" onclick="this.closest('.vm-nic-row').remove()">移除</button></div>` : ''}
    </div>`;
  }

  async function viewVMForm(vmId) {
    let existing = null;
    let images = [], nets = [], isos = [], pciDevices = [];
    let pciMeta = { iommuEnabled: false, vfioAvailable: false };
    try {
      const tasks = [
        api('/images'), api('/networks'), api('/isos'),
        api('/pci').catch(() => ({ devices: [], iommuEnabled: false, vfioAvailable: false })),
      ];
      if (vmId) tasks.push(api('/vms/' + encodeURIComponent(vmId)));
      const [imgData, netData, isoData, pciData, vmData] = await Promise.all(tasks);
      images = imgData.images || [];
      nets = (netData.bridges || []).filter((b) => b.managed);
      isos = isoData.isos || [];
      pciDevices = pciData.devices || [];
      pciMeta = { iommuEnabled: !!pciData.iommuEnabled, vfioAvailable: !!pciData.vfioAvailable };
      existing = vmData || null;
    } catch (e) {
      renderShell('vms', vmId ? '编辑虚拟机' : '创建虚拟机', `<div class="card"><div class="form-error">${esc(e.message)}</div></div>`);
      return;
    }
    vmFormCtx = { images, nets, isos, pci: pciDevices };
    const isEdit = !!existing;
    if (isEdit) {
      if (!existing.disks || !existing.disks.length) existing.disks = [{ path: existing.diskPath, sizeGiB: existing.diskSizeGiB || 5, format: 'qcow2', bus: 'virtio', discard: 'ignore', imageId: existing.imageId || '' }];
      if (!existing.nics || !existing.nics.length) existing.nics = [{ network: existing.network || 'va-br0', model: 'virtio', mac: existing.mac || '' }];
    }
    const netOpts = nets.length ? nets : [{ name: (existing && existing.network) || 'va-br0' }];
    const wantedISO = (existing && existing.isoPath) || state.pendingISO || '';
    if (!isEdit) state.pendingISO = null;
    const primaryDisk = isEdit ? existing.disks[0] : {};
    const primaryNic = isEdit ? existing.nics[0] : {};
    const extraDisks = isEdit ? existing.disks.slice(1) : [];
    const extraNics = isEdit ? existing.nics.slice(1) : [];
    const ci = (existing && existing.cloudInit) || {};
    const existingPCI = new Set((existing && existing.pciDevices) || []);
    const pciHtml = pciDevices.length
      ? `<div class="pci-list">${pciDevices.map((d) => `<label class="pci-item">
          <input type="checkbox" name="f-pci" value="${esc(d.address)}" ${existingPCI.has(d.address) ? 'checked' : ''} />
          <span><strong class="mono">${esc(d.address)}</strong> · ${esc(d.className || 'PCI device')}
            <span class="small muted">${d.vendorName ? ' · ' + esc(d.vendorName) : ''} (${esc(d.vendorId || '')}:${esc(d.deviceId || '')})${d.driver ? ' · 驱动 ' + esc(d.driver) : ''}${d.iommuGroup ? ' · IOMMU 组 ' + d.iommuGroup : ''}${d.bootVga ? ' · 主显示 GPU' : ''}</span>
          </span>
        </label>`).join('')}</div>`
      : '<div class="small muted pci-empty">未检测到可直通的 PCIe 设备（宿主机需暴露 /sys/bus/pci/devices）</div>';
    const title = isEdit ? '编辑虚拟机' : '创建虚拟机';
    const pciSelected = (existing && existing.pciDevices) || [];
    const usbText = ((existing && existing.usbDevices) || []).map((u) => `${u.vendorId}:${u.productId}`).join(', ');
    const isoOpts = [`<option value="">不使用 ISO（从硬盘启动）</option>`].concat(
      isos.map((iso) => `<option value="${esc(iso.path)}" ${wantedISO === iso.path ? 'selected' : ''}>${esc(iso.name)}（${fmtBytes(iso.size)}）</option>`)
    );
    if (wantedISO && !isos.some((x) => x.path === wantedISO)) isoOpts.push(`<option value="${esc(wantedISO)}" selected>当前 ISO ${esc(wantedISO)}</option>`);

    renderShell('vms', title, `
      <div class="page-head">
        <div><h1>${title}</h1><p>${isEdit ? '修改虚拟机配置（运行中仅支持描述、自动启动、内存 balloon 与磁盘扩容，其余修改需先关机）' : '配置 CPU、内存、固件、多磁盘、多网卡、cloud-init、显示/外设与 PCIe 直通，提交后由异步任务完成创建'}</p></div>
        <div class="actions"><button class="btn" onclick="go('${isEdit ? '#/vms/' + encodeURIComponent(existing.id) : '#/vms'}')">返回</button></div>
      </div>
      <div class="card" style="max-width:1100px">
        <form id="create-form">
          <div class="form-section-title">基本信息</div>
          <div class="form-grid">
            <div class="field">
              <label>名称 *</label>
              <input id="f-name" placeholder="如 demo-vm" required pattern="[A-Za-z0-9][A-Za-z0-9_.-]{0,62}" value="${esc(existing ? existing.name : '')}" ${isEdit ? 'readonly' : ''} />
              <span class="hint">字母或数字开头，可含 _ . -，最长 63 字符</span>
            </div>
            <div class="field">
              <label>描述</label>
              <input id="f-desc" placeholder="可选" value="${esc(existing ? (existing.description || '') : '')}" />
            </div>
            <div class="field">
              <label>vCPU *</label>
              <input id="f-vcpu" type="number" min="1" max="64" value="${existing ? existing.vcpus : 1}" required />
              <span class="hint">${existing && existing.state === 'running' ? '运行中不能修改 vCPU' : ''}</span>
            </div>
            <div class="field">
              <label>内存 (MiB) *</label>
              <input id="f-mem" type="number" min="128" step="64" value="${existing ? existing.memoryMiB : 512}" required />
            </div>
            <div class="field">
              <label>最大内存 (MiB，balloon 上限)</label>
              <input id="f-max-mem" type="number" min="128" step="64" value="${existing ? (existing.maxMemoryMiB || existing.memoryMiB) : 512}" />
              <span class="hint">大于当前内存时启用 virtio balloon 热调整；运行中只能在不超过该上限内调整当前内存。</span>
            </div>
            <div class="field">
              <label>固件</label>
              <select id="f-firmware">${optsHtml([['bios', 'BIOS (SeaBIOS)'], ['uefi', 'UEFI (OVMF pflash + NVRAM)']], existing ? (existing.firmware || 'bios') : 'bios')}</select>
            </div>
            <div class="field">
              <label class="check-row"><input id="f-autostart" type="checkbox" ${existing && existing.autoStart ? 'checked' : ''} /> <span>宿主机/服务启动时自动开机</span></label>
            </div>
            <div class="field">
              <label class="check-row"><input id="f-boot-menu" type="checkbox" ${existing && existing.bootMenu ? 'checked' : ''} /> <span>启用启动菜单 (bootmenu)</span></label>
            </div>
            <div class="field field-full">
              <label>引导顺序（可选，逗号分隔）</label>
              <input id="f-boot-order" placeholder="留空自动（如 hd,cdrom,network 或 cdrom,hd）" value="${esc(existing && existing.bootOrder ? existing.bootOrder.join(',') : '')}" />
              <span class="hint">可选 hd、cdrom、network、fd；留空时默认硬盘优先，挂载首次 ISO 时首次启动光驱优先。</span>
            </div>
            <div class="field field-full">
              <label>首次启动 ISO 镜像（可选）</label>
              <select id="f-iso">${isoOpts.join('')}</select>
              <span class="hint">ISO 文件需位于 <span class="mono">/data</span> 目录（可在 <a href="#/files">文件管理</a> 上传）。</span>
            </div>
          </div>

          <div class="form-section-title">CPU 型号与拓扑</div>
          <div class="form-grid">
            <div class="field">
              <label>CPU 模式</label>
              <select id="f-cpu-mode">${optsHtml([['', '默认（KVM=host-passthrough / TCG 默认）'], ['host-passthrough', 'host-passthrough'], ['host-model', 'host-model'], ['maximum', 'maximum'], ['custom', 'custom']], existing ? (existing.cpuMode || '') : '')}</select>
            </div>
            <div class="field">
              <label>CPU 型号</label>
              <input id="f-cpu-model" placeholder="custom 模式必填，如 qemu64 / Skylake-Server" value="${esc(existing ? (existing.cpuModel || '') : '')}" />
            </div>
            <div class="field"><label>Sockets</label><input id="f-cpu-sockets" type="number" min="1" max="128" value="${existing && existing.cpuSockets ? existing.cpuSockets : ''}" placeholder="0=不指定拓扑" /></div>
            <div class="field"><label>Cores</label><input id="f-cpu-cores" type="number" min="1" max="128" value="${existing && existing.cpuCores ? existing.cpuCores : ''}" placeholder="0=不指定拓扑" /></div>
            <div class="field"><label>Threads</label><input id="f-cpu-threads" type="number" min="1" max="128" value="${existing && existing.cpuThreads ? existing.cpuThreads : ''}" placeholder="0=不指定拓扑" /></div>
            <div class="field field-full"><span class="hint">填写拓扑时 sockets × cores × threads 必须等于 vCPU 数量；留空表示不生成 topology。</span></div>
          </div>

          <div class="form-section-title">磁盘（多磁盘、总线/缓存/IO）</div>
          <div class="form-grid">
            <div class="field">
              <label>主磁盘容量 (GiB) *</label>
              <input id="f-disk" type="number" min="1" max="65536" value="${esc((primaryDisk && primaryDisk.sizeGiB) || 5)}" required />
              <span class="hint">基于镜像时不能小于镜像虚拟容量；编辑时只能扩容不能缩容</span>
            </div>
            <div class="field">
              <label>主磁盘基础镜像</label>
              <select id="f-image">${diskImageOpts((primaryDisk && primaryDisk.imageId) || (existing && existing.imageId) || '')}</select>
            </div>
            <div class="field">
              <label>主磁盘格式</label>
              <select id="f-disk-format" ${isEdit ? 'disabled' : ''}>${optsHtml(DISK_FORMATS, (primaryDisk && primaryDisk.format) || 'qcow2')}</select>
            </div>
            <div class="field">
              <label>主磁盘总线</label>
              <select id="f-disk-bus">${optsHtml(DISK_BUSES, (primaryDisk && primaryDisk.bus) || 'virtio')}</select>
            </div>
            <div class="field">
              <label>缓存模式 (cache)</label>
              <select id="f-disk-cache">${optsHtml(DISK_CACHES, (primaryDisk && primaryDisk.cache) || '')}</select>
            </div>
            <div class="field">
              <label>IO 模式</label>
              <select id="f-disk-io">${optsHtml(DISK_IOS, (primaryDisk && primaryDisk.io) || '')}</select>
            </div>
            <div class="field">
              <label>Discard</label>
              <select id="f-disk-discard">${optsHtml(DISK_DISCARDS, (primaryDisk && primaryDisk.discard) || 'ignore')}</select>
            </div>
            <div class="field">
              <label class="check-row"><input id="f-disk-readonly" type="checkbox" ${primaryDisk && primaryDisk.readonly ? 'checked' : ''} /> <span>主磁盘只读</span></label>
            </div>
            <input id="f-disk-path" type="hidden" value="${esc((primaryDisk && primaryDisk.path) || '')}" />
            <div class="field field-full">
              <div class="row"><label>附加磁盘</label><span class="spacer"></span><button type="button" class="btn btn-sm" onclick="vmAddDiskRow()">＋ 添加磁盘</button></div>
              <div id="extra-disks">${extraDisks.map((d) => vmDiskRowHtml(d, true, true)).join('')}</div>
              <span class="hint">可添加多块磁盘，支持 virtio/scsi/sata/ide/usb 总线、qcow2/raw 格式、cache/io/discard 与只读选项。</span>
            </div>
          </div>

          <div class="form-section-title">网络（多网卡、型号/MAC）</div>
          <div class="form-grid">
            <div class="field">
              <label>主网卡桥接网络</label>
              <select id="f-net">${netOpts.map((b) => `<option value="${esc(b.name)}" ${(primaryNic && primaryNic.network) === b.name ? 'selected' : ''}>${esc(b.name)}${b.cidr ? ' · ' + esc(b.cidr) : ''}</option>`).join('')}</select>
            </div>
            <div class="field">
              <label>主网卡型号</label>
              <select id="f-nic-model">${optsHtml(NIC_MODELS, (primaryNic && primaryNic.model) || 'virtio')}</select>
            </div>
            <div class="field">
              <label>主网卡 MAC</label>
              <input id="f-nic-mac" placeholder="留空自动生成" value="${esc((primaryNic && primaryNic.mac) || '')}" ${isEdit && primaryNic && primaryNic.mac ? 'readonly' : ''} />
            </div>
            <div class="field field-full">
              <div class="row"><label>附加网卡</label><span class="spacer"></span><button type="button" class="btn btn-sm" onclick="vmAddNicRow()">＋ 添加网卡</button></div>
              <div id="extra-nics">${extraNics.map((n) => vmNICRowHtml(n, true, true)).join('')}</div>
              <span class="hint">每张网卡自动分配独立 tap/MAC（也可指定 MAC），支持 virtio/e1000/e1000e/vmxnet3/rtl8139。</span>
            </div>
          </div>

          <div class="form-section-title">显示 / VNC / 视频</div>
          <div class="form-grid">
            <div class="field"><label>VNC 监听地址</label><input id="f-vnc-listen" value="${esc(existing ? (existing.vncListen || '127.0.0.1') : '127.0.0.1')}" placeholder="127.0.0.1" /></div>
            <div class="field"><label>VNC 固定端口 (5900-65535，0 自动)</label><input id="f-vnc-port" type="number" min="0" max="65535" value="${existing ? (existing.vncStaticPort || 0) : 0}" /></div>
            <div class="field"><label>VNC 密码（最多 8 字符）</label><input id="f-vnc-password" type="password" maxlength="8" autocomplete="new-password" placeholder="${existing && existing.vncPasswordSet ? '已设置，留空保持不变' : '可选'}" /></div>
            ${isEdit && existing && existing.vncPasswordSet ? '<div class="field"><label class="check-row"><input id="f-clear-vnc-password" type="checkbox" /> <span>清除已设置的后端 VNC 密码</span></label></div>' : ''}
            <div class="field"><label>显卡型号</label><select id="f-video-model">${optsHtml([['virtio', 'virtio'], ['qxl', 'qxl'], ['vga', 'vga'], ['cirrus', 'cirrus'], ['bochs', 'bochs'], ['none', 'none（无显卡）']], existing ? (existing.videoModel || 'virtio') : 'virtio')}</select></div>
            <div class="field"><label>显存 (KiB，0 默认；QXL/VGA 等生效)</label><input id="f-video-memory" type="number" min="0" max="1048576" value="${existing ? (existing.videoMemoryKB || 0) : 0}" /></div>
            <div class="field"><label>显示器数量</label><input id="f-video-heads" type="number" min="1" max="16" value="${existing ? (existing.videoHeads || 1) : 1}" /></div>
          </div>

          <div class="form-section-title">USB / 输入设备</div>
          <div class="form-grid">
            <div class="field"><label class="check-row"><input id="f-usb-enabled" type="checkbox" ${existing && existing.usbEnabled ? 'checked' : ''} /> <span>启用 USB 控制器 (qemu-xhci)</span></label></div>
            <div class="field"><label class="check-row"><input id="f-tablet" type="checkbox" ${existing && existing.inputTablet ? 'checked' : ''} /> <span>启用 USB tablet 绝对指针</span></label></div>
            <div class="field field-full"><label>USB 透传设备（可选，vendor:product 逗号分隔，如 046d:c52b）</label><input id="f-usb-devices" value="${esc(usbText)}" placeholder="046d:c52b, 0781:5581" /></div>
          </div>

          <div class="form-section-title">cloud-init (NoCloud seed ISO)</div>
          <div class="form-grid">
            <div class="field field-full"><label class="check-row"><input id="f-ci-enabled" type="checkbox" ${ci && ci.enabled ? 'checked' : ''} /> <span>启用 cloud-init（生成 CIDATA seed.iso 并挂载为第二光驱，需 guest 内已安装 cloud-init）</span></label></div>
            <div class="field"><label>主机名</label><input id="f-ci-hostname" placeholder="留空使用虚拟机名称" value="${esc((ci && ci.hostname) || '')}" /></div>
            <div class="field"><label>用户名</label><input id="f-ci-user" value="${esc((ci && ci.username) || 'root')}" /></div>
            <div class="field"><label>密码</label><input id="f-ci-password" type="password" autocomplete="new-password" placeholder="${ci && ci.passwordSet ? '已设置，留空保持不变' : '可选'}" /></div>
            ${isEdit && ci && ci.passwordSet ? '<div class="field"><label class="check-row"><input id="f-ci-clear-password" type="checkbox" /> <span>清除已保存的 cloud-init 密码</span></label></div>' : ''}
            <div class="field field-full"><label>SSH 公钥（每行一条）</label><textarea id="f-ci-keys" rows="3" placeholder="ssh-ed25519 AAAA... user@host">${esc(((ci && ci.sshKeys) || []).join('\n'))}</textarea></div>
          </div>

          <div class="field field-full" id="pci-section" style="margin-top:14px">
            <label>PCIe 设备直通（可选，多选）</label>
            <div class="small muted mb-8">宿主机 IOMMU:
              <span class="badge ${pciMeta.iommuEnabled ? 'badge-running' : 'badge-warning'}">${pciMeta.iommuEnabled ? '已检测到' : '未检测到'}</span>
              · VFIO: <span class="badge ${pciMeta.vfioAvailable ? 'badge-running' : 'badge-warning'}">${pciMeta.vfioAvailable ? '可用' : '不可用'}</span>
            </div>
            ${pciHtml}
            <span class="hint">可绑定 GPU、网卡、NVMe/SSD 等 PCI/PCIe 设备；需宿主机开启 IOMMU（Intel VT-d / AMD-Vi）并启用 VFIO。同一设备不能同时分配给多台虚拟机。</span>
          </div>

          <div id="create-error" class="form-error mt-16" style="display:none"></div>
          <div id="create-progress" class="mt-16" style="display:none">
            <div class="row"><span class="small muted" id="create-progress-msg">准备中…</span><span class="spacer"></span><span class="small mono" id="create-progress-pct">0%</span></div>
            <div class="progress mt-8"><div id="create-progress-bar" style="width:0%"></div></div>
            <ul class="step-list mt-8" id="create-steps"></ul>
          </div>
          <div class="actions mt-16">
            <button class="btn btn-primary" type="submit" id="create-btn">${isEdit ? '保存配置' : '创建虚拟机'}</button>
            <button class="btn" type="button" onclick="go('${isEdit ? '#/vms/' + encodeURIComponent(existing.id) : '#/vms'}')">取消</button>
          </div>
        </form>
      </div>`);

    window.vmAddDiskRow = function () {
      const el = document.getElementById('extra-disks');
      if (el) el.insertAdjacentHTML('beforeend', vmDiskRowHtml({ sizeGiB: 5, format: 'qcow2', bus: 'virtio', discard: 'ignore' }, false, true));
    };
    window.vmAddNicRow = function () {
      const el = document.getElementById('extra-nics');
      if (el) el.insertAdjacentHTML('beforeend', vmNICRowHtml({ model: 'virtio' }, false, true));
    };

    function collectDisks() {
      const disks = [];
      const primary = {
        path: document.getElementById('f-disk-path').value,
        sizeGiB: parseInt(document.getElementById('f-disk').value, 10),
        format: document.getElementById('f-disk-format').value || 'qcow2',
        bus: document.getElementById('f-disk-bus').value || 'virtio',
        cache: document.getElementById('f-disk-cache').value,
        io: document.getElementById('f-disk-io').value,
        discard: document.getElementById('f-disk-discard').value || 'ignore',
        readonly: document.getElementById('f-disk-readonly').checked,
        imageId: document.getElementById('f-image').value,
      };
      disks.push(primary);
      document.querySelectorAll('#extra-disks .vm-disk-row').forEach((row) => {
        disks.push({
          path: row.querySelector('.d-path').value,
          sizeGiB: parseInt(row.querySelector('.d-size').value, 10),
          format: row.querySelector('.d-format').value || 'qcow2',
          bus: row.querySelector('.d-bus').value || 'virtio',
          cache: row.querySelector('.d-cache').value,
          io: row.querySelector('.d-io').value,
          discard: row.querySelector('.d-discard').value || 'ignore',
          readonly: row.querySelector('.d-readonly').checked,
          imageId: row.querySelector('.d-image').value,
        });
      });
      return disks;
    }
    function collectNICs() {
      const nics = [{
        network: document.getElementById('f-net').value,
        model: document.getElementById('f-nic-model').value || 'virtio',
        mac: document.getElementById('f-nic-mac').value.trim().toLowerCase(),
      }];
      document.querySelectorAll('#extra-nics .vm-nic-row').forEach((row) => {
        nics.push({
          network: row.querySelector('.n-network').value,
          model: row.querySelector('.n-model').value || 'virtio',
          mac: row.querySelector('.n-mac').value.trim().toLowerCase(),
        });
      });
      return nics;
    }
    function collectUSB() {
      const raw = document.getElementById('f-usb-devices').value.trim();
      if (!raw) return [];
      return raw.split(/[\s,;]+/).filter(Boolean).map((p) => {
        const kv = p.split(':');
        return { vendorId: kv[0] || '', productId: kv[1] || '' };
      });
    }
    function collectCloudInit() {
      const enabled = document.getElementById('f-ci-enabled').checked;
      const ciObj = {
        enabled,
        hostname: document.getElementById('f-ci-hostname').value.trim(),
        username: document.getElementById('f-ci-user').value.trim(),
        password: document.getElementById('f-ci-password').value,
        sshKeys: document.getElementById('f-ci-keys').value.split('\n').map((s) => s.trim()).filter(Boolean),
      };
      return ciObj;
    }

    document.getElementById('create-form').onsubmit = async (ev) => {
      ev.preventDefault();
      const errEl = document.getElementById('create-error');
      const prog = document.getElementById('create-progress');
      const btn = document.getElementById('create-btn');
      errEl.style.display = 'none';
      const disks = collectDisks();
      const nics = collectNICs();
      const bootOrder = document.getElementById('f-boot-order').value.trim()
        ? document.getElementById('f-boot-order').value.split(',').map((s) => s.trim().toLowerCase()).filter(Boolean)
        : [];
      const ciObj = collectCloudInit();
      const vncPw = document.getElementById('f-vnc-password').value;
      const common = {
        description: document.getElementById('f-desc').value.trim(),
        vcpus: parseInt(document.getElementById('f-vcpu').value, 10),
        memoryMiB: parseInt(document.getElementById('f-mem').value, 10),
        maxMemoryMiB: parseInt(document.getElementById('f-max-mem').value, 10) || parseInt(document.getElementById('f-mem').value, 10),
        firmware: document.getElementById('f-firmware').value,
        cpuMode: document.getElementById('f-cpu-mode').value,
        cpuModel: document.getElementById('f-cpu-model').value.trim(),
        cpuSockets: parseInt(document.getElementById('f-cpu-sockets').value, 10) || 0,
        cpuCores: parseInt(document.getElementById('f-cpu-cores').value, 10) || 0,
        cpuThreads: parseInt(document.getElementById('f-cpu-threads').value, 10) || 0,
        bootOrder,
        bootMenu: document.getElementById('f-boot-menu').checked,
        autoStart: document.getElementById('f-autostart').checked,
        isoPath: document.getElementById('f-iso').value,
        pciDevices: Array.from(document.querySelectorAll('input[name="f-pci"]:checked')).map((el) => el.value),
        disks,
        nics,
        vncListen: document.getElementById('f-vnc-listen').value.trim(),
        vncStaticPort: parseInt(document.getElementById('f-vnc-port').value, 10) || 0,
        videoModel: document.getElementById('f-video-model').value,
        videoMemoryKB: parseInt(document.getElementById('f-video-memory').value, 10) || 0,
        videoHeads: parseInt(document.getElementById('f-video-heads').value, 10) || 1,
        usbEnabled: document.getElementById('f-usb-enabled').checked,
        inputTablet: document.getElementById('f-tablet').checked,
        usbDevices: collectUSB(),
      };
      btn.disabled = true;
      try {
        if (!isEdit) {
          const req = Object.assign({
            name: document.getElementById('f-name').value.trim(),
            diskSizeGiB: disks[0] ? disks[0].sizeGiB : 5,
            imageId: disks[0] ? disks[0].imageId : '',
            network: nics[0] ? nics[0].network : '',
          }, common);
          if (vncPw) req.vncPassword = vncPw;
          if (ciObj.enabled) req.cloudInit = ciObj;
          prog.style.display = 'block';
          const resp = await api('/vms', { method: 'POST', body: req });
          const task = await pollTask(resp.taskId, (t) => {
            document.getElementById('create-progress-msg').textContent = t.message || t.status;
            document.getElementById('create-progress-pct').textContent = (t.progress || 0) + '%';
            document.getElementById('create-progress-bar').style.width = (t.progress || 0) + '%';
            document.getElementById('create-steps').innerHTML = (t.steps || []).slice(-6).map((s) => `<li>[${esc(s.status)}] ${esc(s.message || s.name)}</li>`).join('');
          });
          if (task.status !== 'succeeded') throw new Error(task.error || '创建失败');
          const vm = task.result || {};
          toast('虚拟机 ' + (vm.name || req.name) + ' 创建成功', 'ok');
          state.screenshotUrl = null; state.screenshotFor = null;
          go('#/vms/' + encodeURIComponent(vm.id || resp.taskId));
        } else {
          const req = Object.assign({}, common);
          if (vncPw) req.vncPassword = vncPw;
          if (document.getElementById('f-clear-vnc-password') && document.getElementById('f-clear-vnc-password').checked) req.clearVncPassword = true;
          if (document.getElementById('f-ci-clear-password') && document.getElementById('f-ci-clear-password').checked) req.clearCloudInitPassword = true;
          if (ciObj.enabled || (existing && existing.cloudInit)) req.cloudInit = ciObj;
          const vm = await api('/vms/' + encodeURIComponent(existing.id), { method: 'PUT', body: req });
          toast('虚拟机配置已更新', 'ok');
          state.screenshotUrl = null; state.screenshotFor = null;
          go('#/vms/' + encodeURIComponent(vm.id));
        }
      } catch (e) {
        errEl.textContent = e.message; errEl.style.display = 'block';
        btn.disabled = false;
      }
    };
  }

  async function viewVMCreate() { return viewVMForm(null); }
  async function viewVMEdit(vmId) { return viewVMForm(vmId); }

  window.vmSnapshotCreate = async function (id) {
    const nameEl = document.getElementById('vm-snap-name');
    const descEl = document.getElementById('vm-snap-desc');
    const name = (nameEl && nameEl.value || '').trim();
    if (!name) { toast('请输入快照名称', 'error'); return; }
    try {
      await api('/vms/' + encodeURIComponent(id) + '/snapshots', { method: 'POST', body: { name, description: (descEl && descEl.value || '').trim() } });
      toast('快照 ' + name + ' 已创建', 'ok');
      if (nameEl) nameEl.value = '';
      if (descEl) descEl.value = '';
      if (state.reload) await state.reload();
    } catch (e) { toast(e.message, 'error'); }
  };
  window.vmSnapshotRevert = async function (id, name) {
    if (!confirm('确认将虚拟机恢复到快照「' + name + '」？当前磁盘状态将被覆盖。')) return;
    try {
      await api('/vms/' + encodeURIComponent(id) + '/snapshots/' + encodeURIComponent(name) + '/revert', { method: 'POST' });
      toast('已恢复到快照 ' + name, 'ok');
      if (state.reload) await state.reload();
    } catch (e) { toast(e.message, 'error'); }
  };
  window.vmSnapshotDelete = async function (id, name) {
    if (!confirm('确认删除快照「' + name + '」？')) return;
    try {
      await api('/vms/' + encodeURIComponent(id) + '/snapshots/' + encodeURIComponent(name), { method: 'DELETE' });
      toast('快照 ' + name + ' 已删除', 'ok');
      if (state.reload) await state.reload();
    } catch (e) { toast(e.message, 'error'); }
  };

  async function vmAction(id, action) {
    const labels = { start: '启动', stop: '关机', 'force-stop': '强制停止', reboot: '重启' };
    try {
      await api('/vms/' + id + '/' + action, { method: 'POST' });
      toast((labels[action] || action) + '请求已发送', 'ok');
    } catch (e) {
      toast(e.message, 'error');
    }
    if (state.reload) state.reload();
  }
  window.vmAction = vmAction;
  window.vmClone = async function (id, name) {
    const newName = prompt('请输入克隆后的新虚拟机名称', name + '-clone');
    if (newName === null) return;
    const clean = newName.trim();
    if (!clean) { toast('请输入新虚拟机名称', 'error'); return; }
    if (!confirm('离线克隆会先停止源虚拟机（如正在运行），克隆磁盘完成后自动重新启动源虚拟机。是否继续？')) return;
    try {
      toast('正在克隆虚拟机，请稍候…', 'ok');
      const resp = await api('/vms/' + encodeURIComponent(id) + '/clone', { method: 'POST', body: { name: clean } });
      const task = await pollTask(resp.taskId);
      if (task.status !== 'succeeded') throw new Error(task.error || '克隆失败');
      const vm = task.result || {};
      toast('虚拟机 ' + (vm.name || clean) + ' 克隆完成', 'ok');
      state.screenshotUrl = null; state.screenshotFor = null;
      go('#/vms/' + encodeURIComponent(vm.id || resp.taskId));
    } catch (e) {
      toast(e.message, 'error');
      if (state.reload) state.reload();
    }
  };
  async function vmEjectISO(id) {
    if (!confirm('确认弹出该虚拟机挂载的 ISO 镜像？弹出后虚拟机下次启动将仅从硬盘引导。')) return;
    try {
      await api('/vms/' + id + '/eject-iso', { method: 'POST' });
      toast('ISO 镜像已弹出', 'ok');
    } catch (e) {
      toast(e.message, 'error');
    }
    if (state.reload) state.reload();
  }
  window.vmEjectISO = vmEjectISO;
  async function vmDelete(id, name) {
    if (!confirm('确认删除虚拟机「' + name + '」？\n将同时删除其虚拟磁盘，且不可恢复。')) return;
    try {
      await api('/vms/' + id, { method: 'DELETE' });
      toast('虚拟机已删除', 'ok');
      state.screenshotUrl = null; state.screenshotFor = null;
      if (location.hash.startsWith('#/vms/') && location.hash !== '#/vms/new') go('#/vms');
      else if (state.reload) state.reload();
    } catch (e) {
      toast(e.message, 'error');
    }
  }
  window.vmDelete = vmDelete;

  async function refreshScreenshot(vmId) {
    if (state.screenshotLoading) return;
    state.screenshotLoading = true;
    try {
      const res = await fetch('/api/v1/vms/' + encodeURIComponent(vmId) + '/screenshot', { credentials: 'same-origin' });
      if (!res.ok) {
        let msg = '截图失败 (HTTP ' + res.status + ')';
        try { const d = await res.json(); if (d && d.error) msg = d.error.message; } catch (e) { /* ignore */ }
        throw new Error(msg);
      }
      const blob = await res.blob();
      if (state.screenshotUrl) URL.revokeObjectURL(state.screenshotUrl);
      state.screenshotUrl = URL.createObjectURL(blob);
      state.screenshotFor = vmId;
      const img = document.getElementById('vm-screen');
      if (img) { img.src = state.screenshotUrl; img.style.display = 'block'; }
      const ph = document.getElementById('vm-screen-placeholder');
      if (ph) ph.style.display = 'none';
      const ts = document.getElementById('vm-screen-time');
      if (ts) ts.textContent = '更新于 ' + new Date().toLocaleTimeString('zh-CN', { hour12: false });
    } catch (e) {
      toast(e.message, 'error');
    } finally {
      state.screenshotLoading = false;
    }
  }
  window.refreshScreenshot = refreshScreenshot;

  function vncShareBadge(info) {
    const map = {
      disabled: ['badge-stopped', '已关闭'],
      listening: ['badge-running', '监听中'],
      'vm-stopped': ['badge-paused', '虚拟机未运行'],
      starting: ['badge-queued', '启动中'],
      error: ['badge-error', '错误'],
    };
    const key = (info && info.status) || 'disabled';
    const item = map[key] || ['badge-stopped', key];
    return `<span class="badge ${item[0]}">${esc(item[1])}</span>`;
  }
  function renderVncShareStatus(info) {
    const el = document.getElementById('vnc-share-status');
    if (!el) return;
    if (!info) { el.innerHTML = '<span class="muted small">加载中…</span>'; return; }
    const rows = [];
    rows.push(`<div class="k">运行状态</div><div>${vncShareBadge(info)}</div>`);
    rows.push(`<div class="k">连接地址</div><div class="mono small" id="vnc-share-address">${esc(info.connectAddress || '-')}</div>`);
    rows.push(`<div class="k">VNC 链接</div><div class="mono small" id="vnc-share-uri">${esc(info.vncUri || '-')}</div>`);
    rows.push(`<div class="k">认证 / 传输</div><div class="small">${info.auth === 'password' ? 'VNC 密码认证' : '无认证'}${info.passwordSet ? ' · 密码已设置' : ''} · ${info.tls ? 'TLS (VeNCrypt)' : '未加密'}</div>`);
    if (info.tls) {
      rows.push(`<div class="k">TLS 指纹</div><div class="mono small" id="vnc-share-fp" style="word-break:break-all">${esc(info.tlsFingerprint || '-')}</div>`);
    } else {
      rows.push('<div class="k">TLS 指纹</div><div class="muted small">未启用 TLS</div>');
    }
    let hint = '';
    if (info.status === 'disabled') hint = '<div class="small muted mt-8">默认关闭；启用并保存后立即开始监听。</div>';
    if (info.enabled && info.status === 'vm-stopped') hint = '<div class="small mt-8" style="color:#fbd38d">虚拟机未运行：端口保持监听但连接会立即关闭，启动虚拟机后即可连接。</div>';
    if (info.error) hint += `<div class="form-error small mt-8">${esc(info.error)}</div>`;
    el.innerHTML = `<div class="kv">${rows.join('')}</div>${hint}`;
  }

  async function viewVMDetail(vmId) {
    renderShell('vms', '虚拟机详情', `<div id="vm-detail"><div class="empty">加载中…</div></div>`);
    let consoleInfo = null;
    let shareInfo = null;
    let shareLoaded = false;
    let shareDirty = false;
    let shareSaving = false;
    let skeletonBuilt = false;
    let lastSuggestedSharePort = 0;

    const showShareMsg = function (msg, kind) {
      const el = document.getElementById('vnc-share-msg');
      if (!el) return;
      if (!msg) { el.style.display = 'none'; el.textContent = ''; return; }
      el.textContent = msg;
      el.style.display = 'block';
      el.style.color = kind === 'ok' ? '#bbf7d0' : '#fca5a5';
      el.style.background = kind === 'ok' ? 'rgba(34,197,94,0.1)' : 'rgba(239,68,68,0.1)';
      el.style.borderColor = kind === 'ok' ? 'rgba(34,197,94,0.35)' : 'rgba(239,68,68,0.3)';
    };

    const updateShareFormState = function () {
      const auth = document.getElementById('vnc-share-auth');
      const pwField = document.getElementById('vnc-share-password-field');
      const pw = document.getElementById('vnc-share-password');
      const hint = document.getElementById('vnc-share-password-hint');
      const clearWrap = document.getElementById('vnc-share-clear-wrap');
      if (!auth || !pwField || !pw) return;
      pwField.style.display = auth.value === 'password' ? '' : 'none';
      if (clearWrap) clearWrap.style.display = (shareInfo && shareInfo.passwordSet) ? '' : 'none';
      if (shareInfo && shareInfo.passwordSet) {
        pw.placeholder = '已设置，留空保持不变（最多 8 个字符）';
        if (hint) hint.textContent = '已保存密码；留空表示保持不变，勾选下方可清除。';
      } else {
        pw.placeholder = '请输入 VNC 密码（最多 8 个字符）';
        if (hint) hint.textContent = '密码仅保存于权限受限文件，API 不回显。';
      }
    };

    const populateShareForm = function (info) {
      const enabled = document.getElementById('vnc-share-enabled');
      if (!enabled) return;
      enabled.checked = !!info.enabled;
      const portEl = document.getElementById('vnc-share-port');
      const portVal = info.port > 0 ? info.port : (info.suggestedPort || 5900);
      portEl.value = String(portVal);
      lastSuggestedSharePort = info.port > 0 ? 0 : (info.suggestedPort || 0);
      document.getElementById('vnc-share-auth').value = info.auth === 'password' ? 'password' : 'none';
      document.getElementById('vnc-share-tls').checked = !!info.tls;
      document.getElementById('vnc-share-password').value = '';
      document.getElementById('vnc-share-clear').checked = false;
      updateShareFormState();
    };

    const applyShareInfo = function (info, forceForm) {
      shareInfo = info;
      renderVncShareStatus(info);
      if (forceForm) {
        populateShareForm(info);
        shareDirty = false;
        showShareMsg('', '');
      } else {
        if (!shareDirty && !info.enabled && info.port === 0 && info.suggestedPort) {
          // Keep the prefilled "next available port" suggestion fresh while the
          // user has not edited the form (e.g. the VM starts and its QEMU VNC
          // backend occupies the previously suggested port).
          const portEl = document.getElementById('vnc-share-port');
          if (portEl && (!portEl.value || Number(portEl.value) === lastSuggestedSharePort)) {
            portEl.value = String(info.suggestedPort);
          }
          lastSuggestedSharePort = info.suggestedPort;
        }
        updateShareFormState();
      }
    };

    const bindShareForm = function () {
      const form = document.getElementById('vnc-share-form');
      if (!form) return;
      const ids = ['vnc-share-enabled', 'vnc-share-port', 'vnc-share-auth', 'vnc-share-tls', 'vnc-share-password', 'vnc-share-clear'];
      ids.forEach((fid) => {
        const el = document.getElementById(fid);
        if (!el) return;
        el.addEventListener('input', function () { shareDirty = true; showShareMsg('', ''); });
        el.addEventListener('change', function () {
          shareDirty = true;
          if (fid === 'vnc-share-auth') updateShareFormState();
          showShareMsg('', '');
        });
      });
      form.onsubmit = async function (ev) {
        ev.preventDefault();
        showShareMsg('', '');
        const enabled = document.getElementById('vnc-share-enabled').checked;
        const portRaw = document.getElementById('vnc-share-port').value.trim();
        const portNum = portRaw === '' ? 0 : Number(portRaw);
        const auth = document.getElementById('vnc-share-auth').value;
        const tls = document.getElementById('vnc-share-tls').checked;
        const pw = document.getElementById('vnc-share-password').value;
        const clearPw = document.getElementById('vnc-share-clear').checked;
        if (!Number.isInteger(portNum) || (enabled && (portNum < 1024 || portNum > 65535)) || (!enabled && portNum !== 0 && (portNum < 1024 || portNum > 65535))) {
          showShareMsg(enabled ? '启用 VNC 开放链接时必须填写 1024-65535 之间的端口' : 'VNC 开放端口必须在 1024-65535 之间', 'error');
          return;
        }
        if (auth === 'password') {
          if (pw.length > 8) { showShareMsg('VNC 密码最多 8 个字符', 'error'); return; }
          if (!pw && !(shareInfo && shareInfo.passwordSet)) { showShareMsg('使用密码认证时请设置 VNC 密码', 'error'); return; }
          if (!pw && clearPw) { showShareMsg('清除已保存密码时必须同时设置新的 VNC 密码', 'error'); return; }
        }
        const body = { enabled: enabled, port: portNum, auth: auth, tls: tls };
        if (auth === 'password' && pw) body.password = pw;
        if (clearPw) body.clearPassword = true;
        const btn = document.getElementById('vnc-share-save');
        if (btn) { btn.disabled = true; btn.textContent = '保存中…'; }
        shareSaving = true;
        try {
          const info = await api('/vms/' + encodeURIComponent(vmId) + '/vnc-share', { method: 'PUT', body: body });
          applyShareInfo(info, true);
          toast('VNC 开放链接配置已保存', 'ok');
        } catch (e) {
          showShareMsg(e.message || '保存 VNC 开放链接配置失败', 'error');
        } finally {
          shareSaving = false;
          if (btn) { btn.disabled = false; btn.textContent = '保存 VNC 开放链接配置'; }
        }
      };
    };

    const load = async () => {
      const root = document.getElementById('vm-detail');
      if (!root) return;
      let vm;
      try { vm = await api('/vms/' + encodeURIComponent(vmId)); }
      catch (e) {
        root.innerHTML = `<div class="card"><div class="form-error">${esc(e.message)}</div><div class="mt-16"><button class="btn" onclick="go('#/vms')">返回列表</button></div></div>`;
        return;
      }
      try { consoleInfo = await api('/vms/' + encodeURIComponent(vm.id) + '/console'); } catch (e) { consoleInfo = null; }
      let logText = '';
      try { const l = await api('/vms/' + encodeURIComponent(vm.id) + '/log?tail=8192'); logText = l.log || ''; } catch (e) { logText = ''; }
      let fetchedShare = null;
      try { fetchedShare = await api('/vms/' + encodeURIComponent(vm.id) + '/vnc-share'); } catch (e) { fetchedShare = null; }
      let snapshots = [];
      try { snapshots = (await api('/vms/' + encodeURIComponent(vm.id) + '/snapshots')).snapshots || []; } catch (e) { snapshots = []; }
      const rt = vm.runtime || {};
      const active = !!rt.active;
      const id = encodeURIComponent(vm.id);
      const shotUrl = (state.screenshotFor === vm.id && state.screenshotUrl) ? state.screenshotUrl : '';
      const wsScheme = location.protocol === 'https:' ? 'wss://' : 'ws://';
      const vncDisplayUrl = (consoleInfo && consoleInfo.vncUri) || (wsScheme + location.host + '/api/v1/vms/' + id + '/vnc');

      if (!skeletonBuilt || !root.querySelector('#vm-share-card')) {
        root.innerHTML = `
          <div id="vm-head"></div>
          <div id="vm-last-error"></div>
          <div class="split">
            <div>
              <div class="card" id="vm-config-card"></div>
              <div class="card" id="vm-snapshots-card">
                <div class="card-title">快照 <span class="small muted">离线内部快照 · qcow2 磁盘 + UEFI NVRAM</span></div>
                <div id="vm-snapshots-list"><span class="muted small">加载中…</span></div>
                <div class="form-grid mt-16">
                  <div class="field"><label>新快照名称</label><input id="vm-snap-name" placeholder="如 before-upgrade" /></div>
                  <div class="field"><label>描述</label><input id="vm-snap-desc" placeholder="可选" /></div>
                </div>
                <div class="actions mt-16">
                  <button class="btn btn-primary" type="button" onclick="vmSnapshotCreate('${id}')">创建快照</button>
                  <span class="small muted">创建/恢复/删除快照需先关闭虚拟机；运行中请在关机后操作。</span>
                </div>
              </div>
              <div class="card" id="vm-console-card"></div>
              <div class="card" id="vm-share-card">
                <div class="card-title">VNC 开放链接 <span class="small muted">原生 VNC 客户端 · virtagentd 代理</span></div>
                <div id="vnc-share-status" class="mb-16"><span class="muted small">加载中…</span></div>
                <form id="vnc-share-form">
                  <div class="form-grid">
                    <div class="field field-full">
                      <label class="check-row"><input id="vnc-share-enabled" type="checkbox" /> <span>启用 VNC 开放链接</span></label>
                      <span class="hint">默认关闭；开启后由 virtagentd 在独立端口提供原生 RFB 代理，不直接暴露 QEMU 回环 VNC 后端。</span>
                    </div>
                    <div class="field">
                      <label for="vnc-share-port">端口 (1024-65535) *</label>
                      <input id="vnc-share-port" type="number" min="1024" max="65535" step="1" placeholder="如 5900" />
                      <span class="hint">每台虚拟机独立配置，不可与管理 API 端口或其他虚拟机重复。</span>
                    </div>
                    <div class="field">
                      <label for="vnc-share-auth">认证方式</label>
                      <select id="vnc-share-auth">
                        <option value="none">无认证 (None)</option>
                        <option value="password">VNC 密码认证 (VNC Auth / VeNCrypt)</option>
                      </select>
                    </div>
                    <div class="field" id="vnc-share-password-field">
                      <label for="vnc-share-password">VNC 密码</label>
                      <input id="vnc-share-password" type="password" maxlength="8" autocomplete="new-password" placeholder="最多 8 个字符" />
                      <span class="hint" id="vnc-share-password-hint">密码仅保存于权限受限文件，API 不回显。</span>
                    </div>
                    <div class="field">
                      <label class="check-row"><input id="vnc-share-tls" type="checkbox" /> <span>启用 TLS 加密 (VeNCrypt)</span></label>
                      <span class="hint">使用已配置证书；未配置时自动生成并复用自签名证书。</span>
                    </div>
                    <div class="field field-full" id="vnc-share-clear-wrap" style="display:none">
                      <label class="check-row"><input id="vnc-share-clear" type="checkbox" /> <span>清除已保存的 VNC 密码</span></label>
                    </div>
                  </div>
                  <div id="vnc-share-msg" class="form-error mt-16" style="display:none"></div>
                  <div class="actions mt-16">
                    <button class="btn btn-primary" type="submit" id="vnc-share-save">保存 VNC 开放链接配置</button>
                    <span class="small muted">修改后立即应用监听；绑定失败会返回冲突并回滚。</span>
                  </div>
                </form>
              </div>
              <div class="card" id="vm-screenshot-card"></div>
              <div class="card" id="vm-serial-card"></div>
            </div>
            <div>
              <div class="card" id="vm-stats-card"></div>
            </div>
          </div>`;
        skeletonBuilt = true;
        bindShareForm();
        renderVncShareStatus(shareInfo);
      }

      const setHTML = function (targetId, html) {
        const el = document.getElementById(targetId);
        if (el) el.innerHTML = html;
      };
      setHTML('vm-head', `
        <div class="page-head">
          <div>
            <h1>${esc(vm.name)} ${statusBadge(vm.state)}</h1>
            <p>${vm.description ? esc(vm.description) + ' · ' : ''}<span class="mono">${esc(vm.id)}</span></p>
          </div>
          <div class="actions">
            <button class="btn" onclick="go('#/vms')">返回列表</button>
            <a class="btn" href="#/vms/${id}/edit">编辑配置</a>
            <button class="btn" onclick="vmClone('${id}','${esc(vm.name)}')">克隆</button>
            ${active ? `<button class="btn btn-primary" onclick="openVncConsole('${id}','${esc(vm.name)}')">VNC 控制台</button>` : ''}
            ${vm.isoPath ? `<button class="btn" onclick="vmEjectISO('${id}')">弹出 ISO</button>` : ''}
            ${active
              ? `<button class="btn" onclick="vmAction('${id}','stop')">关机</button>
                 <button class="btn" onclick="vmAction('${id}','force-stop')">强制停止</button>
                 <button class="btn" onclick="vmAction('${id}','reboot')">重启</button>`
              : `<button class="btn btn-primary" onclick="vmAction('${id}','start')">启动</button>`}
            <button class="btn btn-danger" onclick="vmDelete('${id}','${esc(vm.name)}')">删除</button>
          </div>
        </div>`);
      setHTML('vm-last-error', vm.lastError ? `<div class="form-error mb-16">最近错误：${esc(vm.lastError)}</div>` : '');
      const disks = (vm.disks && vm.disks.length) ? vm.disks : [{ sizeGiB: vm.diskSizeGiB, format: 'qcow2', bus: 'virtio', path: vm.diskPath, imageId: vm.imageId }];
      const nics = (vm.nics && vm.nics.length) ? vm.nics : [{ network: vm.network, model: 'virtio', mac: vm.mac, tapName: vm.tapName }];
      const maxMem = vm.maxMemoryMiB || vm.memoryMiB;
      const cpuDesc = `${vm.vcpus} vCPU` + ((vm.cpuMode || vm.cpuModel || vm.cpuSockets) ? ` · ${vm.cpuMode || '默认'}${vm.cpuModel ? ' / ' + vm.cpuModel : ''}${vm.cpuSockets ? ` · ${vm.cpuSockets}×${vm.cpuCores}×${vm.cpuThreads}` : ''}` : '');
      const bootDesc = (vm.bootOrder && vm.bootOrder.length) ? vm.bootOrder.join(' → ') + (vm.bootMenu ? ' · 启动菜单' : '') : (vm.isoFirstBoot ? '首次光驱优先，之后硬盘优先' : '硬盘优先') + (vm.bootMenu ? ' · 启动菜单' : '');
      const ciDesc = vm.cloudInit ? (vm.cloudInit.enabled ? `已启用 · 主机 ${esc(vm.cloudInit.hostname || '-')} · 用户 ${esc(vm.cloudInit.username || 'root')} · 密码${vm.cloudInit.passwordSet ? '已设置' : '未设置'} · ${((vm.cloudInit.sshKeys || []).length)} 个公钥` : '未启用') : '未启用';
      setHTML('vm-config-card', `
        <div class="card-title">配置信息</div>
        <div class="kv">
          <div class="k">名称</div><div>${esc(vm.name)}</div>
          <div class="k">状态</div><div>${statusBadge(vm.state)} ${vm.stateReason ? '<span class="small muted">' + esc(vm.stateReason) + '</span>' : ''}</div>
          <div class="k">vCPU</div><div>${esc(cpuDesc)}</div>
          <div class="k">内存</div><div>${vm.memoryMiB} MiB（最大 ${maxMem} MiB，virtio balloon）</div>
          <div class="k">固件</div><div>${esc((vm.firmware || 'bios').toUpperCase())}</div>
          <div class="k">磁盘</div><div>${disks.map((d) => `<div class="small"><span class="badge badge-info mono">${esc(d.targetDev || 'disk')}</span> ${d.sizeGiB} GiB · ${esc(d.format || 'qcow2')} · ${esc(d.bus || 'virtio')}${d.cache ? ' · cache=' + esc(d.cache) : ''}${d.io ? ' · io=' + esc(d.io) : ''}${d.discard && d.discard !== 'ignore' ? ' · discard=' + esc(d.discard) : ''}${d.readonly ? ' · 只读' : ''}${d.imageId ? ' · 镜像 ' + esc(d.imageId) : ''}</div>`).join('')}</div>
          <div class="k">磁盘路径</div><div class="mono small">${disks.map((d) => esc(d.path || '-')).join('<br />')}</div>
          <div class="k">基础镜像</div><div>${vm.imageId ? `<span class="mono small">${esc(vm.imageId)}</span>` : '<span class="muted">无（空白磁盘）</span>'}</div>
          <div class="k">ISO 镜像</div><div>${vm.isoPath ? `<span class="mono small">${esc(vm.isoPath)}</span>${vm.isoFirstBoot ? ' <span class="badge badge-info">首次启动优先光驱</span>' : ' <span class="badge badge-stopped">磁盘优先</span>'}` : '<span class="muted">未挂载</span>'}</div>
          <div class="k">引导顺序</div><div>${esc(bootDesc)}</div>
          <div class="k">PCIe 直通</div><div>${(vm.pciDevices && vm.pciDevices.length) ? vm.pciDevices.map((a) => `<span class="badge badge-info mono">${esc(a)}</span>`).join(' ') : '<span class="muted">无</span>'}</div>
          <div class="k">网卡</div><div>${nics.map((n) => `<div class="small">${esc(n.network)} · ${esc(n.model || 'virtio')} · MAC <span class="mono">${esc(n.mac || '-')}</span> · TAP <span class="mono">${esc(n.tapName || '-')}</span></div>`).join('')}</div>
          <div class="k">显示 / VNC</div><div class="small">VNC ${esc(vm.vncListen || '-')}:${vm.vncStaticPort || (vm.vncPort || '自动')}${vm.vncPasswordSet ? ' · 密码已设置' : ''} · 显卡 ${esc(vm.videoModel || 'virtio')}${vm.videoMemoryKB ? ' ' + vm.videoMemoryKB + ' KiB' : ''} · ${vm.videoHeads || 1} 显示器</div>
          <div class="k">USB / 输入</div><div class="small">USB 控制器 ${vm.usbEnabled ? '启用' : '关闭'} · tablet ${vm.inputTablet ? '启用' : '关闭'}${(vm.usbDevices && vm.usbDevices.length) ? ' · ' + vm.usbDevices.map((u) => esc(u.vendorId + ':' + u.productId)).join(', ') : ''}</div>
          <div class="k">cloud-init</div><div class="small">${ciDesc}</div>
          <div class="k">自动启动</div><div>${vm.autoStart ? '是' : '否'}</div>
          <div class="k">串口日志</div><div class="mono small">${esc(vm.serialLog)}</div>
          <div class="k">创建时间</div><div>${fmtTime(vm.createdAt)}</div>
          <div class="k">更新时间</div><div>${fmtTime(vm.updatedAt)}</div>
        </div>`);
      const snapsEl = document.getElementById('vm-snapshots-list');
      if (snapsEl) {
        snapsEl.innerHTML = snapshots.length
          ? `<div class="table-wrap"><table><thead><tr><th>名称</th><th>描述</th><th>创建时间</th><th class="right">操作</th></tr></thead><tbody>${snapshots.map((sn) => `<tr>
              <td><strong>${esc(sn.name)}</strong>${sn.current ? ' <span class="badge badge-running">当前</span>' : ''}</td>
              <td class="small muted">${esc(sn.description || '-')}</td>
              <td class="small muted">${fmtTime(sn.createdAt)}</td>
              <td class="right"><div class="actions" style="justify-content:flex-end">
                <button class="btn btn-sm" ${active ? 'disabled' : ''} onclick="vmSnapshotRevert('${id}','${esc(sn.name)}')">恢复</button>
                <button class="btn btn-sm btn-danger" ${active ? 'disabled' : ''} onclick="vmSnapshotDelete('${id}','${esc(sn.name)}')">删除</button>
              </div></td></tr>`).join('')}</tbody></table></div>`
          : '<div class="muted small">暂无快照</div>';
      }
      setHTML('vm-console-card', `
        <div class="card-title">VNC 实时控制台 <span class="small muted">WebSocket RFB · virtagent 代理</span></div>
        <div class="row">
          <button class="btn btn-primary" onclick="openVncConsole('${id}','${esc(vm.name)}')" ${active ? '' : 'disabled'}>${active ? '打开 VNC 画面' : '虚拟机未运行'}</button>
          <span class="small muted">${active ? '支持键盘输入、鼠标移动/点击/右键/滚轮' : '启动虚拟机后可打开实时 VNC 控制台'}</span>
        </div>
        <div class="kv mt-16">
          <div class="k">VNC 代理地址</div><div class="mono small">${esc(vncDisplayUrl)}</div>
          <div class="k">VNC 后端</div><div class="mono small">${esc((consoleInfo && consoleInfo.listen) || '-')}:${consoleInfo && consoleInfo.port ? consoleInfo.port : '-'}</div>
        </div>`);
      setHTML('vm-screenshot-card', `
        <div class="card-title">控制台画面（截图预览）<span class="small muted" id="vm-screen-time"></span></div>
        <div class="screenshot-box">
          <div id="vm-screen-placeholder" class="empty" style="display:${shotUrl ? 'none' : 'block'}">${active ? '点击「刷新截图」获取虚拟机当前画面' : '虚拟机未运行，启动后可预览控制台画面'}</div>
          <img id="vm-screen" style="display:${shotUrl ? 'block' : 'none'}" ${shotUrl ? 'src="' + shotUrl + '"' : ''} alt="VM screenshot" />
        </div>
        <div class="actions mt-16">
          <button class="btn" onclick="refreshScreenshot('${id}')" ${active ? '' : 'disabled'}>刷新截图</button>
          <span class="small muted">VNC 代理：${active ? `<span class="mono">${esc(vncDisplayUrl)}</span>` : '启动后可用'}</span>
        </div>`);
      setHTML('vm-serial-card', `
        <div class="card-title">串口日志 <span class="small muted">最后 8 KiB</span></div>
        <pre>${logText ? esc(logText) : '（暂无串口输出）'}</pre>`);
      setHTML('vm-stats-card', `
        <div class="card-title">运行状态与资源占用</div>
        <div class="grid grid-2">
          <div class="stat card" style="box-shadow:none;padding:12px"><div class="stat-label">运行状态</div><div class="stat-value" style="font-size:16px">${statusBadge(rt.state || vm.state)}</div></div>
          <div class="stat card" style="box-shadow:none;padding:12px"><div class="stat-label">VNC 端口</div><div class="stat-value" style="font-size:20px">${rt.vncPort || vm.vncPort || '-'}</div></div>
          <div class="stat card" style="box-shadow:none;padding:12px"><div class="stat-label">CPU 时间</div><div class="stat-value" style="font-size:20px">${rt.cpuTimeNs ? (rt.cpuTimeNs / 1e9).toFixed(1) + 's' : '-'}</div></div>
          <div class="stat card" style="box-shadow:none;padding:12px"><div class="stat-label">内存占用</div><div class="stat-value" style="font-size:20px">${rt.memoryKiB ? Math.round(rt.memoryKiB / 1024) + ' MiB' : '-'}</div></div>
        </div>
        <div class="kv mt-16">
          <div class="k">实际活动</div><div>${active ? '是' : '否'}</div>
          <div class="k">最大内存</div><div>${rt.maxMemoryKiB ? Math.round(rt.maxMemoryKiB / 1024) + ' MiB' : '-'}</div>
          <div class="k">虚拟 CPU</div><div>${rt.nrVirtCpu || vm.vcpus}</div>
          <div class="k">VNC 后端监听</div><div>-${consoleInfo && consoleInfo.listen ? esc(consoleInfo.listen) : '-'}:${consoleInfo && consoleInfo.port ? consoleInfo.port : '-'}</div>
          <div class="k">VNC 输出</div><div>${active ? 'WebSocket RFB（virtagent 代理）' : '-'}</div>
          <div class="k">加速模式</div><div>${active ? '由 libvirt 管理' : '-'}</div>
        </div>
        <p class="small muted mt-16">日志与状态每 3 秒自动刷新；VNC 后端端口由 libvirt 在回环地址自动分配，Web 通过 virtagent 的 WebSocket RFB 代理访问，外部原生客户端可使用上方「VNC 开放链接」。</p>`);

      if (fetchedShare && !shareSaving) {
        if (!shareLoaded) {
          shareLoaded = true;
          applyShareInfo(fetchedShare, true);
        } else if (!shareDirty) {
          applyShareInfo(fetchedShare, false);
        } else {
          shareInfo = fetchedShare;
          renderVncShareStatus(fetchedShare);
          updateShareFormState();
        }
      }
      if (active && !shotUrl) refreshScreenshot(vm.id);
    };
    state.reload = load;
    await load();
    addTimer(load, 3000);
  }

  // ---------- files (/data only) ----------
  function filesHash(rel) {
    return '#/files' + (rel ? '/' + encodeURIComponent(rel) : '');
  }
  function parentOf(rel) {
    if (!rel) return '';
    const i = rel.lastIndexOf('/');
    return i < 0 ? '' : rel.slice(0, i);
  }
  async function downloadManagedFile(rel, name) {
    try {
      const res = await fetch('/api/v1/files/download?path=' + encodeURIComponent(rel), { credentials: 'same-origin' });
      if (!res.ok) {
        let msg = '下载失败 (HTTP ' + res.status + ')';
        try { const d = await res.json(); if (d && d.error) msg = d.error.message; } catch (e) { /* ignore */ }
        if (res.status === 401) { state.user = null; location.hash = '#/login'; }
        throw new Error(msg);
      }
      const blob = await res.blob();
      const url = URL.createObjectURL(blob);
      const a = document.createElement('a');
      a.href = url;
      a.download = name || 'download';
      document.body.appendChild(a);
      a.click();
      a.remove();
      setTimeout(() => URL.revokeObjectURL(url), 1000);
    } catch (e) {
      toast(e.message, 'error');
    }
  }
  window.useIsoForVM = function (p) {
    state.pendingISO = p;
    go('#/vms/new');
  };
  async function viewFiles(currentPath) {
    currentPath = currentPath || '';
    renderShell('files', '文件管理', `
      <div class="page-head">
        <div><h1>文件管理</h1><p>仅管理 <span class="mono">/data</span> 目录下的文件：上传、下载、新建目录、重命名与删除</p></div>
        <div class="actions"><button class="btn" onclick="refreshCurrentView()">刷新</button></div>
      </div>
      <div class="card">
        <div class="card-title">上传文件 <span class="small muted" id="files-upload-dir"></span></div>
        <form id="files-upload-form" class="row">
          <input id="files-upload-input" type="file" multiple style="max-width:420px" />
          <button class="btn btn-primary" type="submit" id="files-upload-btn">上传到当前目录</button>
          <span class="small muted" id="files-upload-msg"></span>
        </form>
        <div class="row mt-16">
          <form id="files-mkdir-form" class="row">
            <input id="files-mkdir-name" placeholder="新目录名称" required style="max-width:240px;background:#0d1428;border:1px solid var(--border);color:var(--text);border-radius:8px;padding:8px 10px" />
            <button class="btn" type="submit">新建目录</button>
          </form>
          <span class="small muted">ISO 镜像（.iso）会出现在创建虚拟机的“首次启动 ISO 镜像”列表中</span>
        </div>
      </div>
      <div class="card" id="files-usage-card">
        <div class="card-title"><span>目录所在磁盘空间使用率</span><span class="small muted" id="files-usage-title"></span></div>
        <div class="bar-row">
          <div class="progress" id="files-usage-progress"><div id="files-usage-bar" style="width:0%"></div></div>
          <strong class="small" id="files-usage-pct">-</strong>
        </div>
        <div class="small muted mt-8" id="files-usage-detail">加载中…</div>
      </div>
      <div class="card">
        <div class="card-title"><span>目录内容</span><span class="small muted" id="files-count"></span></div>
        <div class="row mb-16" id="files-breadcrumb"></div>
        <div id="files-list"><div class="empty">加载中…</div></div>
      </div>`);
    const input = document.getElementById('files-upload-input');
    const dirEl = document.getElementById('files-upload-dir');
    if (dirEl) dirEl.textContent = '/data' + (currentPath ? '/' + currentPath : '/');
    const load = async () => {
      const el = document.getElementById('files-list');
      if (!el) return;
      try {
        const data = await api('/files?path=' + encodeURIComponent(currentPath));
        const entries = data.entries || [];
        const crumbs = [{ name: '/data', path: '' }];
        let acc = '';
        currentPath.split('/').filter(Boolean).forEach((seg) => {
          acc = acc ? acc + '/' + seg : seg;
          crumbs.push({ name: seg, path: acc });
        });
        const bc = document.getElementById('files-breadcrumb');
        if (bc) {
          bc.innerHTML = crumbs.map((c, i) => {
            if (i === crumbs.length - 1) return `<strong>${esc(c.name)}</strong>`;
            return `<a href="${filesHash(c.path)}">${esc(c.name)}</a>`;
          }).join('<span class="muted">/</span>');
        }
        state.filesRoot = data.root || '/data';
        const countEl = document.getElementById('files-count');
        if (countEl) countEl.textContent = entries.length + ' 项 · 根目录 ' + state.filesRoot;
        const usageTitle = document.getElementById('files-usage-title');
        const usageDetail = document.getElementById('files-usage-detail');
        const usageBar = document.getElementById('files-usage-bar');
        const usagePct = document.getElementById('files-usage-pct');
        const usageProgress = document.getElementById('files-usage-progress');
        const du = data.diskUsage;
        if (usageTitle) usageTitle.textContent = '/data' + (currentPath ? '/' + currentPath : '/');
        if (du && du.totalBytes) {
          const pct = Math.max(0, Math.min(100, Number(du.usagePercent) || 0));
          if (usageBar) usageBar.style.width = pct.toFixed(1) + '%';
          if (usageProgress) usageProgress.className = 'progress' + (pct >= 95 ? ' danger' : pct >= 80 ? ' warn' : '');
          if (usagePct) usagePct.textContent = pct.toFixed(1) + '%';
          if (usageDetail) usageDetail.textContent = '已用 ' + fmtBytes(du.usedBytes) + ' / 总计 ' + fmtBytes(du.totalBytes) + ' · 可用 ' + fmtBytes(du.availableBytes);
        } else {
          if (usageBar) usageBar.style.width = '0%';
          if (usageProgress) usageProgress.className = 'progress';
          if (usagePct) usagePct.textContent = '-';
          if (usageDetail) usageDetail.textContent = '无法读取该目录的磁盘空间信息';
        }
        if (!entries.length) {
          el.innerHTML = '<div class="empty">当前目录为空，可上传文件或新建目录。</div>';
          return;
        }
        el.innerHTML = `<div class="table-wrap"><table>
          <thead><tr><th>名称</th><th>大小</th><th>修改时间</th><th class="right">操作</th></tr></thead>
          <tbody>${entries.map((e) => {
            const isISO = !e.isDir && /\.iso$/i.test(e.name);
            let nameHtml;
            if (e.isSymlink) {
              nameHtml = `<strong>${esc(e.name)}</strong> <span class="badge badge-crashed">符号链接（禁止访问）</span>`;
            } else if (e.isDir) {
              nameHtml = `<a href="${filesHash(e.path)}"><strong>${esc(e.name)}/</strong></a>`;
            } else {
              nameHtml = `<button class="link-btn" data-file-action="download" data-path="${esc(e.path)}" data-name="${esc(e.name)}"><strong>${esc(e.name)}</strong></button>${isISO ? ' <span class="badge badge-info">ISO</span>' : ''}`;
            }
            return `<tr>
              <td>${nameHtml}</td>
              <td>${e.isDir ? '-' : fmtBytes(e.size)}</td>
              <td class="small muted">${fmtTime(e.modTime)}</td>
              <td class="right"><div class="actions" style="justify-content:flex-end">
                ${!e.isDir && !e.isSymlink ? `<button class="btn btn-sm" data-file-action="download" data-path="${esc(e.path)}" data-name="${esc(e.name)}">下载</button>` : ''}
                ${isISO && !e.isSymlink ? `<button class="btn btn-sm btn-primary" data-file-action="use-iso" data-path="${esc(e.path)}">创建 VM</button>` : ''}
                ${!e.isSymlink ? `<button class="btn btn-sm" data-file-action="rename" data-path="${esc(e.path)}" data-name="${esc(e.name)}">重命名</button>` : ''}
                <button class="btn btn-sm btn-danger" data-file-action="delete" data-path="${esc(e.path)}" data-name="${esc(e.name)}" data-dir="${e.isDir ? '1' : ''}">删除</button>
              </div></td>
            </tr>`;
          }).join('')}</tbody></table></div>`;
        el.querySelectorAll('[data-file-action]').forEach((btn) => {
          btn.onclick = async () => {
            const action = btn.getAttribute('data-file-action');
            const p = btn.getAttribute('data-path') || '';
            const name = btn.getAttribute('data-name') || '';
            if (action === 'download') { downloadManagedFile(p, name); return; }
            if (action === 'use-iso') { window.useIsoForVM((state.filesRoot || '/data').replace(/\/$/, '') + '/' + p); return; }
            if (action === 'rename') {
              const newName = prompt('输入新名称', name);
              if (!newName || newName === name) return;
              if (newName.includes('/') || newName.includes('\\')) { toast('名称不能包含路径分隔符', 'error'); return; }
              const parent = parentOf(p);
              const target = parent ? parent + '/' + newName : newName;
              try {
                await api('/files/rename', { method: 'POST', body: { from: p, to: target } });
                toast('已重命名', 'ok');
                if (state.reload) state.reload();
              } catch (e) { toast(e.message, 'error'); }
              return;
            }
            if (action === 'delete') {
              const isDir = btn.getAttribute('data-dir') === '1';
              if (!confirm('确认删除' + (isDir ? '目录' : '文件') + '「' + name + '」？' + (isDir ? '\n目录内的全部文件也会被删除。' : '') + '\n此操作不可恢复。')) return;
              try {
                await api('/files?path=' + encodeURIComponent(p), { method: 'DELETE' });
                toast('已删除', 'ok');
                if (state.reload) state.reload();
              } catch (e) { toast(e.message, 'error'); }
            }
          };
        });
      } catch (e) {
        el.innerHTML = `<div class="form-error">${esc(e.message)}</div>`;
      }
    };
    state.reload = load;
    document.getElementById('files-upload-form').onsubmit = async (ev) => {
      ev.preventDefault();
      const btn = document.getElementById('files-upload-btn');
      const msg = document.getElementById('files-upload-msg');
      const files = Array.from(input.files || []);
      if (!files.length) { toast('请选择要上传的文件', 'error'); return; }
      btn.disabled = true; msg.textContent = '正在上传 ' + files.length + ' 个文件…';
      try {
        const fd = new FormData();
        files.forEach((f) => fd.append('file', f, f.name));
        const resp = await api('/files/upload?path=' + encodeURIComponent(currentPath), { method: 'POST', body: fd });
        toast('已上传 ' + (resp.count || files.length) + ' 个文件', 'ok');
        input.value = '';
        msg.textContent = '';
        await load();
      } catch (e) {
        msg.textContent = '';
        toast(e.message, 'error');
      } finally {
        btn.disabled = false;
      }
    };
    document.getElementById('files-mkdir-form').onsubmit = async (ev) => {
      ev.preventDefault();
      const nameEl = document.getElementById('files-mkdir-name');
      const name = nameEl.value.trim();
      if (!name) return;
      if (name.includes('/') || name.includes('\\')) { toast('目录名称不能包含路径分隔符', 'error'); return; }
      const p = currentPath ? currentPath + '/' + name : name;
      try {
        await api('/files/mkdir', { method: 'POST', body: { path: p } });
        nameEl.value = '';
        toast('目录已创建', 'ok');
        await load();
      } catch (e) { toast(e.message, 'error'); }
    };
    await load();
  }

  // ---------- images ----------
  async function viewImages() {
    renderShell('images', '镜像', `
      <div class="page-head">
        <div><h1>镜像管理</h1><p>导入、校验和删除本地 qcow2 基础镜像，删除前自动检查虚拟机引用</p></div>
        <div class="actions"><button class="btn" onclick="refreshCurrentView()">刷新</button></div>
      </div>
      <div class="card">
        <div class="card-title">导入 qcow2 镜像</div>
        <form id="img-form">
          <div class="form-grid">
            <div class="field"><label>镜像文件 (qcow2) *</label><input id="img-file" type="file" accept=".qcow2,application/octet-stream" required /></div>
            <div class="field"><label>名称</label><input id="img-name" placeholder="默认使用文件名" /></div>
            <div class="field field-full"><label>描述</label><input id="img-desc" placeholder="可选" /></div>
          </div>
          <div id="img-err" class="form-error mt-16" style="display:none"></div>
          <div id="img-prog" class="mt-16" style="display:none">
            <div class="row"><span class="small muted" id="img-prog-msg"></span><span class="spacer"></span><span class="small mono" id="img-prog-pct">0%</span></div>
            <div class="progress mt-8"><div id="img-prog-bar" style="width:0%"></div></div>
          </div>
          <div class="actions mt-16"><button class="btn btn-primary" type="submit" id="img-btn">上传并导入</button></div>
        </form>
      </div>
      <div class="card">
        <div class="card-title">镜像列表</div>
        <div id="img-list"><div class="empty">加载中…</div></div>
      </div>`);
    const loadList = async () => {
      const el = document.getElementById('img-list');
      if (!el) return;
      try {
        const data = await api('/images');
        const imgs = data.images || [];
        if (!imgs.length) { el.innerHTML = '<div class="empty">暂无镜像，请先上传 qcow2 镜像。</div>'; return; }
        el.innerHTML = `<div class="table-wrap"><table>
          <thead><tr><th>名称 / ID</th><th>实际 / 虚拟容量</th><th>SHA-256</th><th>引用</th><th>校验</th><th>操作</th></tr></thead>
          <tbody>${imgs.map((im) => {
            const refs = im.references || [];
            const id = encodeURIComponent(im.id);
            return `<tr>
              <td><strong>${esc(im.name)}</strong>${im.description ? `<div class="small muted">${esc(im.description)}</div>` : ''}<div class="small muted mono">${esc(im.id)}</div></td>
              <td>${fmtBytes(im.sizeBytes)}<div class="small muted">虚拟 ${fmtBytes(im.virtualSizeBytes)}</div></td>
              <td class="mono small" title="${esc(im.sha256)}">${esc((im.sha256 || '').slice(0, 16))}…</td>
              <td>${refs.length ? refs.map((r) => `<a href="#/vms/${encodeURIComponent(r.vmId)}">${esc(r.vmName)}</a>`).join(', ') : '<span class="muted">无</span>'}</td>
              <td>${im.verificationState ? statusBadge(im.verificationState === 'ok' ? 'ok' : 'failed') : '<span class="muted">未校验</span>'}<div class="small muted">${im.verifiedAt ? fmtTime(im.verifiedAt) : ''}</div></td>
              <td><div class="actions"><button class="btn btn-sm" onclick="verifyImage('${id}')">校验</button><button class="btn btn-sm btn-danger" onclick="deleteImage('${id}')">删除</button></div></td>
            </tr>`;
          }).join('')}</tbody></table></div>`;
      } catch (e) {
        el.innerHTML = `<div class="form-error">${esc(e.message)}</div>`;
      }
    };
    state.reload = loadList;
    document.getElementById('img-form').onsubmit = async (ev) => {
      ev.preventDefault();
      const errEl = document.getElementById('img-err');
      const prog = document.getElementById('img-prog');
      const btn = document.getElementById('img-btn');
      errEl.style.display = 'none';
      const file = document.getElementById('img-file').files[0];
      if (!file) return;
      const fd = new FormData();
      fd.append('file', file);
      fd.append('name', document.getElementById('img-name').value.trim());
      fd.append('description', document.getElementById('img-desc').value.trim());
      btn.disabled = true; prog.style.display = 'block';
      document.getElementById('img-prog-msg').textContent = '上传镜像文件中…';
      document.getElementById('img-prog-pct').textContent = '0%';
      document.getElementById('img-prog-bar').style.width = '0%';
      try {
        const resp = await api('/images/import', { method: 'POST', body: fd });
        const task = await pollTask(resp.taskId, (t) => {
          document.getElementById('img-prog-msg').textContent = t.message || t.status;
          document.getElementById('img-prog-pct').textContent = (t.progress || 0) + '%';
          document.getElementById('img-prog-bar').style.width = (t.progress || 0) + '%';
        });
        if (task.status !== 'succeeded') throw new Error(task.error || '导入失败');
        toast('镜像导入成功', 'ok');
        document.getElementById('img-form').reset();
        btn.disabled = false; prog.style.display = 'none';
        loadList();
      } catch (e) {
        errEl.textContent = e.message; errEl.style.display = 'block';
        btn.disabled = false;
      }
    };
    await loadList();
    addTimer(loadList, 5000);
  }
  async function verifyImage(id) {
    toast('正在校验镜像（qemu-img check + SHA-256）…', 'ok');
    try {
      const r = await api('/images/' + id + '/verify', { method: 'POST' });
      if (r.ok) toast('镜像校验通过：完整性与 SHA-256 一致', 'ok');
      else toast('镜像校验未通过：' + ((r.details || []).join('；') || '未知问题'), 'error');
      if (state.reload) state.reload();
    } catch (e) { toast(e.message, 'error'); }
  }
  window.verifyImage = verifyImage;
  async function deleteImage(id) {
    if (!confirm('确认删除该镜像？若仍被虚拟机引用将被拒绝。')) return;
    try {
      await api('/images/' + id, { method: 'DELETE' });
      toast('镜像已删除', 'ok');
      if (state.reload) state.reload();
    } catch (e) { toast(e.message, 'error'); }
  }
  window.deleteImage = deleteImage;

  // ---------- network ----------
  async function viewNetwork() {
    renderShell('network', '网络', `
      <div class="page-head">
        <div><h1>网络状态</h1><p>Linux 桥接网络、宿主机接口与基础连通性检查</p></div>
        <div class="actions"><button class="btn" onclick="refreshCurrentView()">刷新</button></div>
      </div>
      <div id="net-body"><div class="empty">加载中…</div></div>`);
    const load = async () => {
      const el = document.getElementById('net-body');
      if (!el) return;
      try {
        const data = await api('/networks');
        const bridges = data.bridges || [];
        const ifaces = data.interfaces || [];
        const checks = data.checks || [];
        el.innerHTML = `
          <div class="grid grid-2">
            ${bridges.length ? bridges.map((b) => `
              <div class="card">
                <div class="card-title">${esc(b.name)} <span>${statusBadge(b.state === 'up' || b.state === 'unknown' ? 'running' : 'stopped')} ${b.managed ? '<span class="badge badge-info">由系统管理</span>' : ''}</span></div>
                <div class="kv">
                  <div class="k">状态</div><div>${esc(b.state)}</div>
                  <div class="k">MAC</div><div class="mono small">${esc(b.mac || '-')}</div>
                  <div class="k">地址</div><div class="mono small">${(b.addresses || []).length ? esc(b.addresses.join(', ')) : '-'}</div>
                  <div class="k">网关 CIDR</div><div class="mono small">${esc(b.cidr || '-')}</div>
                  <div class="k">绑定接口</div><div>${(b.members || []).length ? b.members.map((m) => '<span class="mono small">' + esc(m) + '</span>').join(', ') : '<span class="muted">无</span>'}</div>
                </div>
                ${b.managed && b.name !== 'va-br0' ? `<div class="actions mt-16"><button class="btn btn-sm btn-danger" onclick="deleteBridge('${esc(b.name)}')">删除网桥</button></div>` : ''}
              </div>`).join('') : '<div class="card empty">未发现网桥</div>'}
          </div>
          <div class="card mt-16">
            <div class="card-title">连接性检查</div>
            ${checks.length ? checks.map((c) => `<div class="check-item"><span class="dot ${c.ok ? 'ok' : 'bad'}"></span><div><strong>${esc(c.name)}</strong><div class="small muted">${esc(c.message)}</div></div></div>`).join('') : '<div class="muted">暂无检查项</div>'}
          </div>
          <div class="card mt-16">
            <div class="card-title">创建桥接网络</div>
            <form id="net-form" class="row">
              <input id="net-name" placeholder="网桥名称，如 va-br1" required pattern="[A-Za-z0-9][A-Za-z0-9_.-]{0,14}" style="max-width:220px;background:#0d1428;border:1px solid var(--border);color:var(--text);border-radius:8px;padding:8px 10px" />
              <input id="net-cidr" placeholder="网关 CIDR，如 192.168.201.1/24" required style="max-width:260px;background:#0d1428;border:1px solid var(--border);color:var(--text);border-radius:8px;padding:8px 10px" />
              <button class="btn btn-primary" type="submit">创建网桥</button>
            </form>
          </div>
          <div class="card mt-16">
            <div class="card-title">宿主机网络接口</div>
            <div class="table-wrap"><table>
              <thead><tr><th>接口</th><th>类型</th><th>状态</th><th>主接口</th><th>MAC</th><th>地址</th></tr></thead>
              <tbody>${ifaces.map((i) => `<tr><td class="mono">${esc(i.name)}</td><td>${esc(i.type)}</td><td>${esc(i.state)}</td><td class="mono">${esc(i.master || '-')}</td><td class="mono small">${esc(i.mac || '-')}</td><td class="mono small">${esc((i.addresses || []).join(', ') || '-')}</td></tr>`).join('')}</tbody>
            </table></div>
          </div>`;
        const form = document.getElementById('net-form');
        if (form) form.onsubmit = async (ev) => {
          ev.preventDefault();
          try {
            await api('/networks', { method: 'POST', body: { name: document.getElementById('net-name').value.trim(), cidr: document.getElementById('net-cidr').value.trim() } });
            toast('网桥已创建', 'ok');
            load();
          } catch (e) { toast(e.message, 'error'); }
        };
      } catch (e) {
        el.innerHTML = `<div class="card"><div class="form-error">${esc(e.message)}</div></div>`;
      }
    };
    state.reload = load;
    await load();
    addTimer(load, 5000);
  }
  async function deleteBridge(name) {
    if (!confirm('确认删除网桥 ' + name + '？')) return;
    try {
      await api('/networks/' + encodeURIComponent(name), { method: 'DELETE' });
      toast('网桥已删除', 'ok');
      if (state.reload) state.reload();
    } catch (e) { toast(e.message, 'error'); }
  }
  window.deleteBridge = deleteBridge;

  // ---------- scheduled tasks ----------
  const scheduleState = { editingId: '', logId: '', schedules: [], formBusy: false };
  const scheduleWeekdays = ['', '周一', '周二', '周三', '周四', '周五', '周六', '周日'];

  function scheduleTypeText(t) {
    const tod = t.timeOfDay || '--:--';
    if (t.scheduleType === 'weekly') return '每周' + (scheduleWeekdays[t.weekday] || ('第' + (t.weekday || '?') + '天')) + ' ' + tod;
    return '每天 ' + tod;
  }
  function scheduleStatusBadge(status) {
    const map = {
      running: ['badge-queued', '运行中'],
      succeeded: ['badge-succeeded', '成功'],
      failed: ['badge-failed', '失败'],
      timeout: ['badge-warning', '超时'],
      cancelled: ['badge-stopped', '已取消'],
      never: ['badge-stopped', '未执行'],
    };
    const key = status || 'never';
    const m = map[key] || ['badge-stopped', key];
    return `<span class="badge ${m[0]}">${esc(m[1])}</span>`;
  }
  function fmtDurationMs(ms) {
    const n = Number(ms || 0);
    if (!isFinite(n) || n <= 0) return '0 ms';
    if (n < 1000) return n + ' ms';
    return (n / 1000).toFixed(1) + ' s';
  }
  function onScheduleTypeChange() {
    const typeEl = document.getElementById('sched-type');
    const wrap = document.getElementById('sched-weekday-wrap');
    if (!typeEl || !wrap) return;
    wrap.style.display = typeEl.value === 'weekly' ? '' : 'none';
  }
  function resetScheduleForm() {
    scheduleState.editingId = '';
    const form = document.getElementById('sched-form');
    if (!form) return;
    const setVal = (id, v) => { const el = document.getElementById(id); if (el) el.value = v; };
    setVal('sched-name', '');
    setVal('sched-desc', '');
    setVal('sched-script', '');
    setVal('sched-type', 'daily');
    setVal('sched-time', '03:00');
    setVal('sched-weekday', '1');
    setVal('sched-timeout', '300');
    setVal('sched-workdir', '');
    const en = document.getElementById('sched-enabled');
    if (en) en.checked = true;
    const title = document.getElementById('sched-form-title');
    if (title) title.textContent = '新建定时任务';
    const btn = document.getElementById('sched-save-btn');
    if (btn) btn.textContent = '创建任务';
    const cancel = document.getElementById('sched-cancel-btn');
    if (cancel) cancel.style.display = 'none';
    const msg = document.getElementById('sched-form-msg');
    if (msg) { msg.textContent = ''; msg.style.color = ''; }
    onScheduleTypeChange();
  }
  function editSchedule(id) {
    const t = (scheduleState.schedules || []).find(function (x) { return x.id === id; });
    if (!t) { toast('未找到定时任务', 'error'); return; }
    scheduleState.editingId = t.id;
    const setVal = (eid, v) => { const el = document.getElementById(eid); if (el) el.value = v; };
    setVal('sched-name', t.name || '');
    setVal('sched-desc', t.description || '');
    setVal('sched-script', t.script || '');
    setVal('sched-type', t.scheduleType || 'daily');
    setVal('sched-time', t.timeOfDay || '03:00');
    setVal('sched-weekday', String(t.weekday || 1));
    setVal('sched-timeout', String(t.timeoutSeconds || 300));
    setVal('sched-workdir', t.workingDir || '');
    const en = document.getElementById('sched-enabled');
    if (en) en.checked = !!t.enabled;
    const title = document.getElementById('sched-form-title');
    if (title) title.textContent = '编辑定时任务';
    const btn = document.getElementById('sched-save-btn');
    if (btn) btn.textContent = '保存修改';
    const cancel = document.getElementById('sched-cancel-btn');
    if (cancel) cancel.style.display = '';
    const msg = document.getElementById('sched-form-msg');
    if (msg) { msg.textContent = ''; msg.style.color = ''; }
    onScheduleTypeChange();
    const formCard = document.querySelector('.sched-form-card');
    if (formCard && formCard.scrollIntoView) formCard.scrollIntoView({ behavior: 'smooth', block: 'start' });
    const nameEl = document.getElementById('sched-name');
    if (nameEl) nameEl.focus();
  }
  async function saveSchedule(ev) {
    if (ev) ev.preventDefault();
    if (scheduleState.formBusy) return;
    const val = (id) => { const el = document.getElementById(id); return el ? el.value : ''; };
    const payload = {
      name: val('sched-name').trim(),
      description: val('sched-desc').trim(),
      script: val('sched-script'),
      scheduleType: val('sched-type'),
      timeOfDay: val('sched-time'),
      weekday: parseInt(val('sched-weekday') || '0', 10) || 0,
      timeoutSeconds: parseInt(val('sched-timeout') || '0', 10) || 0,
      workingDir: val('sched-workdir').trim(),
      enabled: !!(document.getElementById('sched-enabled') && document.getElementById('sched-enabled').checked),
    };
    const msg = document.getElementById('sched-form-msg');
    const setMsg = (text, ok) => { if (msg) { msg.textContent = text; msg.style.color = ok ? '#7ef0a4' : '#fca5a5'; } };
    if (!payload.name) { setMsg('请输入任务名称', false); return; }
    if (!payload.script.trim()) { setMsg('请输入脚本内容', false); return; }
    if (!payload.timeOfDay) { setMsg('请选择执行时间', false); return; }
    const btn = document.getElementById('sched-save-btn');
    scheduleState.formBusy = true;
    if (btn) btn.disabled = true;
    try {
      if (scheduleState.editingId) {
        await api('/schedules/' + encodeURIComponent(scheduleState.editingId), { method: 'PUT', body: payload });
        toast('定时任务已更新', 'ok');
      } else {
        await api('/schedules', { method: 'POST', body: payload });
        toast('定时任务已创建', 'ok');
      }
      resetScheduleForm();
      await loadSchedules();
    } catch (e) {
      setMsg('保存失败：' + e.message, false);
      toast(e.message, 'error');
    } finally {
      scheduleState.formBusy = false;
      if (btn) btn.disabled = false;
    }
  }
  async function loadSchedules() {
    const el = document.getElementById('sched-list');
    if (!el) return;
    try {
      const data = await api('/schedules');
      scheduleState.schedules = data.schedules || [];
      if (!el) return;
      if (!scheduleState.schedules.length) {
        el.innerHTML = '<div class="card empty">暂无定时任务。点击“新建任务”创建每天或每周执行的后台脚本任务。</div>';
        return;
      }
      el.innerHTML = `<div class="table-wrap"><table>
        <thead><tr><th>任务 / 脚本</th><th>调度</th><th>启用</th><th>上次执行</th><th>下次执行</th><th style="min-width:220px">操作</th></tr></thead>
        <tbody>${scheduleState.schedules.map(function (t) {
          const firstLine = String(t.script || '').split('\n').find(function (l) { return l.trim() !== ''; }) || '';
          const exitText = (t.lastExitCode !== undefined && t.lastExitCode !== null) ? ` · 退出码 ${t.lastExitCode}` : '';
          const lastLine = t.lastRunAt
            ? `${fmtTime(t.lastRunAt)} · ${fmtDurationMs(t.lastDurationMs)}${exitText}`
            : '尚未执行';
          return `<tr>
            <td><strong>${esc(t.name)}</strong>${t.description ? `<div class="small muted">${esc(t.description)}</div>` : ''}<div class="small muted mono">${esc(firstLine.slice(0, 90))}</div><div class="small muted">超时 ${esc(t.timeoutSeconds || 0)}s${t.workingDir ? ' · ' + esc(t.workingDir) : ''}</div></td>
            <td><span class="badge badge-info">${esc(scheduleTypeText(t))}</span></td>
            <td><button class="btn btn-sm ${t.enabled ? '' : 'btn-ghost'}" type="button" onclick="toggleSchedule('${esc(t.id)}', ${!t.enabled})">${t.enabled ? '已启用 · 点击停用' : '已停用 · 点击启用'}</button></td>
            <td>${scheduleStatusBadge(t.lastStatus)}<div class="small muted mt-8">${esc(lastLine)}</div>${t.lastError ? `<div class="small" style="color:#fca5a5">${esc(t.lastError)}</div>` : ''}<div class="small muted">累计 ${esc(t.runCount || 0)} 次</div></td>
            <td class="small muted">${t.enabled && t.nextRunAt ? esc(fmtTime(t.nextRunAt)) : '—'}</td>
            <td><div class="sched-actions">
              <button class="btn btn-sm" type="button" onclick="editSchedule('${esc(t.id)}')">编辑</button>
              <button class="btn btn-sm" type="button" onclick="runSchedule('${esc(t.id)}')">立即执行</button>
              <button class="btn btn-sm" type="button" onclick="showScheduleLogs('${esc(t.id)}')">日志</button>
              <button class="btn btn-sm btn-danger" type="button" onclick="deleteSchedule('${esc(t.id)}')">删除</button>
            </div></td>
          </tr>`;
        }).join('')}</tbody></table></div>`;
    } catch (e) {
      if (el) el.innerHTML = `<div class="card"><div class="form-error">${esc(e.message)}</div></div>`;
    }
  }
  async function toggleSchedule(id, enabled) {
    try {
      await api('/schedules/' + encodeURIComponent(id) + '/enabled', { method: 'PUT', body: { enabled: !!enabled } });
      toast(enabled ? '定时任务已启用' : '定时任务已停用', 'ok');
      await loadSchedules();
    } catch (e) { toast(e.message, 'error'); }
  }
  async function runSchedule(id) {
    try {
      const resp = await api('/schedules/' + encodeURIComponent(id) + '/run', { method: 'POST' });
      toast('已提交执行：任务 ' + String((resp && resp.taskId) || '').slice(0, 12), 'ok');
      await loadSchedules();
      if (scheduleState.logId === id) setTimeout(loadScheduleLogs, 900);
    } catch (e) { toast(e.message, 'error'); }
  }
  async function deleteSchedule(id) {
    const t = (scheduleState.schedules || []).find(function (x) { return x.id === id; });
    const name = t ? t.name : id;
    if (!window.confirm('确定删除定时任务“' + name + '”及其运行日志？')) return;
    try {
      await api('/schedules/' + encodeURIComponent(id), { method: 'DELETE' });
      toast('定时任务已删除', 'ok');
      if (scheduleState.editingId === id) resetScheduleForm();
      if (scheduleState.logId === id) { scheduleState.logId = ''; const box = document.getElementById('sched-logs'); if (box) box.innerHTML = ''; }
      await loadSchedules();
    } catch (e) { toast(e.message, 'error'); }
  }
  async function loadScheduleLogs() {
    const id = scheduleState.logId;
    const box = document.getElementById('sched-logs');
    if (!id || !box) return;
    try {
      const data = await api('/schedules/' + encodeURIComponent(id) + '/runs?limit=20');
      if (scheduleState.logId !== id) return;
      const t = (scheduleState.schedules || []).find(function (x) { return x.id === id; });
      const runs = data.runs || [];
      box.innerHTML = `<div class="card">
        <div class="card-title"><span>运行日志 · ${esc(t ? t.name : id)}</span><button class="btn btn-sm" type="button" onclick="closeScheduleLogs()">关闭日志</button></div>
        ${runs.length ? runs.map(function (r) {
          const exit = (r.exitCode !== undefined && r.exitCode !== null) ? ` · 退出码 ${r.exitCode}` : '';
          return `<div class="sched-run">
            <div class="row"><strong>${scheduleStatusBadge(r.status)}</strong><span class="small muted">${esc(fmtTime(r.startedAt))} · ${r.trigger === 'manual' ? '手动触发' : '定时触发'} · 耗时 ${esc(fmtDurationMs(r.durationMs))}${esc(exit)}</span></div>
            ${r.error ? `<div class="small" style="color:#fca5a5;margin-top:6px">${esc(r.error)}</div>` : ''}
            <pre>${esc(r.output || '(无输出)')}</pre>
          </div>`;
        }).join('') : '<div class="empty">暂无运行记录</div>'}
      </div>`;
    } catch (e) {
      if (box) box.innerHTML = `<div class="card"><div class="form-error">${esc(e.message)}</div></div>`;
    }
  }
  function showScheduleLogs(id) {
    scheduleState.logId = id;
    const box = document.getElementById('sched-logs');
    if (box) box.innerHTML = '<div class="card"><div class="empty">加载运行日志…</div></div>';
    loadScheduleLogs();
  }
  function closeScheduleLogs() {
    scheduleState.logId = '';
    const box = document.getElementById('sched-logs');
    if (box) box.innerHTML = '';
  }
  window.onScheduleTypeChange = onScheduleTypeChange;
  window.saveSchedule = saveSchedule;
  window.resetScheduleForm = resetScheduleForm;
  window.editSchedule = editSchedule;
  window.toggleSchedule = toggleSchedule;
  window.runSchedule = runSchedule;
  window.deleteSchedule = deleteSchedule;
  window.showScheduleLogs = showScheduleLogs;
  window.closeScheduleLogs = closeScheduleLogs;

  async function viewSchedules() {
    scheduleState.editingId = '';
    scheduleState.logId = '';
    renderShell('schedules', '定时任务', `
      <div class="page-head">
        <div><h1>定时任务</h1><p>后台定时执行自定义 Shell 脚本：支持每天或每周指定时间、启用/停用、修改、删除、立即执行与运行日志</p></div>
        <div class="actions">
          <button class="btn" type="button" onclick="resetScheduleForm()">新建任务</button>
          <button class="btn" type="button" onclick="refreshCurrentView()">刷新</button>
        </div>
      </div>
      <div class="card sched-form-card">
        <div class="card-title"><span id="sched-form-title">新建定时任务</span><span class="small muted">通过 /bin/sh -c 执行 · 脚本以 virtagentd 服务权限运行</span></div>
        <form id="sched-form" class="form-grid" onsubmit="saveSchedule(event)">
          <div class="field"><label>任务名称</label><input id="sched-name" maxlength="120" required placeholder="例如：每日清理临时文件" /></div>
          <div class="field"><label>调度类型</label><select id="sched-type" onchange="onScheduleTypeChange()"><option value="daily">每天</option><option value="weekly">每周</option></select></div>
          <div class="field"><label>执行时间（24 小时制）</label><input id="sched-time" type="time" required value="03:00" /></div>
          <div class="field" id="sched-weekday-wrap" style="display:none"><label>星期</label><select id="sched-weekday"><option value="1">周一</option><option value="2">周二</option><option value="3">周三</option><option value="4">周四</option><option value="5">周五</option><option value="6">周六</option><option value="7">周日</option></select></div>
          <div class="field"><label>超时时间（秒）</label><input id="sched-timeout" type="number" min="1" max="3600" value="300" /></div>
          <div class="field"><label>工作目录（可选，绝对路径）</label><input id="sched-workdir" placeholder="例如 /data 或留空" /></div>
          <div class="field field-full"><label>描述（可选）</label><input id="sched-desc" maxlength="2000" placeholder="任务用途说明" /></div>
          <div class="field field-full"><label>脚本内容</label><textarea id="sched-script" class="sched-script" rows="8" required placeholder="#!/bin/sh&#10;echo &quot;hello from scheduled task&quot;"></textarea><div class="hint">可直接输入 Shell 脚本；环境变量 VIRTAGENT_SCHEDULE_ID / NAME / RUN_ID / TRIGGER 可用；单次输出最多保留 16 KiB。</div></div>
          <div class="field field-full"><label class="check-row"><input type="checkbox" id="sched-enabled" checked /> 创建后立即启用</label></div>
          <div class="field field-full"><div class="row">
            <button class="btn btn-primary" type="submit" id="sched-save-btn">创建任务</button>
            <button class="btn" type="button" id="sched-cancel-btn" onclick="resetScheduleForm()" style="display:none">取消编辑</button>
            <span id="sched-form-msg" class="small"></span>
          </div></div>
        </form>
      </div>
      <div id="sched-list" class="mt-16"><div class="card empty">加载中…</div></div>
      <div id="sched-logs" class="mt-16"></div>`);
    resetScheduleForm();
    state.reload = loadSchedules;
    await loadSchedules();
    addTimer(function () { loadSchedules(); }, 3000);
  }

  // ---------- tasks ----------
  async function viewTasks() {
    renderShell('tasks', '任务中心', `
      <div class="page-head">
        <div><h1>任务中心</h1><p>异步任务进度、状态与错误信息（每 2 秒自动刷新）</p></div>
        <div class="actions"><button class="btn" onclick="refreshCurrentView()">刷新</button></div>
      </div>
      <div id="task-list"><div class="empty">加载中…</div></div>`);
    const load = async () => {
      const el = document.getElementById('task-list');
      if (!el) return;
      try {
        const data = await api('/tasks?limit=100');
        const tasks = data.tasks || [];
        if (!tasks.length) { el.innerHTML = '<div class="card empty">暂无任务记录</div>'; return; }
        el.innerHTML = `<div class="table-wrap"><table>
          <thead><tr><th>类型 / 资源</th><th>状态</th><th style="min-width:180px">进度</th><th>消息 / 错误</th><th>操作者</th><th>创建时间</th><th>操作</th></tr></thead>
          <tbody>${tasks.map((t) => `<tr>
            <td><strong>${esc(t.type)}</strong><div class="small muted mono">${esc(t.id)}</div><div class="small muted">${esc(t.resourceType || '')} ${esc(t.resourceName || '')}</div></td>
            <td>${statusBadge(t.status)}</td>
            <td><div class="row"><div class="progress sm" style="flex:1;min-width:100px"><div style="width:${Math.max(0, Math.min(100, t.progress || 0))}%"></div></div><span class="small mono">${t.progress || 0}%</span></div></td>
            <td>${t.error ? `<span style="color:#fca5a5">${esc(t.error)}</span>` : `<span class="small muted">${esc(t.message || '')}</span>`}
              ${t.steps && t.steps.length ? `<div class="small muted">${esc(t.steps[t.steps.length - 1].message || '')}</div>` : ''}</td>
            <td class="small">${esc(t.actor || '-')}</td>
            <td class="small muted">${fmtTime(t.createdAt)}</td>
            <td>${(t.status === 'queued' || t.status === 'running') ? `<button class="btn btn-sm" onclick="cancelTask('${esc(t.id)}')">取消</button>` : (t.resourceType === 'vm' && t.resourceId ? `<a href="#/vms/${encodeURIComponent(t.resourceId)}">查看</a>` : '')}</td>
          </tr>`).join('')}</tbody></table></div>`;
      } catch (e) { el.innerHTML = `<div class="card"><div class="form-error">${esc(e.message)}</div></div>`; }
    };
    state.reload = load;
    await load();
    addTimer(load, 2000);
  }
  async function cancelTask(id) {
    try { await api('/tasks/' + encodeURIComponent(id) + '/cancel', { method: 'POST' }); toast('已发送取消请求', 'ok'); }
    catch (e) { toast(e.message, 'error'); }
    if (state.reload) state.reload();
  }
  window.cancelTask = cancelTask;

  // ---------- online system update ----------
  const sleepMs = (ms) => new Promise((r) => setTimeout(r, ms));
  function cmpVersion(a, b) {
    const pa = String(a || '').match(/\d+/g) || [];
    const pb = String(b || '').match(/\d+/g) || [];
    const n = Math.max(pa.length, pb.length, 4);
    for (let i = 0; i < n; i++) {
      const x = parseInt(pa[i] || '0', 10);
      const y = parseInt(pb[i] || '0', 10);
      if (x !== y) return x < y ? -1 : 1;
    }
    const sa = String(a || ''), sb = String(b || '');
    return sa === sb ? 0 : (sa < sb ? -1 : 1);
  }
  function updateOpBadge(status) {
    const map = {
      running: ['badge-queued', '进行中'],
      success: ['badge-succeeded', '成功'],
      failed: ['badge-failed', '失败'],
    };
    const m = map[status] || ['badge-stopped', status || '未知'];
    return `<span class="badge ${m[0]}">${esc(m[1])}</span>`;
  }
  function updateActionLabel(action) {
    return action === 'rollback' ? '回退' : '升级';
  }

  async function viewUpdate() {
    renderShell('update', '系统更新', `
      <div class="page-head">
        <div><h1>在线更新</h1><p>配置 HTTP/HTTPS 更新源，按版本升级或回退；更新包同时更新内核与全部系统文件，失败自动回滚</p></div>
        <div class="actions"><button class="btn" onclick="refreshCurrentView()">刷新</button></div>
      </div>
      <div id="update-page">
        <div id="update-reconnect" class="form-error mb-16" style="display:none"></div>
        <div class="card" id="update-overview-card">
          <div class="card-title">版本与状态</div>
          <div id="update-overview"><div class="empty">加载中…</div></div>
        </div>
        <div class="card">
          <div class="card-title">更新源配置</div>
          <form id="update-source-form">
            <div class="form-grid">
              <div class="field field-full">
                <label for="update-source-url">更新源地址（HTTP/HTTPS 文件服务器目录）</label>
                <input id="update-source-url" type="url" placeholder="http://192.168.1.10/virtagentos/updates/" autocomplete="off" />
                <span class="hint">该目录需提供 index.json 及其中列出的 zip 更新包（例如 virtagentos-0.2.0-x86_64-update.zip，含 manifest.json 与 rootfs.tar.gz）。</span>
              </div>
              <div class="field field-full">
                <label class="check-row"><input id="update-auto-reboot" type="checkbox" /> <span>更新成功后自动重启系统</span></label>
                <span class="hint">开启后升级/回退成功会在约 5 秒后自动重启；关闭时仅提示需要重启。无论开关如何，成功提示都会明确要求重启以完成更新。</span>
              </div>
            </div>
            <div id="update-source-msg" class="form-error mt-8" style="display:none"></div>
            <div class="actions mt-16">
              <button class="btn btn-primary" type="submit" id="update-save-btn">保存更新源配置</button>
              <button class="btn" type="button" id="update-check-btn">检查更新</button>
              <span class="small muted">更新前自动备份当前文件；应用失败自动回退；删除/回滚前请确认虚拟机数据已妥善保存。</span>
            </div>
          </form>
        </div>
        <div id="update-notice" class="card update-notice" style="display:none"></div>
        <div class="card">
          <div class="card-title">可用版本 <span class="small muted">来自更新源 index.json</span></div>
          <div id="update-available-list"><div class="empty">加载中…</div></div>
        </div>
        <div class="card">
          <div class="card-title">本地备份 <span class="small muted">每次更新前自动保存，可离线回退</span></div>
          <div id="update-backups-list"><div class="empty">暂无本地备份</div></div>
        </div>
        <div class="card">
          <div class="card-title">更新历史</div>
          <div id="update-history-list"><div class="empty">暂无更新记录</div></div>
        </div>
      </div>`);

    let info = null;
    let sourceDirty = false;
    let initialized = false;
    let checking = false;
    let acting = false;
    let autoCheckedFor = '';
    let transient = null;
    let opHint = null;

    const el = (id) => document.getElementById(id);
    const setSourceMsg = function (text, ok) {
      const m = el('update-source-msg');
      if (!m) return;
      if (!text) { m.style.display = 'none'; m.textContent = ''; return; }
      m.textContent = text;
      m.style.display = 'block';
      m.style.color = ok ? '#bbf7d0' : '#fca5a5';
      m.style.background = ok ? 'rgba(34,197,94,0.1)' : 'rgba(239,68,68,0.1)';
      m.style.borderColor = ok ? 'rgba(34,197,94,0.35)' : 'rgba(239,68,68,0.3)';
    };

    const renderOverview = function () {
      const o = info;
      const box = el('update-overview');
      if (!o || !box) return;
      const latest = o.latest || '';
      const hasUpgrade = latest && cmpVersion(latest, o.installedVersion) > 0;
      const rows = [];
      rows.push(`<div class="k">运行版本</div><div><strong class="mono" id="update-current-version">${esc(o.runningVersion || '-')}</strong></div>`);
      rows.push(`<div class="k">已安装版本</div><div><strong class="mono" id="update-installed-version">${esc(o.installedVersion || '-')}</strong>${o.installedVersion && o.installedVersion !== o.runningVersion ? ' <span class="badge badge-warning">待重启生效</span>' : ''}</div>`);
      rows.push(`<div class="k">最新可用版本</div><div><strong class="mono" id="update-latest-version">${esc(latest || '-')}</strong>${hasUpgrade ? ' <span class="badge badge-info">发现新版本</span>' : ''}</div>`);
      rows.push(`<div class="k">更新源</div><div class="mono small">${esc(o.sourceUrl || '未配置')}</div>`);
      rows.push(`<div class="k">更新根目录</div><div class="mono small">${esc(o.updateRoot || '-')}</div>`);
      rows.push(`<div class="k">自动重启</div><div>${o.autoReboot ? '开启' : '关闭'}</div>`);
      let stateHtml = '<span class="badge badge-running">空闲</span>';
      if (o.busy || acting) stateHtml = '<span class="badge badge-queued">更新进行中</span>';
      else if (o.rebootRequired) stateHtml = '<span class="badge badge-warning">等待重启以完成更新</span>';
      if (o.indexError) stateHtml += ` <span class="small" style="color:#fca5a5">${esc(o.indexError)}</span>`;
      rows.push(`<div class="k">当前状态</div><div id="update-state-badge">${stateHtml}</div>`);
      box.innerHTML = `<div class="kv">${rows.join('')}</div>`;
    };

    const renderNotice = function () {
      const box = el('update-notice');
      if (!box) return;
      const parts = [];
      const o = info || {};
      const last = o.lastOperation;
      if (transient && transient.text) {
        const isErr = transient.kind === 'error';
        parts.push(`<div class="update-banner ${isErr ? 'update-banner-error' : 'update-banner-ok'}" id="update-transient-msg"><strong>${isErr ? '操作失败' : '提示'}</strong>：${esc(transient.text)}</div>`);
      }
      if (opHint) {
        const pct = Math.max(0, Math.min(100, Number(opHint.progress || 0)));
        parts.push(`<div class="update-progress-line"><div class="small"><strong>正在执行系统更新操作</strong> <span id="update-op-hint">${esc(opHint.message || '')}</span> <span class="mono small">${pct}%</span></div><div class="progress mt-8"><div style="width:${pct}%"></div></div></div>`);
      }
      if (last) {
        const label = updateActionLabel(last.action);
        if (last.status === 'failed') {
          const rollbackNote = last.rolledBack ? '<div class="small mt-8"><strong>已自动回滚到原版本 ' + esc(last.fromVersion) + '</strong></div>' : '';
          parts.push(`<div class="update-banner update-banner-error" id="update-last-op"><strong>最近一次${label}失败</strong>（${esc(last.fromVersion || '-')} → ${esc(last.toVersion || '-')}）：${esc(last.error || last.message || '未知错误')}${rollbackNote}<div class="small muted mt-8">${fmtTime(last.finishedAt || last.startedAt)}</div></div>`);
        } else if (last.status === 'success' && last.rebootRequired && !last.bootCompleted) {
          parts.push(`<div class="update-banner update-banner-warn" id="update-last-op"><strong>${label}成功，需要重启系统以完成更新</strong>：${esc(last.message || '')}<div class="small muted mt-8">${esc(last.fromVersion || '-')} → ${esc(last.toVersion || '-')} · ${fmtTime(last.finishedAt || last.startedAt)}${last.rebootSimulated ? ' · 沙箱/模拟环境未执行真实重启' : ''}</div></div>`);
        } else if (last.status === 'success') {
          parts.push(`<div class="update-banner update-banner-ok" id="update-last-op"><strong>${label}完成</strong>：${esc(last.message || '已运行新版本')}<div class="small muted mt-8">${esc(last.fromVersion || '-')} → ${esc(last.toVersion || '-')} · ${fmtTime(last.finishedAt || last.startedAt)}</div></div>`);
        }
      }
      if (!parts.length) {
        box.style.display = 'none';
        box.innerHTML = '';
        return;
      }
      box.style.display = 'block';
      box.innerHTML = parts.join('');
    };

    const renderAvailable = function () {
      const box = el('update-available-list');
      if (!box) return;
      const o = info || {};
      const busy = !!(o.busy || acting || checking);
      if (!o.sourceUrl) {
        box.innerHTML = '<div class="empty">请先配置并保存更新源地址，然后点击「检查更新」。</div>';
        return;
      }
      if (o.indexError) {
        box.innerHTML = `<div class="form-error">更新源检查失败：${esc(o.indexError)}</div><div class="small muted mt-8">请确认更新源地址可访问且 index.json 格式正确。</div>`;
        return;
      }
      const list = o.available || [];
      if (!list.length) {
        box.innerHTML = '<div class="empty">暂无可用版本，点击「检查更新」从更新源获取版本列表。</div>';
        return;
      }
      box.innerHTML = `<div class="table-wrap"><table>
        <thead><tr><th>版本</th><th>发布时间</th><th>大小</th><th>说明</th><th class="right">操作</th></tr></thead>
        <tbody>${list.map((p) => {
          const ver = p.version;
          const isRunning = ver === o.runningVersion;
          const isInstalled = ver === o.installedVersion;
          let action = '';
          if (isRunning && isInstalled) {
            action = '<span class="badge badge-running">当前版本</span>';
          } else if (isInstalled) {
            action = '<span class="badge badge-warning">已安装，待重启</span>';
          } else if (cmpVersion(ver, o.installedVersion) < 0) {
            action = `<button class="btn btn-sm" data-update-action="rollback" data-version="${esc(ver)}" onclick='updateRollbackVersion(${JSON.stringify(ver)}, false)' ${busy ? 'disabled' : ''}>回退到此版本</button>`;
          } else {
            action = `<button class="btn btn-sm btn-primary" data-update-action="apply" data-version="${esc(ver)}" onclick='updateApplyVersion(${JSON.stringify(ver)})' ${busy ? 'disabled' : ''}>升级到此版本</button>`;
          }
          const marks = [];
          if (p.current) marks.push('<span class="badge badge-running">运行中</span>');
          if (p.installed && !p.current) marks.push('<span class="badge badge-warning">已安装</span>');
          return `<tr>
            <td><strong class="mono">${esc(ver)}</strong> ${marks.join(' ')}</td>
            <td class="small muted">${esc(p.releasedAt || '-')}</td>
            <td class="small muted">${p.size ? esc(fmtBytes(p.size)) : '-'}</td>
            <td class="small">${esc(p.notes || '')}</td>
            <td class="right">${action}</td>
          </tr>`;
        }).join('')}</tbody></table></div>`;
    };

    const renderBackups = function () {
      const box = el('update-backups-list');
      if (!box) return;
      const o = info || {};
      const busy = !!(o.busy || acting || checking);
      const list = o.backups || [];
      if (!list.length) {
        box.innerHTML = '<div class="empty">暂无本地备份</div>';
        return;
      }
      box.innerHTML = `<div class="table-wrap"><table>
        <thead><tr><th>备份版本（回退目标）</th><th>更新到</th><th>创建时间</th><th>文件数</th><th class="right">操作</th></tr></thead>
        <tbody>${list.map((b) => `<tr>
          <td><strong class="mono">${esc(b.fromVersion || '-')}</strong></td>
          <td class="mono small">${esc(b.toVersion || '-')}</td>
          <td class="small muted">${esc(b.createdAt || '-')}</td>
          <td class="small muted">覆盖 ${esc(String(b.existingCount || 0))} · 新增 ${esc(String(b.addedCount || 0))}</td>
          <td class="right"><button class="btn btn-sm" data-update-action="rollback-local" data-version="${esc(b.fromVersion)}" onclick='updateRollbackVersion(${JSON.stringify(b.fromVersion)}, true)' ${busy ? 'disabled' : ''}>从备份回退到 ${esc(b.fromVersion)}</button></td>
        </tr>`).join('')}</tbody></table></div>`;
    };

    const renderHistory = function () {
      const box = el('update-history-list');
      if (!box) return;
      const o = info || {};
      const list = o.history || [];
      if (!list.length) {
        box.innerHTML = '<div class="empty">暂无更新记录</div>';
        return;
      }
      box.innerHTML = `<div class="table-wrap"><table>
        <thead><tr><th>时间</th><th>操作</th><th>版本变化</th><th>状态</th><th>结果 / 错误</th></tr></thead>
        <tbody>${list.slice(0, 20).map((h) => {
          const flags = [];
          if (h.rolledBack) flags.push('<span class="badge badge-warning">已自动回滚</span>');
          if (h.rebootRequired && !h.bootCompleted) flags.push('<span class="badge badge-info">需重启</span>');
          if (h.bootCompleted) flags.push('<span class="badge badge-running">已重启完成</span>');
          return `<tr>
            <td class="small muted">${fmtTime(h.finishedAt || h.startedAt)}</td>
            <td>${esc(updateActionLabel(h.action))}</td>
            <td class="mono small">${esc(h.fromVersion || '-')} → ${esc(h.toVersion || '-')}</td>
            <td>${updateOpBadge(h.status)} ${flags.join(' ')}</td>
            <td class="small">${h.error ? `<span style="color:#fca5a5">${esc(h.error)}</span>` : esc(h.message || '')}</td>
          </tr>`;
        }).join('')}</tbody></table></div>`;
    };

    const renderAll = function () {
      renderOverview();
      renderNotice();
      renderAvailable();
      renderBackups();
      renderHistory();
    };

    const syncSourceForm = function (force) {
      if (!info) return;
      const urlEl = el('update-source-url');
      const rbEl = el('update-auto-reboot');
      if (!urlEl || !rbEl) return;
      if (force || !sourceDirty) {
        urlEl.value = info.sourceUrl || '';
        rbEl.checked = !!info.autoReboot;
      }
    };

    const loadUpdate = async function () {
      try {
        const data = await api('/system/update');
        info = data;
        const rc = el('update-reconnect');
        if (rc) rc.style.display = 'none';
        syncSourceForm(!initialized);
        initialized = true;
        renderAll();
        if (info.sourceUrl && !info.available.length && !info.indexCheckedAt && autoCheckedFor !== info.sourceUrl) {
          autoCheckedFor = info.sourceUrl;
          checkUpdate(true);
        }
      } catch (e) {
        const rc = el('update-reconnect');
        if (rc) {
          rc.style.display = 'block';
          rc.textContent = '无法连接管理 API（系统可能正在重启以完成更新），正在自动重试… ' + (e.message || '');
        }
      }
    };

    const checkUpdate = async function (silent) {
      if (checking) return;
      const urlEl = el('update-source-url');
      const rbEl = el('update-auto-reboot');
      const url = urlEl ? urlEl.value.trim() : '';
      if (!url && !(info && info.sourceUrl)) {
        setSourceMsg('请先填写更新源地址并保存', false);
        return;
      }
      checking = true;
      setSourceMsg(silent ? '' : '正在检查更新源…', true);
      renderAvailable();
      try {
        const body = {};
        if (sourceDirty || url !== ((info && info.sourceUrl) || '')) {
          body.sourceUrl = url;
          body.autoReboot = !!(rbEl && rbEl.checked);
        }
        const data = await api('/system/update/check', { method: 'POST', body: body });
        info = data;
        sourceDirty = false;
        syncSourceForm(true);
        setSourceMsg(`检查完成：发现 ${(info.available || []).length} 个可用版本`, true);
        if (info.indexError) setSourceMsg('更新源检查失败：' + info.indexError, false);
        renderAll();
      } catch (e) {
        setSourceMsg('检查更新失败：' + e.message, false);
        if (silent) transient = { kind: 'error', text: '检查更新失败：' + e.message };
        try { info = await api('/system/update'); syncSourceForm(false); } catch (_) { /* ignore */ }
        renderAll();
      } finally {
        checking = false;
        renderAvailable();
      }
    };

    const waitUpdateTask = async function (taskId, version) {
      while (true) {
        let t;
        try {
          t = await api('/tasks/' + encodeURIComponent(taskId));
        } catch (e) {
          opHint = { progress: 99, message: '系统可能正在重启，等待管理服务恢复…' };
          renderNotice();
          await sleepMs(1500);
          await loadUpdate();
          continue;
        }
        opHint = { progress: t.progress || 0, message: t.message || '' };
        renderNotice();
        if (['succeeded', 'failed', 'cancelled'].includes(t.status)) {
          opHint = null;
          if (t.status === 'failed') {
            const msg = t.error || t.message || '操作失败';
            transient = { kind: 'error', text: msg };
            toast(msg, 'error');
          } else if (t.status === 'cancelled') {
            transient = { kind: 'error', text: '更新任务已取消' };
          } else {
            transient = null;
            toast('系统更新操作已完成', 'ok');
          }
          return t;
        }
        await sleepMs(700);
      }
    };

    const runUpdateAction = async function (kind, version, localBackup) {
      if (acting) return;
      const label = kind === 'apply' ? '升级' : '回退';
      if (!confirm(`确认${label}到版本 ${version}？系统将更新全部系统文件（含内核），成功后需要重启系统；失败将自动回滚。`)) return;
      acting = true;
      transient = null;
      setSourceMsg('');
      try {
        let resp;
        if (kind === 'apply') {
          resp = await api('/system/update/apply', { method: 'POST', body: { version: version } });
        } else {
          resp = await api('/system/update/rollback', { method: 'POST', body: { version: version, localBackup: !!localBackup } });
        }
        toast(`已开始${label}到版本 ${version}`, 'ok');
        renderAll();
        await waitUpdateTask(resp.taskId, version);
      } catch (e) {
        transient = { kind: 'error', text: `${label}到版本 ${version}失败：${e.message}` };
        toast(e.message, 'error');
      } finally {
        acting = false;
        opHint = null;
        await loadUpdate();
      }
    };

    window.updateApplyVersion = function (version) { runUpdateAction('apply', version, false); };
    window.updateRollbackVersion = function (version, localBackup) { runUpdateAction('rollback', version, !!localBackup); };

    const urlEl = el('update-source-url');
    const rbEl = el('update-auto-reboot');
    if (urlEl) urlEl.addEventListener('input', function () { sourceDirty = true; setSourceMsg('', true); });
    if (rbEl) rbEl.addEventListener('change', function () { sourceDirty = true; });
    const checkBtn = el('update-check-btn');
    if (checkBtn) checkBtn.addEventListener('click', function () { checkUpdate(false); });
    const form = el('update-source-form');
    if (form) {
      form.onsubmit = async function (ev) {
        ev.preventDefault();
        const url = urlEl ? urlEl.value.trim() : '';
        const autoReboot = !!(rbEl && rbEl.checked);
        setSourceMsg('正在保存更新源配置…', true);
        try {
          const saved = await api('/system/update/config', { method: 'PUT', body: { sourceUrl: url, autoReboot: autoReboot } });
          info = saved;
          sourceDirty = false;
          syncSourceForm(true);
          setSourceMsg('更新源配置已保存', true);
          toast('更新源配置已保存', 'ok');
          renderAll();
          if (info.sourceUrl) await checkUpdate(true);
        } catch (e) {
          setSourceMsg('保存失败：' + e.message, false);
          toast(e.message, 'error');
        }
      };
    }

    state.reload = loadUpdate;
    await loadUpdate();
    addTimer(loadUpdate, 2500);
  }

  // ---------- resource monitor ----------
  const monitorState = { window: '1h', policySig: '', policyDirty: false, sampleBusy: false };

  function monPct(v) {
    const n = Number(v || 0);
    if (!isFinite(n)) return 0;
    return Math.max(0, Math.min(100, n));
  }
  function monBarRow(pct, small) {
    const p = monPct(pct);
    const cls = p >= 95 ? ' danger' : p >= 80 ? ' warn' : '';
    return `<div class="bar-row"><div class="progress${small ? ' sm' : ''}${cls}"><div style="width:${p.toFixed(1)}%"></div></div><span class="mono small">${p.toFixed(1)}%</span></div>`;
  }
  function markMonitorGovernorDirty() { monitorState.policyDirty = true; }
  function setMonitorWindow(value) {
    monitorState.window = value || '1h';
    loadMonitorHistory().catch(function () {});
  }
  function monitorChart(title, points, series, opts) {
    opts = opts || {};
    const fmtVal = opts.format || function (v) { return Number(v || 0).toFixed(1) + '%'; };
    const fmtAxis = opts.axisFormat || fmtVal;
    if (!points || !points.length) {
      return `<div class="mon-chart"><div class="mon-chart-head"><strong>${esc(title)}</strong></div><div class="mon-chart-empty">暂无历史数据</div></div>`;
    }
    const w = 520, h = 150, padL = 46, padR = 10, padT = 12, padB = 24;
    let minT = Infinity, maxT = -Infinity, maxV = 0;
    points.forEach(function (p) {
      const t = new Date(p.time).getTime();
      if (!isNaN(t)) { if (t < minT) minT = t; if (t > maxT) maxT = t; }
      series.forEach(function (s) {
        const v = Number(p[s.key] || 0);
        if (isFinite(v) && v > maxV) maxV = v;
      });
    });
    if (!isFinite(minT)) { minT = 0; maxT = 1; }
    const span = Math.max(1, maxT - minT);
    const yMax = opts.max != null ? opts.max : Math.max(1, maxV * 1.2);
    const sx = function (t) { return padL + ((t - minT) / span) * (w - padL - padR); };
    const sy = function (v) { return (h - padB) - Math.min(1, Math.max(0, Number(v || 0) / yMax)) * (h - padT - padB); };
    let svg = '';
    for (let i = 0; i <= 2; i++) {
      const y = padT + ((h - padT - padB) * i) / 2;
      const val = yMax * (1 - i / 2);
      svg += `<line class="grid-line" x1="${padL}" y1="${y.toFixed(1)}" x2="${w - padR}" y2="${y.toFixed(1)}"/>`;
      svg += `<text class="axis-text" x="${padL - 5}" y="${(y + 3).toFixed(1)}" text-anchor="end">${esc(fmtAxis(val))}</text>`;
    }
    svg += `<text class="axis-text" x="${padL}" y="${h - 7}" text-anchor="start">${esc(fmtTimeShort(points[0].time))}</text>`;
    svg += `<text class="axis-text" x="${w - padR}" y="${h - 7}" text-anchor="end">${esc(fmtTimeShort(points[points.length - 1].time))}</text>`;
    series.forEach(function (s) {
      const pts = points.map(function (p) {
        const t = new Date(p.time).getTime();
        return sx(isNaN(t) ? minT : t).toFixed(1) + ',' + sy(p[s.key]).toFixed(1);
      }).join(' ');
      svg += `<polyline fill="none" stroke="${esc(s.color)}" stroke-width="2" stroke-linejoin="round" stroke-linecap="round" points="${pts}"/>`;
    });
    const last = points[points.length - 1] || {};
    const legend = series.map(function (s) {
      return `<span><span class="chart-dot" style="background:${esc(s.color)}"></span>${esc(s.label)} ${esc(fmtVal(last[s.key]))}</span>`;
    }).join('');
    return `<div class="mon-chart"><div class="mon-chart-head"><strong>${esc(title)}</strong><span class="small muted chart-legend">${legend}</span></div><svg viewBox="0 0 ${w} ${h}" role="img" aria-label="${esc(title)}">${svg}</svg></div>`;
  }

  function updateMonitorPolicy(policy) {
    policy = policy || {};
    const info = document.getElementById('mon-policy-info');
    const sel = document.getElementById('mon-governor');
    const btn = document.getElementById('mon-governor-save');
    if (!info || !sel) return;
    const supported = !!policy.supported;
    const govs = (policy.availableGovernors || []).slice();
    const sig = String(supported) + '|' + govs.join(',');
    if (monitorState.policySig !== sig) {
      monitorState.policySig = sig;
      sel.innerHTML = govs.length
        ? govs.map(function (g) { return `<option value="${esc(g)}">${esc(g)}</option>`; }).join('')
        : '<option value="">不可用</option>';
    }
    if (supported) {
      sel.disabled = false;
      if (btn) btn.disabled = false;
      if (!monitorState.policyDirty && document.activeElement !== sel) {
        sel.value = policy.governor || govs[0] || '';
      }
      const cpus = (policy.cpus || []).map(function (c) { return `CPU${esc(c.core)}: ${esc(c.governor || '-')}`; }).join(' · ');
      const range = policy.minFrequencyKHz || policy.maxFrequencyKHz
        ? `${fmtFreq(Number(policy.minFrequencyKHz || 0) / 1000)} ~ ${fmtFreq(Number(policy.maxFrequencyKHz || 0) / 1000)}`
        : '—';
      info.innerHTML = `<div class="kv">
        <div class="k">当前策略</div><div><strong>${esc(policy.governor || '-')}</strong></div>
        <div class="k">调频驱动</div><div>${esc(policy.driver || '-')}</div>
        <div class="k">可用策略</div><div>${esc(govs.join(', ') || '-')}</div>
        <div class="k">频率范围</div><div>${esc(range)}</div>
        <div class="k">各 CPU 策略</div><div class="small mono">${cpus || '-'}</div>
      </div>`;
    } else {
      sel.disabled = true;
      if (btn) btn.disabled = true;
      sel.innerHTML = '<option value="">当前系统不支持</option>';
      info.innerHTML = `<div class="update-banner update-banner-warn">${esc(policy.message || '当前系统未提供 cpufreq 接口，无法设置 CPU 调度策略。')}</div>`;
    }
  }

  function renderMonitorSnapshot(s) {
    if (!document.getElementById('mon-summary')) return;
    s = s || {};
    const cpu = s.cpu || {}, mem = s.memory || {}, net = s.network || {}, disk = s.disk || {};
    const osInfo = s.os || {}, hw = s.hardware || {}, sw = s.software || {}, settings = s.settings || {};
    const cfg = s.config || {}, sysCfg = cfg.system || {};
    const cores = cpu.cores || [];
    const nics = net.interfaces || [];
    const filesystems = disk.filesystems || [];
    const tempList = s.temperatures || [];
    const services = sw.services || [];
    const cfgSnap = cfg.cpuPolicy || {};

    document.getElementById('mon-summary').innerHTML = `
      <div class="card stat"><div class="stat-label">CPU 使用率</div><div class="stat-value">${monPct(cpu.usagePercent).toFixed(1)}%</div><div class="stat-sub">${esc(fmtFreq(cpu.frequencyMhz))} · 负载 ${Number(cpu.load1 || 0).toFixed(2)}</div></div>
      <div class="card stat"><div class="stat-label">内存使用率</div><div class="stat-value">${monPct(mem.usagePercent).toFixed(1)}%</div><div class="stat-sub">${esc(fmtBytes(mem.usedBytes))} / ${esc(fmtBytes(mem.totalBytes))}</div></div>
      <div class="card stat"><div class="stat-label">网络实时速率</div><div class="stat-value" style="font-size:20px">↓ ${esc(fmtRate(net.rxRateBytesPerSec))}</div><div class="stat-sub">↑ ${esc(fmtRate(net.txRateBytesPerSec))} · 累计 ${esc(fmtBytes(Number(net.totalRxBytes || 0) + Number(net.totalTxBytes || 0)))}</div></div>
      <div class="card stat"><div class="stat-label">磁盘最高占用率</div><div class="stat-value">${monPct(disk.maxUsagePercent).toFixed(1)}%</div><div class="stat-sub">${filesystems.length} 个文件系统</div></div>`;

    const cpuEl = document.getElementById('mon-cpu');
    if (cpuEl) {
      cpuEl.innerHTML = `
        ${monBarRow(cpu.usagePercent)}
        <div class="mon-core-grid">
          ${cores.length ? cores.map(function (c) {
            return `<div class="mon-core"><div class="mon-core-head"><span>CPU${esc(c.id)}</span><span class="mono">${monPct(c.usagePercent).toFixed(0)}%</span></div>${monBarRow(c.usagePercent, true)}<div class="small muted mt-8">${esc(fmtFreq(c.frequencyMhz))}</div></div>`;
          }).join('') : '<div class="muted small">暂无每核心数据</div>'}
        </div>
        <div class="kv mt-16">
          <div class="k">主频（平均）</div><div>${esc(fmtFreq(cpu.frequencyMhz))}${cpu.minFrequencyMHz ? ` <span class="muted small">(${esc(fmtFreq(cpu.minFrequencyMHz))} ~ ${esc(fmtFreq(cpu.maxFrequencyMHz))})</span>` : ''}</div>
          <div class="k">用户 / 系统</div><div>${monPct(cpu.userPercent).toFixed(1)}% / ${monPct(cpu.systemPercent).toFixed(1)}%</div>
          <div class="k">I/O 等待 / 空闲</div><div>${monPct(cpu.iowaitPercent).toFixed(1)}% / ${monPct(cpu.idlePercent).toFixed(1)}%</div>
          <div class="k">负载 (1/5/15 分钟)</div><div>${Number(cpu.load1 || 0).toFixed(2)} / ${Number(cpu.load5 || 0).toFixed(2)} / ${Number(cpu.load15 || 0).toFixed(2)}</div>
          <div class="k">逻辑核心</div><div>${esc(cpu.logicalCores || 0)} · 进程 ${esc(cpu.running || 0)} 运行 / ${esc(cpu.processes || 0)} 总计</div>
        </div>`;
    }

    const memEl = document.getElementById('mon-memory');
    if (memEl) {
      memEl.innerHTML = `
        ${monBarRow(mem.usagePercent)}
        <div class="kv mt-16">
          <div class="k">物理内存</div><div>${esc(fmtBytes(mem.usedBytes))} / ${esc(fmtBytes(mem.totalBytes))}</div>
          <div class="k">可用 / 空闲</div><div>${esc(fmtBytes(mem.availableBytes))} / ${esc(fmtBytes(mem.freeBytes))}</div>
          <div class="k">缓存 / 缓冲</div><div>${esc(fmtBytes(mem.cachedBytes))} / ${esc(fmtBytes(mem.buffersBytes))}</div>
          <div class="k">Swap 使用</div><div>${esc(fmtBytes(mem.swapUsedBytes))} / ${esc(fmtBytes(mem.swapTotalBytes))}</div>
        </div>
        ${Number(mem.swapTotalBytes || 0) > 0 ? monBarRow(mem.swapUsagePercent) : '<div class="small muted mt-8">未配置 Swap</div>'}`;
    }

    updateMonitorPolicy(s.cpuPolicy);

    const hwEl = document.getElementById('mon-hardware');
    if (hwEl) {
      const cpuHw = hw.cpu || {};
      const temps = tempList.length
        ? tempList.map(function (t) { return `<span class="badge badge-info">${esc(t.type || t.name)} ${Number(t.tempC || 0).toFixed(1)}°C</span>`; }).join(' ')
        : '<span class="muted small">未检测到温度传感器</span>';
      hwEl.innerHTML = `<div class="kv">
        <div class="k">CPU 型号</div><div>${esc(cpuHw.model || '-')}${cpuHw.vendor ? ` <span class="muted small">(${esc(cpuHw.vendor)})</span>` : ''}</div>
        <div class="k">架构 / 核心</div><div>${esc(cpuHw.architecture || ctxArch(osInfo.architecture))} · ${esc(cpuHw.logicalCores || cpu.logicalCores || 0)} 线程${cpuHw.physicalCores ? ` / ${esc(cpuHw.physicalCores)} 物理核心` : ''}</div>
        <div class="k">缓存</div><div>${cpuHw.cacheKb ? esc(cpuHw.cacheKb) + ' KiB' : '—'}</div>
        <div class="k">调度驱动 / 策略</div><div>${esc(cpuHw.driver || '-')} / ${esc(cpuHw.governor || '-')}</div>
        <div class="k">频率范围</div><div>${cpuHw.minFrequencyKHz ? esc(fmtFreq(cpuHw.minFrequencyKHz / 1000)) + ' ~ ' + esc(fmtFreq(cpuHw.maxFrequencyKHz / 1000)) : '—'}</div>
        <div class="k">温度传感器</div><div class="row">${temps}</div></div>
        <div class="kv mt-16">
          <div class="k">操作系统</div><div>${esc(osInfo.prettyName || '-')}</div>
          <div class="k">内核版本</div><div class="mono small">${esc(osInfo.kernelVersion || '-')}</div>
          <div class="k">主机名</div><div>${esc(osInfo.hostname || '-')}</div>
          <div class="k">架构</div><div>${esc(osInfo.architecture || '-')}</div>
          <div class="k">系统运行时长</div><div>${esc(fmtUptime(osInfo.uptimeSeconds))}</div>
        </div>`;
    }

    const netEl = document.getElementById('mon-network');
    const netTotal = document.getElementById('mon-net-total');
    if (netTotal) netTotal.textContent = `合计 ↓ ${fmtRate(net.rxRateBytesPerSec)} · ↑ ${fmtRate(net.txRateBytesPerSec)} · 累计 RX ${fmtBytes(net.totalRxBytes)} / TX ${fmtBytes(net.totalTxBytes)}`;
    if (netEl) {
      netEl.innerHTML = nics.length ? `<div class="table-wrap"><table><thead><tr><th>网卡</th><th>状态</th><th>地址 / MAC</th><th>速率</th><th>实时流量</th><th>累计 / 包</th><th>错误 / 丢包</th></tr></thead><tbody>${nics.map(function (n) {
        const addrs = (n.addresses || []).join(', ');
        return `<tr>
          <td><strong>${esc(n.name)}</strong>${n.speedMbps ? `<div class="small muted">${esc(n.speedMbps)} Mbps</div>` : ''}</td>
          <td>${esc(n.operState || '-')}</td>
          <td class="small"><div class="mono">${esc(addrs || '-')}</div><div class="muted mono">${esc(n.mac || '-')}</div></td>
          <td class="mono small">↓ ${esc(fmtRate(n.rxRateBytesPerSec))}<br/>↑ ${esc(fmtRate(n.txRateBytesPerSec))}</td>
          <td class="small mono">RX ${esc(fmtBytes(n.rxBytes))}<br/>TX ${esc(fmtBytes(n.txBytes))}</td>
          <td class="small mono">${esc(n.rxPackets || 0)} / ${esc(n.txPackets || 0)}</td>
          <td class="small mono">${esc((Number(n.rxErrors || 0) + Number(n.txErrors || 0)))} / ${esc((Number(n.rxDropped || 0) + Number(n.txDropped || 0)))}</td>
        </tr>`;
      }).join('')}</tbody></table></div>` : '<div class="empty">暂无网卡统计数据</div>';
    }

    const diskEl = document.getElementById('mon-disk');
    if (diskEl) {
      diskEl.innerHTML = filesystems.length ? `<div class="table-wrap"><table><thead><tr><th>挂载点</th><th>设备 / 文件系统</th><th>使用率</th><th>已用 / 总计</th><th>可用</th></tr></thead><tbody>${filesystems.map(function (f) {
        return `<tr>
          <td><strong class="mono">${esc(f.mountpoint)}</strong></td>
          <td class="small"><span class="mono">${esc(f.device || '-')}</span><div class="muted">${esc(f.fsType || '-')}</div></td>
          <td style="min-width:170px">${monBarRow(f.usagePercent, true)}</td>
          <td class="small mono">${esc(fmtBytes(f.usedBytes))} / ${esc(fmtBytes(f.totalBytes))}</td>
          <td class="small mono">${esc(fmtBytes(f.availableBytes))}</td>
        </tr>`;
      }).join('')}</tbody></table></div>` : '<div class="empty">暂无文件系统数据</div>';
    }

    const swEl = document.getElementById('mon-software');
    if (swEl) {
      swEl.innerHTML = `<div class="kv">
        <div class="k">VirtAgentOS</div><div>${esc(sw.virtagentVersion || '-')}</div>
        <div class="k">libvirt</div><div>${esc(sw.libvirtVersion || '-')}</div>
        <div class="k">QEMU</div><div class="small mono">${esc(sw.qemuVersion || '-')}</div>
        <div class="k">SQLite</div><div>${esc(sw.sqliteVersion || settings.sqliteVersion || '-')}</div>
        <div class="k">Go 运行时</div><div class="small mono">${esc(sw.goVersion || '-')}</div>
        <div class="k">虚拟化加速</div><div>${esc(sw.accel || '-')} · ${sw.kvm ? 'KVM 可用' : 'TCG/无 KVM'}</div>
      </div>
      <div class="mt-16"><div class="small muted mb-16">系统服务状态</div>
        ${services.length ? services.map(function (x) {
          return `<div class="check-item"><span class="dot ${x.ok ? 'ok' : 'bad'}"></span><div><strong>${esc(x.name)}</strong> <span class="small muted">${esc(x.message)}</span></div></div>`;
        }).join('') : '<div class="small muted">暂无服务状态</div>'}
      </div>`;
    }

    const cfgEl = document.getElementById('mon-config');
    if (cfgEl) {
      const sv = settings;
      cfgEl.innerHTML = `<div class="kv">
        <div class="k">监听地址</div><div class="mono small">${esc(sysCfg.listen || '-')}</div>
        <div class="k">数据目录</div><div class="mono small">${esc(sysCfg.dataDir || '-')}</div>
        <div class="k">文件管理根目录</div><div class="mono small">${esc(sysCfg.fileRoot || '-')}</div>
        <div class="k">默认网桥</div><div>${esc(sysCfg.bridge || '-')} (${esc(sysCfg.bridgeCidr || '-')})</div>
        <div class="k">libvirt Socket</div><div class="mono small">${esc(sysCfg.libvirtSocket || '-')}</div>
        <div class="k">VNC 监听</div><div class="mono small">${esc(sysCfg.vncListen || '-')} / ${esc(sysCfg.vncShareListen || '-')}</div>
        <div class="k">监控记录</div><div>${sv.enabled ? '启用' : '停用'} · 每 ${esc(sv.intervalSeconds || 0)} 秒 · 保留 ${esc(sv.retentionDays || 0)} 天</div>
        <div class="k">SQLite 数据库</div><div class="mono small">${esc(sv.databasePath || '-')}</div>
        <div class="k">数据库大小 / 版本</div><div>${esc(fmtBytes(sv.databaseSizeBytes))} · SQLite ${esc(sv.sqliteVersion || '-')}</div>
        <div class="k">采样记录</div><div>${esc(sv.sampleCount || 0)} 条指标 · ${esc(sv.networkSampleCount || 0)} 条网卡 · ${esc(sv.diskSampleCount || 0)} 条磁盘</div>
        <div class="k">配置快照</div><div>${esc(sv.configSnapshotCount || 0)} 条${cfgSnap.governor ? ' · 最近策略 ' + esc(cfgSnap.governor) : ''}</div>
        <div class="k">最近采样</div><div>${sv.latestSampleAt ? esc(fmtTime(sv.latestSampleAt)) : '—'}</div>
        ${sv.lastSampleError ? `<div class="k">最近错误</div><div class="form-error">${esc(sv.lastSampleError)}</div>` : ''}
      </div>`;
    }
  }

  function ctxArch(arch) { return arch || '—'; }

  async function loadMonitorSnapshot() {
    if (!document.getElementById('mon-summary')) return;
    try {
      const snap = await api('/monitor/snapshot');
      renderMonitorSnapshot(snap);
    } catch (e) {
      if (document.getElementById('mon-summary')) {
        document.getElementById('mon-summary').innerHTML = `<div class="card" style="grid-column:1/-1"><div class="form-error">${esc(e.message)}</div></div>`;
      }
    }
  }

  async function loadMonitorHistory() {
    if (!document.getElementById('mon-charts')) return;
    try {
      const h = await api('/monitor/history?window=' + encodeURIComponent(monitorState.window) + '&limit=240');
      if (!document.getElementById('mon-charts')) return;
      const pts = h.points || [];
      const meta = document.getElementById('mon-history-meta');
      if (meta) meta.textContent = `${monitorState.window} · ${pts.length} 个数据点 · ${h.bucketSeconds || 0} 秒聚合 · SQLite 记录`;
      document.getElementById('mon-charts').innerHTML = [
        monitorChart('CPU 使用率', pts, [{ key: 'cpuPercent', color: '#6f96ff', label: 'CPU' }], { max: 100 }),
        monitorChart('内存使用率', pts, [{ key: 'memoryPercent', color: '#22d3ee', label: '内存' }], { max: 100 }),
        monitorChart('网络吞吐', pts, [
          { key: 'netRxRate', color: '#22c55e', label: 'RX' },
          { key: 'netTxRate', color: '#f59e0b', label: 'TX' },
        ], { format: fmtRate }),
        monitorChart('磁盘最高占用率', pts, [{ key: 'diskPercent', color: '#a78bfa', label: '磁盘' }], { max: 100 }),
      ].join('');
    } catch (e) {
      if (document.getElementById('mon-charts')) {
        document.getElementById('mon-charts').innerHTML = `<div class="form-error" style="grid-column:1/-1">${esc(e.message)}</div>`;
      }
    }
  }

  async function loadMonitorConfigHistory() {
    if (!document.getElementById('mon-config-history')) return;
    try {
      const data = await api('/monitor/config-history?limit=12');
      const snaps = data.snapshots || [];
      const el = document.getElementById('mon-config-history');
      if (!el) return;
      el.innerHTML = snaps.length ? `<div class="table-wrap"><table><thead><tr><th>时间</th><th>原因</th><th>CPU 策略</th><th>配置摘要</th></tr></thead><tbody>${snaps.map(function (sn) {
        const c = sn.config || {};
        const sys = c.system || {};
        const pol = c.cpuPolicy || {};
        return `<tr>
          <td class="small muted">${esc(fmtTime(sn.time))}</td>
          <td><span class="badge badge-info">${esc(sn.reason || '-')}</span></td>
          <td class="small mono">${esc(pol.governor || '-')}</td>
          <td class="small">${esc(sys.monitorIntervalSeconds || 0)}s / ${esc(sys.monitorRetentionDays || 0)}天 · ${esc((c.os || {}).prettyName || '-')}</td>
        </tr>`;
      }).join('')}</tbody></table></div>` : '<div class="muted small">暂无配置快照</div>';
    } catch (e) {
      const el = document.getElementById('mon-config-history');
      if (el) el.innerHTML = `<div class="form-error">${esc(e.message)}</div>`;
    }
  }

  async function sampleMonitorNow() {
    if (monitorState.sampleBusy) return;
    monitorState.sampleBusy = true;
    const btn = document.getElementById('mon-sample-btn');
    if (btn) { btn.disabled = true; btn.textContent = '采样中…'; }
    try {
      await api('/monitor/sample', { method: 'POST' });
      toast('已采样并写入 SQLite', 'ok');
      await Promise.all([loadMonitorSnapshot(), loadMonitorHistory(), loadMonitorConfigHistory()]);
    } catch (e) {
      toast(e.message, 'error');
    } finally {
      monitorState.sampleBusy = false;
      if (btn) { btn.disabled = false; btn.textContent = '立即采样'; }
    }
  }

  async function saveCPUGovernor() {
    const sel = document.getElementById('mon-governor');
    const msg = document.getElementById('mon-policy-msg');
    if (!sel || sel.disabled) return;
    const governor = sel.value;
    if (!governor) return;
    if (msg) { msg.style.color = ''; msg.textContent = '正在应用…'; }
    try {
      const pol = await api('/monitor/cpu-policy', { method: 'PUT', body: { governor: governor } });
      monitorState.policyDirty = false;
      const applied = (pol && pol.governor) || governor;
      if (msg) { msg.style.color = '#7ef0a4'; msg.textContent = '已应用策略：' + applied; }
      toast('CPU 调度策略已设置为 ' + applied, 'ok');
      await Promise.all([loadMonitorSnapshot(), loadMonitorHistory(), loadMonitorConfigHistory()]);
    } catch (e) {
      if (msg) { msg.style.color = '#fca5a5'; msg.textContent = '设置失败：' + e.message; }
      toast(e.message, 'error');
    }
  }

  window.markMonitorGovernorDirty = markMonitorGovernorDirty;
  window.setMonitorWindow = setMonitorWindow;
  window.sampleMonitorNow = sampleMonitorNow;
  window.saveCPUGovernor = saveCPUGovernor;

  async function viewMonitor() {
    monitorState.policyDirty = false;
    monitorState.policySig = '';
    renderShell('monitor', '资源监控', `
      <div class="page-head">
        <div><h1>资源监控</h1><p>实时 CPU、内存、网卡流量、磁盘占用率与 SQLite 历史数据记录</p></div>
        <div class="actions">
          <select id="mon-window" class="mon-select" aria-label="历史时间范围" onchange="setMonitorWindow(this.value)">
            <option value="15m">最近 15 分钟</option>
            <option value="1h">最近 1 小时</option>
            <option value="6h">最近 6 小时</option>
            <option value="24h">最近 24 小时</option>
            <option value="7d">最近 7 天</option>
          </select>
          <button class="btn" id="mon-sample-btn" type="button" onclick="sampleMonitorNow()">立即采样</button>
          <button class="btn" type="button" onclick="refreshCurrentView()">刷新</button>
        </div>
      </div>
      <div id="mon-summary" class="grid grid-4 mon-grid"><div class="empty" style="grid-column:1/-1">加载中…</div></div>
      <div class="grid grid-2 mon-grid mt-16">
        <div class="card"><div class="card-title">CPU 使用率与主频</div><div id="mon-cpu">加载中…</div></div>
        <div class="card"><div class="card-title">内存使用</div><div id="mon-memory">加载中…</div></div>
      </div>
      <div class="grid grid-2 mon-grid mt-16">
        <div class="card">
          <div class="card-title">CPU 调度策略 <span class="small muted">scaling_governor</span></div>
          <div id="mon-policy-info"><span class="muted small">加载中…</span></div>
          <div class="row mt-16">
            <select id="mon-governor" class="mon-select" aria-label="CPU 调度策略" onchange="markMonitorGovernorDirty()"></select>
            <button class="btn btn-primary btn-sm" id="mon-governor-save" type="button" onclick="saveCPUGovernor()">应用策略</button>
            <span id="mon-policy-msg" class="small muted"></span>
          </div>
        </div>
        <div class="card"><div class="card-title">系统硬件状态</div><div id="mon-hardware">加载中…</div></div>
      </div>
      <div class="card mt-16"><div class="card-title">实时网络流量 <span class="small muted" id="mon-net-total"></span></div><div id="mon-network">加载中…</div></div>
      <div class="card mt-16"><div class="card-title">磁盘占用率</div><div id="mon-disk">加载中…</div></div>
      <div class="card mt-16"><div class="card-title">历史趋势 <span class="small muted" id="mon-history-meta"></span></div><div id="mon-charts" class="mon-chart-grid">加载中…</div></div>
      <div class="split mt-16">
        <div>
          <div class="card"><div class="card-title">软件与服务状态</div><div id="mon-software">加载中…</div></div>
          <div class="card"><div class="card-title">系统配置信息 <span class="small muted">同步写入 SQLite 配置快照</span></div><div id="mon-config">加载中…</div></div>
        </div>
        <div class="card"><div class="card-title">配置快照记录</div><div id="mon-config-history">加载中…</div></div>
      </div>`);
    const winSel = document.getElementById('mon-window');
    if (winSel) winSel.value = monitorState.window;
    const reloadAll = async function () {
      await Promise.all([loadMonitorSnapshot(), loadMonitorHistory(), loadMonitorConfigHistory()]);
    };
    state.reload = reloadAll;
    await reloadAll();
    addTimer(function () { loadMonitorSnapshot(); }, 2000);
    addTimer(function () { loadMonitorHistory(); }, 10000);
    addTimer(function () { loadMonitorConfigHistory(); }, 15000);
  }

  // ---------- system ----------
  async function viewSystem() {
    renderShell('system', '系统状态', `
      <div class="page-head">
        <div><h1>系统状态</h1><p>服务健康状态、存储容量、事件与审计记录</p></div>
        <div class="actions"><button class="btn" onclick="refreshCurrentView()">刷新</button></div>
      </div>
      <div id="sys-body"><div class="empty">加载中…</div></div>`);
    const load = async () => {
      const el = document.getElementById('sys-body');
      if (!el) return;
      try {
        const [info, evData, audData] = await Promise.all([api('/system/info'), api('/events?limit=30'), api('/audit?limit=30')]);
        const h = info.health || {};
        const st = h.storage || {};
        const settings = info.settings || {};
        const events = evData.events || [];
        const audits = audData.audit || [];
        el.innerHTML = `
          <div class="grid grid-4">
            <div class="card stat"><div class="stat-label">系统状态</div><div class="stat-value">${statusBadge(h.status)}</div><div class="stat-sub">libvirt ${esc(h.libvirtVersion || '-')}</div></div>
            <div class="card stat"><div class="stat-label">虚拟机</div><div class="stat-value">${st.runningVMCount || 0} / ${st.vmCount || 0}</div><div class="stat-sub">运行中 / 总数</div></div>
            <div class="card stat"><div class="stat-label">镜像数量</div><div class="stat-value">${st.imageCount || 0}</div><div class="stat-sub">占用 ${fmtBytes(st.imagesBytes)}</div></div>
            <div class="card stat"><div class="stat-label">加速模式</div><div class="stat-value" style="font-size:20px">${esc(h.accel || '-')}</div><div class="stat-sub">${h.kvm ? 'KVM 可用' : 'TCG 软件模拟'}</div></div>
          </div>
          <div class="split mt-16">
            <div>
              <div class="card">
                <div class="card-title">服务健康</div>
                ${(h.services || []).map((s) => `<div class="check-item"><span class="dot ${s.ok ? 'ok' : 'bad'}"></span><div><strong>${esc(s.name)}</strong> <span class="small muted">${esc(s.message)}</span></div></div>`).join('')}
              </div>
              <div class="card">
                <div class="card-title">存储容量 <span class="small muted">${esc(st.path || h.dataDir || '')}</span></div>
                <div class="bar-row"><div class="progress"><div style="width:${Math.min(100, st.usagePercent || 0).toFixed(1)}%"></div></div><span class="mono small">${(st.usagePercent || 0).toFixed(1)}%</span></div>
                <div class="kv mt-16">
                  <div class="k">总容量</div><div>${fmtBytes(st.totalBytes)}</div>
                  <div class="k">已使用</div><div>${fmtBytes(st.usedBytes)}</div>
                  <div class="k">可用</div><div>${fmtBytes(st.availableBytes)}</div>
                  <div class="k">镜像占用</div><div>${fmtBytes(st.imagesBytes)}</div>
                  <div class="k">磁盘占用</div><div>${fmtBytes(st.disksBytes)}</div>
                </div>
              </div>
              <div class="card">
                <div class="card-title">系统配置</div>
                <div class="kv">
                  <div class="k">主机名</div><div>${esc(h.hostname || '-')}</div>
                  <div class="k">版本</div><div>${esc(h.version || '-')} · ${esc(h.stage || '')}</div>
                  <div class="k">默认网桥</div><div>${esc(settings.bridge || '-')} (${esc(settings.bridgeCidr || '-')})</div>
                  <div class="k">libvirt Socket</div><div class="mono small">${esc(settings.libvirtSocket || '-')}</div>
                  <div class="k">数据目录</div><div class="mono small">${esc(settings.dataDir || '-')}</div>
                  <div class="k">VNC 监听</div><div class="mono small">${esc(settings.vncListen || '-')}</div>
                  <div class="k">运行时长</div><div>${h.uptimeSeconds || 0} 秒</div>
                </div>
              </div>
            </div>
            <div>
              <div class="card">
                <div class="card-title">最近事件</div>
                ${events.length ? events.map((ev) => `<div class="check-item"><span class="dot ${ev.level === 'error' ? 'bad' : 'ok'}"></span><div><div>${esc(ev.message)}</div><div class="small muted">${fmtTime(ev.time)} · ${esc(ev.type)}</div></div></div>`).join('') : '<div class="muted">暂无事件</div>'}
              </div>
              <div class="card">
                <div class="card-title">操作审计（最近 30 条）</div>
                ${audits.length ? `<div class="table-wrap"><table><thead><tr><th>时间</th><th>操作者</th><th>动作</th><th>结果</th></tr></thead><tbody>${audits.map((a) => `<tr><td class="small muted">${fmtTime(a.time)}</td><td class="small">${esc(a.actor)}</td><td class="small">${esc(a.action)}</td><td>${a.result === 'ok' ? statusBadge('ok') : statusBadge('failed')}${a.error ? `<div class="small" style="color:#fca5a5">${esc(a.error)}</div>` : ''}</td></tr>`).join('')}</tbody></table></div>` : '<div class="muted">暂无审计记录</div>'}
              </div>
            </div>
          </div>`;
      } catch (e) { el.innerHTML = `<div class="card"><div class="form-error">${esc(e.message)}</div></div>`; }
    };
    state.reload = load;
    await load();
    addTimer(load, 8000);
  }

  // ---------- router ----------
  function parseHash() {
    const raw = (location.hash || '#/vms').replace(/^#\/?/, '');
    const parts = raw.split('/').filter(Boolean).map((p) => { try { return decodeURIComponent(p); } catch (e) { return p; } });
    return parts.length ? parts : ['vms'];
  }
  function renderRoute() {
    closeVncConsole();
    clearTimers();
    const parts = parseHash();
    if (!state.user) {
      if (parts[0] !== 'login') { location.hash = '#/login'; return; }
      renderLogin();
      return;
    }
    if (parts[0] === 'login') { location.hash = '#/vms'; return; }
    switch (parts[0]) {
      case 'vms':
        if (parts[1] === 'new') { viewVMCreate(); return; }
        if (parts[1] && parts[2] === 'edit') { viewVMEdit(parts[1]); return; }
        if (parts[1]) { state.screenshotFor = null; state.screenshotUrl = null; viewVMDetail(parts[1]); return; }
        viewVMs(); return;
      case 'images': viewImages(); return;
      case 'files': viewFiles(parts.slice(1).join('/')); return;
      case 'network': viewNetwork(); return;
      case 'tasks': viewTasks(); return;
      case 'schedules': viewSchedules(); return;
      case 'update': viewUpdate(); return;
      case 'monitor': viewMonitor(); return;
      case 'system': viewSystem(); return;
      default: location.hash = '#/vms'; return;
    }
  }
  window.addEventListener('hashchange', renderRoute);
  window.addEventListener('beforeunload', () => {
    if (vncState && vncState.client) { try { vncState.client.disconnect(); } catch (e) { /* ignore */ } }
    if (state.screenshotUrl) URL.revokeObjectURL(state.screenshotUrl);
  });

  async function bootstrap() {
    showLoading();
    try {
      const data = await api('/auth/me', { noRedirect: true });
      state.user = data.user;
    } catch (e) {
      state.user = null;
    }
    if (state.user && (!location.hash || location.hash === '#/' || location.hash === '#/login')) location.hash = '#/vms';
    if (!state.user) location.hash = '#/login';
    renderRoute();
  }
  bootstrap();
})();
