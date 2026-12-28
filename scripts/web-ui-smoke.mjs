// Headless Edge CDP smoke test for the VirtAgentOS Web console (Windows host -> WSL API).
import { spawn } from 'node:child_process';
import fs from 'node:fs';
import net from 'node:net';
import path from 'node:path';
import os from 'node:os';

const EDGE = 'C:/Program Files (x86)/Microsoft/Edge/Application/msedge.exe';
const BASE = process.env.VIRTAGENT_WEB || 'http://127.0.0.1:8080';
const BASE_HOST = new URL(BASE).hostname;
const PORT = 9333;
const VM_NAME = 'webui-test-' + Date.now().toString(36);
const OUT = process.env.WEB_SMOKE_OUT || path.join(os.tmpdir(), 'virtagent-web-smoke.png');
const userDir = path.join(os.tmpdir(), 'virtagent-edge-' + Date.now());
fs.mkdirSync(userDir, { recursive: true });

const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
const readBanner = (port, timeout = 4000) => new Promise((resolve) => {
  let done = false;
  let timer = null;
  let buf = '';
  const sock = net.createConnection({ host: BASE_HOST, port });
  const finish = (val) => {
    if (done) return;
    done = true;
    if (timer) clearTimeout(timer);
    try { sock.destroy(); } catch (e) { /* ignore */ }
    resolve(val);
  };
  timer = setTimeout(() => finish(buf), timeout);
  sock.on('data', (d) => {
    buf += d.toString('latin1');
    if (buf.length >= 12) finish(buf);
  });
  sock.on('error', (e) => finish('ERR:' + e.message));
  sock.on('close', () => finish(buf));
});
const results = [];
const ok = (name) => { results.push(['PASS', name]); console.log('PASS:', name); };
const bad = (name) => { results.push(['FAIL', name]); console.log('FAIL:', name); };

const edge = spawn(EDGE, [
  '--headless=new', '--disable-gpu', '--no-sandbox', '--no-first-run', '--disable-extensions',
  '--window-size=1440,900',
  `--remote-debugging-port=${PORT}`, `--user-data-dir=${userDir}`, 'about:blank',
], { stdio: 'ignore' });

async function getJSON(url, opts) {
  for (let i = 0; i < 60; i++) {
    try { const r = await fetch(url, opts); if (r.ok) return await r.json(); } catch (e) { /* retry */ }
    await sleep(250);
  }
  throw new Error('CDP endpoint not ready: ' + url);
}

