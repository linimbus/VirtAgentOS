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
    { key: 'update', hash: '#/update', icon: '⟳', label: '系统更新' },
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

  async function viewVMCreate() {
    let images = [], nets = [], isos = [], pciDevices = [];
    let pciMeta = { iommuEnabled: false, vfioAvailable: false };
    try {
      const [imgData, netData, isoData, pciData] = await Promise.all([
        api('/images'), api('/networks'), api('/isos'),
        api('/pci').catch(() => ({ devices: [], iommuEnabled: false, vfioAvailable: false })),
      ]);
      images = imgData.images || [];
      nets = (netData.bridges || []).filter((b) => b.managed);
      isos = isoData.isos || [];
      pciDevices = pciData.devices || [];
      pciMeta = { iommuEnabled: !!pciData.iommuEnabled, vfioAvailable: !!pciData.vfioAvailable };
    } catch (e) {
      renderShell('vms', '创建虚拟机', `<div class="card"><div class="form-error">${esc(e.message)}</div></div>`);
      return;
    }
    const netOpts = nets.length ? nets : [{ name: 'va-br0' }];
    const wantedISO = state.pendingISO || '';
    state.pendingISO = null;
    const pciHtml = pciDevices.length
      ? `<div class="pci-list">${pciDevices.map((d) => `<label class="pci-item">
          <input type="checkbox" name="f-pci" value="${esc(d.address)}" />
          <span><strong class="mono">${esc(d.address)}</strong> · ${esc(d.className || 'PCI device')}
            <span class="small muted">${d.vendorName ? ' · ' + esc(d.vendorName) : ''} (${esc(d.vendorId || '')}:${esc(d.deviceId || '')})${d.driver ? ' · 驱动 ' + esc(d.driver) : ''}${d.iommuGroup ? ' · IOMMU 组 ' + d.iommuGroup : ''}${d.bootVga ? ' · 主显示 GPU' : ''}</span>
          </span>
        </label>`).join('')}</div>`
      : '<div class="small muted pci-empty">未检测到可直通的 PCIe 设备（宿主机需暴露 /sys/bus/pci/devices）</div>';
    renderShell('vms', '创建虚拟机', `
      <div class="page-head">
        <div><h1>创建虚拟机</h1><p>配置 CPU、内存、磁盘、基础镜像、网络和 PCIe 直通设备，提交后由异步任务完成创建</p></div>
        <div class="actions"><button class="btn" onclick="go('#/vms')">返回列表</button></div>
      </div>
      <div class="card" style="max-width:920px">
        <form id="create-form">
          <div class="form-grid">
            <div class="field">
              <label>名称 *</label>
              <input id="f-name" placeholder="如 demo-vm" required pattern="[A-Za-z0-9][A-Za-z0-9_.-]{0,62}" />
              <span class="hint">字母或数字开头，可含 _ . -，最长 63 字符</span>
            </div>
            <div class="field">
              <label>描述</label>
              <input id="f-desc" placeholder="可选" />
            </div>
            <div class="field">
              <label>vCPU *</label>
              <input id="f-vcpu" type="number" min="1" max="64" value="1" required />
            </div>
            <div class="field">
              <label>内存 (MiB) *</label>
              <input id="f-mem" type="number" min="128" step="64" value="512" required />
            </div>
            <div class="field">
              <label>磁盘容量 (GiB) *</label>
              <input id="f-disk" type="number" min="1" max="65536" value="5" required />
              <span class="hint">基于镜像时不能小于镜像虚拟容量</span>
            </div>
            <div class="field">
              <label>基础镜像</label>
              <select id="f-image">
                <option value="">无（创建空白 qcow2 磁盘）</option>
                ${images.map((im) => `<option value="${esc(im.id)}">${esc(im.name)}（虚拟 ${fmtBytes(im.virtualSizeBytes)}）</option>`).join('')}
              </select>
            </div>
            <div class="field">
              <label>桥接网络</label>
              <select id="f-net">${netOpts.map((b) => `<option value="${esc(b.name)}">${esc(b.name)}${b.cidr ? ' · ' + esc(b.cidr) : ''}</option>`).join('')}</select>
            </div>
            <div class="field field-full">
              <label>首次启动 ISO 镜像（可选）</label>
              <select id="f-iso">
                <option value="">不使用 ISO（从硬盘启动）</option>
                ${isos.map((iso) => `<option value="${esc(iso.path)}" ${wantedISO === iso.path ? 'selected' : ''}>${esc(iso.name)}（${fmtBytes(iso.size)}）</option>`).join('')}
              </select>
              <span class="hint">选择后虚拟机首次启动优先从光驱引导，启动后自动切换为磁盘优先；ISO 文件需位于 <span class="mono">/data</span> 目录（可在 <a href="#/files">文件管理</a> 上传 .iso 文件）。</span>
            </div>
            <div class="field field-full" id="pci-section">
              <label>PCIe 设备直通（可选，多选）</label>
              <div class="small muted mb-8">宿主机 IOMMU:
                <span class="badge ${pciMeta.iommuEnabled ? 'badge-running' : 'badge-warning'}">${pciMeta.iommuEnabled ? '已检测到' : '未检测到'}</span>
                · VFIO: <span class="badge ${pciMeta.vfioAvailable ? 'badge-running' : 'badge-warning'}">${pciMeta.vfioAvailable ? '可用' : '不可用'}</span>
              </div>
              ${pciHtml}
              <span class="hint">可绑定 GPU、网卡、NVMe/SSD 等 PCI/PCIe 设备；需宿主机开启 IOMMU（Intel VT-d / AMD-Vi）并启用 VFIO。同一 IOMMU 组内的设备建议一并勾选，同一设备不能同时分配给多台虚拟机。</span>
            </div>
            <div class="field">
              <label>显示与访问</label>
              <input value="VNC 自动分配端口 · Web VNC 控制台（virtagent 代理）" disabled />
            </div>
          </div>
          <div id="create-error" class="form-error mt-16" style="display:none"></div>
          <div id="create-progress" class="mt-16" style="display:none">
            <div class="row"><span class="small muted" id="create-progress-msg">准备中…</span><span class="spacer"></span><span class="small mono" id="create-progress-pct">0%</span></div>
            <div class="progress mt-8"><div id="create-progress-bar" style="width:0%"></div></div>
            <ul class="step-list mt-8" id="create-steps"></ul>
          </div>
          <div class="actions mt-16">
            <button class="btn btn-primary" type="submit" id="create-btn">创建虚拟机</button>
            <button class="btn" type="button" onclick="go('#/vms')">取消</button>
          </div>
        </form>
      </div>`);
    document.getElementById('create-form').onsubmit = async (ev) => {
      ev.preventDefault();
      const errEl = document.getElementById('create-error');
      const prog = document.getElementById('create-progress');
      const btn = document.getElementById('create-btn');
      errEl.style.display = 'none';
      const req = {
        name: document.getElementById('f-name').value.trim(),
        description: document.getElementById('f-desc').value.trim(),
        vcpus: parseInt(document.getElementById('f-vcpu').value, 10),
        memoryMiB: parseInt(document.getElementById('f-mem').value, 10),
        diskSizeGiB: parseInt(document.getElementById('f-disk').value, 10),
        imageId: document.getElementById('f-image').value,
        isoPath: document.getElementById('f-iso').value,
        network: document.getElementById('f-net').value,
        pciDevices: Array.from(document.querySelectorAll('input[name="f-pci"]:checked')).map((el) => el.value),
      };
      btn.disabled = true; prog.style.display = 'block';
      try {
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
      } catch (e) {
        errEl.textContent = e.message; errEl.style.display = 'block';
        btn.disabled = false;
      }
    };
  }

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
      setHTML('vm-config-card', `
        <div class="card-title">配置信息</div>
        <div class="kv">
          <div class="k">名称</div><div>${esc(vm.name)}</div>
          <div class="k">状态</div><div>${statusBadge(vm.state)} ${vm.stateReason ? '<span class="small muted">' + esc(vm.stateReason) + '</span>' : ''}</div>
          <div class="k">vCPU</div><div>${vm.vcpus}</div>
          <div class="k">内存</div><div>${vm.memoryMiB} MiB</div>
          <div class="k">磁盘容量</div><div>${vm.diskSizeGiB} GiB</div>
          <div class="k">磁盘路径</div><div class="mono small">${esc(vm.diskPath)}</div>
          <div class="k">基础镜像</div><div>${vm.imageId ? `<span class="mono small">${esc(vm.imageId)}</span>` : '<span class="muted">无（空白磁盘）</span>'}</div>
          <div class="k">ISO 镜像</div><div>${vm.isoPath ? `<span class="mono small">${esc(vm.isoPath)}</span>${vm.isoFirstBoot ? ' <span class="badge badge-info">首次启动优先光驱</span>' : ' <span class="badge badge-stopped">磁盘优先</span>'}` : '<span class="muted">未挂载</span>'}</div>
          <div class="k">PCIe 直通</div><div>${(vm.pciDevices && vm.pciDevices.length) ? vm.pciDevices.map((a) => `<span class="badge badge-info mono">${esc(a)}</span>`).join(' ') : '<span class="muted">无</span>'}</div>
          <div class="k">桥接网络</div><div>${esc(vm.network)}</div>
          <div class="k">MAC / TAP</div><div class="mono small">${esc(vm.mac)} / ${esc(vm.tapName)}</div>
          <div class="k">串口日志</div><div class="mono small">${esc(vm.serialLog)}</div>
          <div class="k">创建时间</div><div>${fmtTime(vm.createdAt)}</div>
          <div class="k">更新时间</div><div>${fmtTime(vm.updatedAt)}</div>
        </div>`);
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
        if (parts[1]) { state.screenshotFor = null; state.screenshotUrl = null; viewVMDetail(parts[1]); return; }
        viewVMs(); return;
      case 'images': viewImages(); return;
      case 'files': viewFiles(parts.slice(1).join('/')); return;
      case 'network': viewNetwork(); return;
      case 'tasks': viewTasks(); return;
      case 'update': viewUpdate(); return;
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