let ws;
try {
  await getJSON(`http://127.0.0.1:${PORT}/json/version`);
  const target = await getJSON(`http://127.0.0.1:${PORT}/json/new?about:blank`, { method: 'PUT' });
  ws = new WebSocket(target.webSocketDebuggerUrl);
  await new Promise((res, rej) => { ws.onopen = res; ws.onerror = rej; });
  let seq = 0;
  const pending = new Map();
  const exceptions = [];
  ws.onmessage = (ev) => {
    const m = JSON.parse(ev.data);
    if (m.id && pending.has(m.id)) {
      const { res, rej } = pending.get(m.id); pending.delete(m.id);
      if (m.error) rej(new Error(JSON.stringify(m.error))); else res(m.result);
    } else if (m.method === 'Runtime.exceptionThrown') {
      exceptions.push(m.params.exceptionDetails.text + ' ' + (m.params.exceptionDetails.exception?.description || ''));
    }
  };
  const send = (method, params = {}) => new Promise((res, rej) => {
    const id = ++seq; pending.set(id, { res, rej });
    ws.send(JSON.stringify({ id, method, params }));
  });
  const evalJS = async (expression, awaitPromise = false) => {
    const r = await send('Runtime.evaluate', { expression, awaitPromise, returnByValue: true });
    if (r.exceptionDetails) throw new Error(r.exceptionDetails.text + ' ' + (r.exceptionDetails.exception?.description || ''));
    return r.result.value;
  };
  const waitFor = async (expr, timeout = 15000) => {
    const t0 = Date.now();
    while (Date.now() - t0 < timeout) {
      try { if (await evalJS(expr)) return true; } catch (e) { /* page changing */ }
      await sleep(250);
    }
    return false;
  };
  const bodyHas = (text) => waitFor(`document.body && document.body.innerText.includes(${JSON.stringify(text)})`);

  await send('Page.enable');
  await send('Runtime.enable');
  await send('Page.navigate', { url: BASE + '/' });
  await sleep(800);

  (await bodyHas('VirtAgentOS')) ? ok('login page renders') : bad('login page renders');
  (await waitFor(`!!document.getElementById('login-form')`)) ? ok('login form present') : bad('login form present');

  await evalJS(`(() => {
    document.getElementById('login-user').value = 'admin';
    document.getElementById('login-pass').value = 'virtagent123';
    document.getElementById('login-form').requestSubmit();
    return true;
  })()`);
  (await waitFor(`location.hash === '#/vms'`)) ? ok('login redirects to #/vms') : bad('login redirects to #/vms');
  (await bodyHas('虚拟机')) ? ok('VM list page renders') : bad('VM list page renders');

  // Create VM through the Web form
  await evalJS(`location.hash = '#/vms/new'`);
  (await waitFor(`!!document.getElementById('create-form')`)) ? ok('VM create form renders') : bad('VM create form renders');
  (await waitFor(`!!document.getElementById('f-iso')`)) ? ok('VM create form offers first-boot ISO selector') : bad('VM create form missing ISO selector');
  (await waitFor(`!!document.getElementById('pci-section')`)) ? ok('VM create form renders PCI passthrough selector') : bad('VM create form missing PCI passthrough selector');
  await sleep(300);
  await evalJS(`(() => {
    document.getElementById('f-name').value = ${JSON.stringify(VM_NAME)};
    document.getElementById('f-desc').value = 'created via headless web smoke';
    document.getElementById('f-vcpu').value = '1';
    document.getElementById('f-mem').value = '256';
    document.getElementById('f-disk').value = '1';
    document.getElementById('create-form').requestSubmit();
    return true;
  })()`);
  const created = await waitFor(`location.hash.startsWith('#/vms/') && location.hash !== '#/vms/new'`, 30000);
  created ? ok('Web create VM task completes and navigates to detail') : bad('Web create VM task completes and navigates to detail');
  if (created) {
    (await bodyHas(VM_NAME)) ? ok('VM detail shows VM name') : bad('VM detail shows VM name');
    (await bodyHas('配置信息')) ? ok('VM detail config panel') : bad('VM detail config panel');

    // Start VM
    await evalJS(`(() => { [...document.querySelectorAll('button')].find(b => b.textContent.trim() === '启动')?.click(); return true; })()`);
    (await waitFor(`document.body.innerText.includes('运行中')`, 20000)) ? ok('Web start VM updates state to running') : bad('Web start VM updates state to running');
    // Wait for screenshot preview to load
    const shot = await waitFor(`(() => { const img = document.getElementById('vm-screen'); return img && img.src && img.src.startsWith('blob:') && img.naturalWidth > 0; })()`, 20000);
    shot ? ok('Web screenshot preview rendered (naturalWidth > 0)') : bad('Web screenshot preview rendered');

    // Open the Web VNC console (RFB over WebSocket proxied by virtagent)
    await evalJS(`(() => { [...document.querySelectorAll('button')].find(b => b.textContent.trim() === '打开 VNC 画面' || b.textContent.trim() === 'VNC 控制台')?.click(); return true; })()`);
    (await waitFor(`!!document.querySelector('#vnc-modal.open #vnc-canvas')`, 5000)) ? ok('Web VNC console modal opens') : bad('Web VNC console modal opens');
    const vncReady = await waitFor(`(() => {
      const v = window.__virtagentVnc;
      const c = document.getElementById('vnc-canvas');
      return !!(v && v.state === 'ready' && v.stats && v.stats.frames > 0 && c && c.width > 0 && c.height > 0);
    })()`, 20000);
    vncReady ? ok('Web VNC RFB handshake and framebuffer updates succeed') : bad('Web VNC RFB handshake and framebuffer updates succeed');
    const vncMeta = vncReady ? await evalJS(`(() => { const v = window.__virtagentVnc; const c = document.getElementById('vnc-canvas'); return { width: v.width, height: v.height, frames: v.stats.frames, canvasW: c.width, canvasH: c.height, state: v.state }; })()`) : null;
    if (vncMeta) console.log('VNC client:', JSON.stringify(vncMeta));
    const vncPixels = vncReady ? await waitFor(`(() => {
      const c = document.getElementById('vnc-canvas');
      const d = c.getContext('2d').getImageData(0, 0, c.width, c.height).data;
      let n = 0;
      for (let i = 0; i < d.length; i += 4) if (d[i] || d[i + 1] || d[i + 2]) n++;
      return n;
    })()`, 10000) : false;
    (vncPixels && vncPixels > 0) ? ok('Web VNC canvas contains rendered VM pixels') : bad('Web VNC canvas contains rendered VM pixels');

    // Send mouse + keyboard input through CDP and confirm RFB input events were sent
    if (vncReady) {
      const rect = await evalJS(`(() => { const r = document.getElementById('vnc-canvas').getBoundingClientRect(); return { x: r.left + r.width / 2, y: r.top + r.height / 2 }; })()`);
      const before = await evalJS(`({ k: window.__virtagentVnc.stats.keyEvents, p: window.__virtagentVnc.stats.pointerEvents })`);
      for (const type of ['mouseMoved', 'mousePressed', 'mouseReleased']) {
        await send('Input.dispatchMouseEvent', { type, x: rect.x, y: rect.y, button: type === 'mouseMoved' ? 'none' : 'left', buttons: type === 'mousePressed' ? 1 : 0, clickCount: type === 'mouseMoved' ? 0 : 1 });
        await sleep(120);
      }
      await send('Input.dispatchKeyEvent', { type: 'keyDown', code: 'KeyA', key: 'a', windowsVirtualKeyCode: 65, nativeVirtualKeyCode: 65, text: 'a', unmodifiedText: 'a' });
      await send('Input.dispatchKeyEvent', { type: 'keyUp', code: 'KeyA', key: 'a', windowsVirtualKeyCode: 65, nativeVirtualKeyCode: 65 });
      await sleep(400);
      const after = await evalJS(`({ k: window.__virtagentVnc.stats.keyEvents, p: window.__virtagentVnc.stats.pointerEvents, state: window.__virtagentVnc.state, frames: window.__virtagentVnc.stats.frames })`);
      console.log('VNC input stats:', JSON.stringify({ before, after }));
      (after.p > before.p) ? ok('Web VNC sends mouse pointer events') : bad('Web VNC sends mouse pointer events');
      (after.k >= before.k + 2) ? ok('Web VNC sends keyboard key events') : bad('Web VNC sends keyboard key events');
      (after.state === 'ready' && after.frames >= 1) ? ok('Web VNC session stays live after input') : bad('Web VNC session stays live after input');
      const vncCap = await send('Page.captureScreenshot', { format: 'png' });
      fs.writeFileSync(OUT.replace(/\.png$/, '-vnc.png'), Buffer.from(vncCap.data, 'base64'));
      await evalJS(`document.getElementById('vnc-close').click()`);
      (await waitFor(`!document.querySelector('#vnc-modal.open') && (!window.__virtagentVnc)`, 5000)) ? ok('Web VNC console closes and releases session') : bad('Web VNC console closes and releases session');
    }

    // External VNC open link configuration card (native VNC proxy by virtagentd)
    (await waitFor(`!!document.getElementById('vnc-share-form')`, 8000)) ? ok('VNC share config card renders') : bad('VNC share config card renders');
    (await waitFor(`(() => { const s = document.getElementById('vnc-share-status'); return !!(s && s.innerText.includes('已关闭')); })()`, 8000))
      ? ok('VNC share defaults to disabled in Web UI') : bad('VNC share defaults to disabled in Web UI');
    let shareDefaults = null;
    for (let i = 0; i < 24; i++) {
      shareDefaults = await evalJS(`(async () => {
        const en = document.getElementById('vnc-share-enabled');
        const port = document.getElementById('vnc-share-port');
        const auth = document.getElementById('vnc-share-auth');
        const tls = document.getElementById('vnc-share-tls');
        const id = location.hash.split('/')[2];
        let suggested = 0;
        try {
          const r = await fetch('/api/v1/vms/' + encodeURIComponent(id) + '/vnc-share', { credentials: 'same-origin' });
          const info = await r.json();
          suggested = info.suggestedPort || 0;
        } catch (e) { /* server busy */ }
        return { enabled: !!(en && en.checked), port: port ? Number(port.value) : 0, auth: auth ? auth.value : '', tls: !!(tls && tls.checked), suggested };
      })()`, true);
      if (shareDefaults && shareDefaults.suggested && shareDefaults.port === shareDefaults.suggested) break;
      await sleep(500);
    }
    console.log('VNC share defaults:', JSON.stringify(shareDefaults));
    (!shareDefaults.enabled && shareDefaults.port >= 5900 && shareDefaults.port === shareDefaults.suggested && shareDefaults.auth === 'none' && !shareDefaults.tls)
      ? ok('VNC share form defaults (disabled, next available port suggested, none auth, no TLS)') : bad('VNC share form defaults: ' + JSON.stringify(shareDefaults));
    const sharePort = shareDefaults.port;
    await evalJS(`(() => {
      const setVal = (id, v) => { const el = document.getElementById(id); if (!el) return; el.value = v; el.dispatchEvent(new Event('input', { bubbles: true })); el.dispatchEvent(new Event('change', { bubbles: true })); };
      const setChk = (id, v) => { const el = document.getElementById(id); if (!el) return; el.checked = v; el.dispatchEvent(new Event('input', { bubbles: true })); el.dispatchEvent(new Event('change', { bubbles: true })); };
      setChk('vnc-share-enabled', true);
      setVal('vnc-share-port', String(${JSON.stringify(sharePort)}));
      setVal('vnc-share-auth', 'password');
      setChk('vnc-share-tls', true);
      setVal('vnc-share-password', 'webpass1');
      return true;
    })()`);
    await sleep(3600);
    const shareKept = await evalJS(`(() => ({
      enabled: document.getElementById('vnc-share-enabled').checked,
      port: Number(document.getElementById('vnc-share-port').value),
      auth: document.getElementById('vnc-share-auth').value,
      tls: document.getElementById('vnc-share-tls').checked,
      pw: document.getElementById('vnc-share-password').value,
    }))()`);
    (shareKept.enabled && shareKept.port === sharePort && shareKept.auth === 'password' && shareKept.tls && shareKept.pw === 'webpass1')
      ? ok('VNC share form input survives 3s auto-refresh') : bad('VNC share form input was overwritten by auto-refresh: ' + JSON.stringify(shareKept));
    await evalJS(`document.getElementById('vnc-share-form').requestSubmit()`);
    const shareSaved = await waitFor(`(() => {
      const s = document.getElementById('vnc-share-status');
      const u = document.getElementById('vnc-share-uri');
      const f = document.getElementById('vnc-share-fp');
      return !!(s && s.innerText.includes('监听中') && u && u.innerText.startsWith('vnc://') && f && f.innerText.startsWith('SHA256:'));
    })()`, 12000);
    shareSaved ? ok('VNC share UI save starts listener and shows vnc:// URL + TLS fingerprint') : bad('VNC share UI save did not show listening status/URL/fingerprint');
    if (!shareSaved) {
      const dbg = await evalJS(`(() => ({ msg: (document.getElementById('vnc-share-msg') || {}).innerText || '', status: (document.getElementById('vnc-share-status') || {}).innerText || '', url: location.href }))()`);
      console.log('VNC share save debug:', JSON.stringify(dbg));
    }
    const shareApi = await evalJS(`(async () => {
      const r = await fetch('/api/v1/vms/' + encodeURIComponent(location.hash.split('/')[2]) + '/vnc-share', { credentials: 'same-origin' });
      return await r.json();
    })()`, true);
    console.log('VNC share API:', JSON.stringify(shareApi));
    (shareApi && shareApi.enabled === true && shareApi.listening === true && shareApi.auth === 'password' && shareApi.passwordSet === true && shareApi.tls === true && typeof shareApi.tlsFingerprint === 'string' && shareApi.vncUri === 'vnc://' + shareApi.connectAddress)
      ? ok('VNC share API reflects UI config (password stored, TLS fingerprint, listener active)') : bad('VNC share API state mismatch: ' + JSON.stringify(shareApi));
    (shareApi && shareApi.connectAddress && shareApi.connectAddress.endsWith(':' + sharePort))
      ? ok('VNC share uses configured per-VM port') : bad('VNC share port mismatch: ' + JSON.stringify({ port: sharePort, api: shareApi && shareApi.connectAddress }));
    let banner = '';
    for (let i = 0; i < 16; i++) {
      banner = await readBanner(sharePort, 1500);
      if (banner === 'RFB 003.008\n') break;
      await sleep(400);
    }
    (banner === 'RFB 003.008\n') ? ok('VNC share port serves native RFB banner') : bad('VNC share port banner: ' + JSON.stringify(banner));
    const noLeak = await evalJS(`!document.body.innerText.includes('webpass1')`);
    noLeak ? ok('VNC share password not rendered in page text') : bad('VNC share password leaked in page text');
    await evalJS(`document.getElementById('vm-share-card').scrollIntoView({ block: 'center' })`);
    await sleep(200);
    const shareCap = await send('Page.captureScreenshot', { format: 'png' });
    fs.writeFileSync(OUT.replace(/\.png$/, '-vnc-share.png'), Buffer.from(shareCap.data, 'base64'));

    // Force stop
    await evalJS(`(() => { [...document.querySelectorAll('button')].find(b => b.textContent.trim() === '强制停止')?.click(); return true; })()`);
    (await waitFor(`document.body.innerText.includes('已停止')`, 15000)) ? ok('Web force-stop VM updates state') : bad('Web force-stop VM updates state');
    (await waitFor(`(() => { const s = document.getElementById('vnc-share-status'); return !!(s && s.innerText.includes('虚拟机未运行')); })()`, 15000))
      ? ok('VNC share UI reports VM not running after force-stop') : bad('VNC share UI did not report VM not running after force-stop');

    // Capture screenshot artifact
    const cap = await send('Page.captureScreenshot', { format: 'png' });
    fs.writeFileSync(OUT, Buffer.from(cap.data, 'base64'));

    // Delete VM (auto-confirm)
    await evalJS(`window.confirm = () => true`);
    await evalJS(`(() => { [...document.querySelectorAll('button')].find(b => b.textContent.trim() === '删除')?.click(); return true; })()`);
    (await waitFor(`location.hash === '#/vms'`, 10000)) ? ok('Web delete VM returns to list') : bad('Web delete VM returns to list');
    (await waitFor(`!document.getElementById('vm-detail') && !document.body.innerText.includes(${JSON.stringify(VM_NAME)})`, 10000)) ? ok('deleted VM removed from list') : bad('deleted VM removed from list');
  }

  // Other pages
  const clickRefresh = async () => {
    await evalJS(`(() => { [...document.querySelectorAll('button')].find(b => b.textContent.trim() === '刷新')?.click(); return true; })()`);
    await sleep(350);
  };
  await evalJS(`location.hash = '#/images'`);
  (await bodyHas('镜像管理')) ? ok('Images page renders') : bad('Images page renders');
  await clickRefresh();
  await evalJS(`location.hash = '#/files'`);
  (await bodyHas('文件管理')) ? ok('Files page renders') : bad('Files page renders');
  (await waitFor(`!!document.getElementById('files-upload-form') && !!document.getElementById('files-mkdir-form') && !!document.getElementById('files-list')`))
    ? ok('Files page renders upload, mkdir controls and listing') : bad('Files page controls did not render');
  const filesUsageOk = await waitFor(`(() => {
    const p = document.getElementById('files-usage-pct');
    const d = document.getElementById('files-usage-detail');
    return !!(p && /%/.test(p.innerText) && d && /已用/.test(d.innerText));
  })()`, 10000);
  filesUsageOk ? ok('Files page displays directory disk usage percentage and details') : bad('Files page disk usage display missing');
  const FILE_FOLDER = 'webui-files-' + Date.now().toString(36);
  await evalJS(`(() => {
    const el = document.getElementById('files-mkdir-name');
    el.value = ${JSON.stringify(FILE_FOLDER)};
    document.getElementById('files-mkdir-form').requestSubmit();
    return true;
  })()`);
  (await waitFor(`document.body.innerText.includes(${JSON.stringify(FILE_FOLDER)})`, 10000))
    ? ok('Files page creates directory and lists it') : bad('Files page mkdir did not appear');
  const fileDeleteOk = await evalJS(`(async () => {
    const r = await fetch('/api/v1/files?path=' + encodeURIComponent(${JSON.stringify(FILE_FOLDER)}), { method: 'DELETE', credentials: 'same-origin' });
    return r.ok;
  })()`, true);
  fileDeleteOk ? ok('Files page test directory cleaned up') : bad('Files page cleanup failed');
  await evalJS(`location.hash = '#/network'`);
  (await bodyHas('va-br0')) ? ok('Network page renders va-br0') : bad('Network page renders va-br0');
  await clickRefresh();
  await evalJS(`location.hash = '#/tasks'`);
  (await bodyHas('vm.create')) ? ok('Tasks page lists vm.create task') : bad('Tasks page lists vm.create task');
  await clickRefresh();
  await evalJS(`location.hash = '#/system'`);
  (await bodyHas('libvirt')) ? ok('System page lists libvirt health') : bad('System page lists libvirt health');
  await clickRefresh();
  await sleep(300);
  const cap2 = await send('Page.captureScreenshot', { format: 'png' });
  fs.writeFileSync(OUT.replace(/\.png$/, '-system.png'), Buffer.from(cap2.data, 'base64'));

  // Online system update page
  await evalJS(`location.hash = '#/update'`);
  (await bodyHas('在线更新')) ? ok('Update page renders') : bad('Update page renders');
  (await waitFor(`!!document.getElementById('update-source-url') && !!document.getElementById('update-current-version') && !!document.getElementById('update-available-list')`, 10000))
    ? ok('Update page renders version, source form and version list') : bad('Update page controls did not render');
  const curVer = await evalJS(`(document.getElementById('update-current-version') || {}).innerText || ''`);
  (/^[0-9]+\.[0-9]+/.test(curVer.trim())) ? ok('Update page displays current system version') : bad('Update page current version: ' + JSON.stringify(curVer));
  // Invalid source URL must be rejected by the backend/UI.
  await evalJS(`(() => {
    const u = document.getElementById('update-source-url');
    u.value = 'ftp://invalid.example/updates/';
    u.dispatchEvent(new Event('input', { bubbles: true }));
    document.getElementById('update-source-form').requestSubmit();
    return true;
  })()`);
  (await waitFor(`(() => { const m = document.getElementById('update-source-msg'); return !!(m && m.style.display !== 'none' && /保存失败|无效|http/.test(m.innerText)); })()`, 8000))
    ? ok('Update page rejects invalid non-HTTP source URL') : bad('Update page invalid source URL error not shown');

  const UPDATE_SOURCE = process.env.VIRTAGENT_UPDATE_SOURCE || '';
  if (UPDATE_SOURCE) {
    await evalJS(`(() => {
      const u = document.getElementById('update-source-url');
      u.value = ${JSON.stringify(UPDATE_SOURCE)};
      u.dispatchEvent(new Event('input', { bubbles: true }));
      const rb = document.getElementById('update-auto-reboot');
      rb.checked = true;
      rb.dispatchEvent(new Event('change', { bubbles: true }));
      document.getElementById('update-source-form').requestSubmit();
      return true;
    })()`);
    const listed = await waitFor(`document.querySelectorAll('#update-available-list tbody tr').length >= 3`, 15000);
    listed ? ok('Update page saves source and lists available versions') : bad('Update page did not list available versions');
    const availRows = await evalJS(`[...document.querySelectorAll('#update-available-list tbody tr')].map(tr => tr.innerText.replace(/\\s+/g, ' ').trim())`);
    console.log('Update available:', JSON.stringify(availRows));
    // Upgrade to 0.2.0
    await evalJS(`window.confirm = () => true; (() => { const b = document.querySelector('[data-update-action="apply"][data-version="0.2.0"]'); if (b) b.click(); return !!b; })()`);
    const applied = await waitFor(`(() => {
      const v = document.getElementById('update-installed-version');
      const n = document.getElementById('update-notice');
      return !!(v && v.innerText.trim() === '0.2.0' && n && n.innerText.includes('更新成功') && n.innerText.includes('重启'));
    })()`, 30000);
    if (!applied) {
      const dbg = await evalJS(`({ notice: (document.getElementById('update-notice') || {}).innerText || '', inst: (document.getElementById('update-installed-version') || {}).innerText || '', sourceMsg: (document.getElementById('update-source-msg') || {}).innerText || '' })`);
      console.log('Update apply debug:', JSON.stringify(dbg));
    }
    applied ? ok('Update page applies 0.2.0 and shows success + reboot reminder') : bad('Update page apply did not show success/reboot reminder');
    const stApply = await evalJS(`(async () => { const r = await fetch('/api/v1/system/update', { credentials: 'same-origin' }); return await r.json(); })()`, true);
    (stApply && stApply.installedVersion === '0.2.0' && stApply.lastOperation && stApply.lastOperation.status === 'success' && stApply.lastOperation.toVersion === '0.2.0' && stApply.lastOperation.rebootRequired === true)
      ? ok('Update API reflects successful UI apply (0.2.0, rebootRequired)') : bad('Update API state mismatch after apply: ' + JSON.stringify(stApply).slice(0, 500));
    // Roll back to 0.1.0 using the local backup
    await evalJS(`(() => { const b = document.querySelector('[data-update-action="rollback-local"][data-version="0.1.0"]'); if (b) b.click(); return !!b; })()`);
    const rolled = await waitFor(`(() => {
      const v = document.getElementById('update-installed-version');
      const n = document.getElementById('update-notice');
      return !!(v && v.innerText.trim() === '0.1.0' && n && n.innerText.includes('回退到版本 0.1.0 成功'));
    })()`, 30000);
    if (!rolled) {
      const dbg = await evalJS(`({ notice: (document.getElementById('update-notice') || {}).innerText || '', inst: (document.getElementById('update-installed-version') || {}).innerText || '' })`);
      console.log('Update rollback debug:', JSON.stringify(dbg));
    }
    rolled ? ok('Update page rolls back via local backup to 0.1.0 with reboot reminder') : bad('Update page local-backup rollback did not succeed');
    const stRollback = await evalJS(`(async () => { const r = await fetch('/api/v1/system/update', { credentials: 'same-origin' }); return await r.json(); })()`, true);
    (stRollback && stRollback.installedVersion === '0.1.0' && stRollback.lastOperation && stRollback.lastOperation.action === 'rollback' && stRollback.lastOperation.status === 'success')
      ? ok('Update API reflects successful UI rollback') : bad('Update API state mismatch after rollback: ' + JSON.stringify(stRollback).slice(0, 500));
    // Failure path: 0.3.0 conflicts with sandbox directory -> must show error + auto rollback
    await evalJS(`(() => { const b = document.querySelector('[data-update-action="apply"][data-version="0.3.0"]'); if (b) b.click(); return !!b; })()`);
    const failed = await waitFor(`(() => {
      const n = document.getElementById('update-notice');
      return !!(n && n.innerText.includes('失败') && n.innerText.includes('回滚') && n.innerText.includes('目标路径'));
    })()`, 30000);
    if (!failed) {
      const dbg = await evalJS(`({ notice: (document.getElementById('update-notice') || {}).innerText || '', inst: (document.getElementById('update-installed-version') || {}).innerText || '' })`);
      console.log('Update failure debug:', JSON.stringify(dbg));
    }
    failed ? ok('Update page shows failure error and automatic rollback for 0.3.0') : bad('Update page did not show failure + auto rollback error');
    const stFail = await evalJS(`(async () => { const r = await fetch('/api/v1/system/update', { credentials: 'same-origin' }); return await r.json(); })()`, true);
    (stFail && stFail.installedVersion === '0.1.0' && stFail.lastOperation && stFail.lastOperation.status === 'failed' && stFail.lastOperation.rolledBack === true)
      ? ok('Update API confirms failed apply rolled back to 0.1.0') : bad('Update API state mismatch after failure: ' + JSON.stringify(stFail).slice(0, 500));
    const histRows = await evalJS(`document.querySelectorAll('#update-history-list tbody tr').length`);
    (histRows >= 3) ? ok('Update history lists apply, rollback and failed operations') : bad('Update history rows: ' + histRows);
    await evalJS(`document.getElementById('update-page').scrollIntoView({ block: 'start' })`);
    await sleep(250);
    const updCap = await send('Page.captureScreenshot', { format: 'png' });
    fs.writeFileSync(OUT.replace(/\.png$/, '-update.png'), Buffer.from(updCap.data, 'base64'));
  } else {
    console.log('SKIP: VIRTAGENT_UPDATE_SOURCE not set; live update UI flow skipped');
  }

  if (exceptions.length === 0) ok('no uncaught JS exceptions'); else { bad('uncaught JS exceptions: ' + exceptions.slice(0, 3).join(' | ')); }
} catch (e) {
  bad('smoke script error: ' + e.message);
} finally {
  try { if (ws) ws.close(); } catch (e) { /* ignore */ }
  edge.kill();
  await sleep(300);
  try { fs.rmSync(userDir, { recursive: true, force: true }); } catch (e) { /* ignore */ }
}
const failed = results.filter((r) => r[0] === 'FAIL').length;
console.log(`RESULT pass=${results.length - failed} fail=${failed} screenshot=${OUT}`);
process.exit(failed ? 1 : 0);
