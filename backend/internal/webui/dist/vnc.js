/* Minimal RFB 3.8 (VNC) client over WebSocket for VirtAgentOS.
 * Dependency-free: RFB handshake, Raw encoding (+ DesktopSize pseudo-encoding),
 * keyboard/mouse input via RFB KeyEvent / PointerEvent, rendered to a canvas.
 */
(function () {
  'use strict';

  var KEYMAP = {
    Escape: 0xff1b, Tab: 0xff09, Enter: 0xff0d, Backspace: 0xff08,
    Insert: 0xff63, Delete: 0xffff, Home: 0xff50, End: 0xff57,
    PageUp: 0xff55, PageDown: 0xff56,
    ArrowLeft: 0xff51, ArrowUp: 0xff52, ArrowRight: 0xff53, ArrowDown: 0xff54,
    ShiftLeft: 0xffe1, ShiftRight: 0xffe2, ControlLeft: 0xffe3, ControlRight: 0xffe4,
    AltLeft: 0xffe9, AltRight: 0xffea, MetaLeft: 0xffeb, MetaRight: 0xffec,
    CapsLock: 0xffe5, NumLock: 0xff7f, ScrollLock: 0xff14, Pause: 0xff13,
    PrintScreen: 0xff61, ContextMenu: 0xff67, Space: 0x20,
    F1: 0xffbe, F2: 0xffbf, F3: 0xffc0, F4: 0xffc1, F5: 0xffc2, F6: 0xffc3,
    F7: 0xffc4, F8: 0xffc5, F9: 0xffc6, F10: 0xffc7, F11: 0xffc8, F12: 0xffc9,
    Numpad0: 0xffb0, Numpad1: 0xffb1, Numpad2: 0xffb2, Numpad3: 0xffb3, Numpad4: 0xffb4,
    Numpad5: 0xffb5, Numpad6: 0xffb6, Numpad7: 0xffb7, Numpad8: 0xffb8, Numpad9: 0xffb9,
    NumpadAdd: 0xffab, NumpadSubtract: 0xffad, NumpadMultiply: 0xffaa,
    NumpadDivide: 0xffaf, NumpadDecimal: 0xffae, NumpadEnter: 0xff8d,
    Backquote: 0x60, Minus: 0x2d, Equal: 0x3d, BracketLeft: 0x5b, BracketRight: 0x5d,
    Backslash: 0x5c, Semicolon: 0x3b, Quote: 0x27, Comma: 0x2c, Period: 0x2e, Slash: 0x2f,
    IntlBackslash: 0x5c,
  };
  for (var i = 0; i < 26; i++) KEYMAP['Key' + String.fromCharCode(65 + i)] = 0x61 + i;
  for (var d = 0; d < 10; d++) KEYMAP['Digit' + d] = 0x30 + d;

  var SPECIAL_KEY = {
    Escape: 0xff1b, Tab: 0xff09, Enter: 0xff0d, Backspace: 0xff08,
    Insert: 0xff63, Delete: 0xffff, Home: 0xff50, End: 0xff57,
    PageUp: 0xff55, PageDown: 0xff56,
    ArrowLeft: 0xff51, ArrowUp: 0xff52, ArrowRight: 0xff53, ArrowDown: 0xff54,
    Shift: 0xffe1, Control: 0xffe3, Alt: 0xffe9, Meta: 0xffeb,
    CapsLock: 0xffe5, ' ': 0x20,
  };
  for (var f = 1; f <= 12; f++) SPECIAL_KEY['F' + f] = 0xffbe + (f - 1);

  function keysymForEvent(ev) {
    if (ev.code && KEYMAP[ev.code] !== undefined) return KEYMAP[ev.code];
    if (ev.key && ev.key.length === 1) {
      var cp = ev.key.codePointAt(0);
      return cp <= 0xff ? cp : (0x01000000 | cp);
    }
    if (ev.key && SPECIAL_KEY[ev.key] !== undefined) return SPECIAL_KEY[ev.key];
    return 0;
  }

  function readU16(b, o) { return (b[o] << 8) | b[o + 1]; }
  function readU32(b, o) { return ((b[o] << 24) | (b[o + 1] << 16) | (b[o + 2] << 8) | b[o + 3]) >>> 0; }
  function readI32(b, o) { return (b[o] << 24) | (b[o + 1] << 16) | (b[o + 2] << 8) | b[o + 3]; }
  function writeU16(b, o, v) { b[o] = (v >> 8) & 0xff; b[o + 1] = v & 0xff; }
  function writeU32(b, o, v) {
    b[o] = (v >>> 24) & 0xff; b[o + 1] = (v >>> 16) & 0xff;
    b[o + 2] = (v >>> 8) & 0xff; b[o + 3] = v & 0xff;
  }
  function writeI32(b, o, v) { writeU32(b, o, v >>> 0); }

  function RfbClient(canvas, url, handlers) {
    this.canvas = canvas;
    this.ctx = canvas.getContext('2d');
    this.url = url;
    this.handlers = handlers || {};
    this.ws = null;
    this.rx = new Uint8Array(0);
    this.state = 'idle'; // idle | connecting | handshake | ready | closed
    this.minor = 8;
    this.width = 0;
    this.height = 0;
    this.imageData = null;
    this.fb32 = null;
    this.pressedKeys = new Map();
    this.buttons = 0;
    this.lastX = 0;
    this.lastY = 0;
    this._listeners = [];
    this.stats = { bytesIn: 0, bytesOut: 0, frames: 0, keyEvents: 0, pointerEvents: 0 };
  }

  RfbClient.prototype.setState = function (state, detail) {
    this.state = state;
    if (this.handlers.onState) {
      try { this.handlers.onState(state, detail || ''); } catch (e) { /* ignore */ }
    }
  };

  RfbClient.prototype._send = function (bytes) {
    if (!this.ws || this.ws.readyState !== 1) return false;
    try {
      this.ws.send(bytes);
      this.stats.bytesOut += bytes.length || bytes.byteLength || 0;
      return true;
    } catch (e) {
      return false;
    }
  };

  RfbClient.prototype.connect = function () {
    if (this.ws && (this.state === 'connecting' || this.state === 'handshake' || this.state === 'ready')) return;
    this._removeInput();
    this.rx = new Uint8Array(0);
    this.pressedKeys.clear();
    this.buttons = 0;
    this.setState('connecting');
    var self = this;
    var ws;
    try { ws = new WebSocket(this.url); }
    catch (e) { this.setState('closed', '无法创建 WebSocket: ' + e.message); return; }
    ws.binaryType = 'arraybuffer';
    this.ws = ws;
    ws.onopen = function () {
      if (self.ws !== ws) return;
      self.setState('handshake');
    };
    ws.onmessage = function (ev) {
      if (self.ws !== ws) return;
      if (ev.data instanceof ArrayBuffer) {
        self._onData(new Uint8Array(ev.data));
      } else if (ev.data && typeof ev.data.arrayBuffer === 'function') {
        ev.data.arrayBuffer().then(function (buf) {
          if (self.ws === ws) self._onData(new Uint8Array(buf));
        }).catch(function () { /* ignore */ });
      }
    };
    ws.onerror = function () { /* onclose reports the failure */ };
    ws.onclose = function (ev) {
      if (self.ws !== ws) return;
      var reason = ev.reason || (ev.code === 1006 ? '连接失败或已断开（请确认虚拟机仍在运行）' : (ev.code === 1000 ? '连接已断开' : '连接异常断开 (code ' + ev.code + ')'));
      self._cleanup(false);
      self.setState('closed', reason);
    };
    this._installInput();
  };

  RfbClient.prototype.disconnect = function () {
    if (this.state === 'closed' || this.state === 'idle') {
      this._cleanup(true);
      return;
    }
    this._cleanup(true);
    this.setState('closed', '已断开连接');
  };

  RfbClient.prototype._cleanup = function (sendRelease) {
    if (sendRelease) this._releaseAll();
    var ws = this.ws;
    this.ws = null;
    if (ws) {
      try { if (ws.readyState === 0 || ws.readyState === 1) ws.close(1000, 'closed'); } catch (e) { /* ignore */ }
    }
    this._removeInput();
    this.pressedKeys.clear();
    this.buttons = 0;
  };

  RfbClient.prototype._fail = function (msg) {
    this._cleanup(true);
    this.setState('closed', msg || 'VNC 连接失败');
  };

  RfbClient.prototype._onData = function (chunk) {
    if (!chunk || !chunk.length) return;
    this.stats.bytesIn += chunk.length;
    var merged = new Uint8Array(this.rx.length + chunk.length);
    merged.set(this.rx, 0);
    merged.set(chunk, this.rx.length);
    this.rx = merged;
    try { this._process(); }
    catch (e) { this._fail(e && e.message ? e.message : String(e)); }
  };

  RfbClient.prototype._process = function () {
    while (true) {
      if (this.state === 'handshake') {
        if (this.rx.length < 12) return;
        var ver = '';
        for (var i = 0; i < 12; i++) ver += String.fromCharCode(this.rx[i]);
        if (ver.indexOf('RFB ') !== 0) throw new Error('VNC 协议版本无效: ' + JSON.stringify(ver));
        var major = parseInt(ver.slice(4, 7), 10);
        var minor = parseInt(ver.slice(8, 11), 10);
        if (major !== 3) throw new Error('不支持的 VNC 协议版本: ' + ver.trim());
        var chosen = minor >= 8 ? 8 : (minor === 7 ? 7 : 3);
        this.minor = chosen;
        this.rx = this.rx.slice(12);
        this._send(new TextEncoder().encode('RFB 003.00' + chosen + '\n'));
        this.state = 'security';
        continue;
      }
      if (this.state === 'security') {
        if (this.minor >= 8) {
          if (this.rx.length < 1) return;
          var n = this.rx[0];
          if (n === 0) {
            if (this.rx.length < 5) return;
            var rlen = readU32(this.rx, 1);
            if (rlen > 4096) throw new Error('VNC 服务器拒绝连接');
            if (this.rx.length < 5 + rlen) return;
            var reason = new TextDecoder().decode(this.rx.subarray(5, 5 + rlen));
            throw new Error('VNC 服务器拒绝连接: ' + reason);
          }
          if (this.rx.length < 1 + n) return;
          var types = Array.from(this.rx.subarray(1, 1 + n));
          this.rx = this.rx.slice(1 + n);
          if (types.indexOf(1) === -1) throw new Error('VNC 服务器要求不支持的认证方式: ' + types.join(','));
          this._send(new Uint8Array([1]));
          this.state = 'secresult';
          continue;
        }
        if (this.minor === 7) {
          if (this.rx.length < 1) return;
          var n7 = this.rx[0];
          if (n7 === 0) {
            if (this.rx.length < 5) return;
            var rlen7 = readU32(this.rx, 1);
            if (this.rx.length < 5 + rlen7) return;
            throw new Error('VNC 服务器拒绝连接: ' + new TextDecoder().decode(this.rx.subarray(5, 5 + rlen7)));
          }
          if (this.rx.length < 1 + n7) return;
          var types7 = Array.from(this.rx.subarray(1, 1 + n7));
          this.rx = this.rx.slice(1 + n7);
          if (types7.indexOf(1) === -1) throw new Error('VNC 服务器要求不支持的认证方式: ' + types7.join(','));
          this._send(new Uint8Array([1]));
          this.state = 'clientinit';
          continue;
        }
        if (this.rx.length < 4) return;
        var t3 = readU32(this.rx, 0);
        this.rx = this.rx.slice(4);
        if (t3 !== 1) throw new Error('VNC 服务器要求不支持的认证方式: ' + t3);
        this.state = 'clientinit';
        continue;
      }
      if (this.state === 'secresult') {
        if (this.rx.length < 4) return;
        var res = readU32(this.rx, 0);
        this.rx = this.rx.slice(4);
        if (res !== 0) throw new Error('VNC 认证失败');
        this.state = 'clientinit';
        continue;
      }
      if (this.state === 'clientinit') {
        this._send(new Uint8Array([1]));
        this.state = 'serverinit';
        continue;
      }
      if (this.state === 'serverinit') {
        if (this.rx.length < 24) return;
        var w = readU16(this.rx, 0);
        var h = readU16(this.rx, 2);
        if (!w || !h) throw new Error('VNC 分辨率无效');
        var nameLen = readU32(this.rx, 20);
        if (nameLen > 4096) throw new Error('VNC 桌面名称过长');
        if (this.rx.length < 24 + nameLen) return;
        var name = new TextDecoder().decode(this.rx.subarray(24, 24 + nameLen));
        this.rx = this.rx.slice(24 + nameLen);
        this._resize(w, h);
        this._sendSetPixelFormat();
        this._sendSetEncodings();
        this._requestUpdate(false);
        this.state = 'ready';
        this.setState('ready', name);
        if (this.handlers.onReady) {
          try { this.handlers.onReady({ width: w, height: h, name: name }); } catch (e) { /* ignore */ }
        }
        continue;
      }
      if (this.state === 'ready') {
        if (!this._processServerMessage()) return;
        continue;
      }
      return;
    }
  };

  RfbClient.prototype._resize = function (w, h) {
    if (!w || !h) return;
    this.width = w;
    this.height = h;
    this.canvas.width = w;
    this.canvas.height = h;
    this.imageData = this.ctx.createImageData(w, h);
    var data = this.imageData.data;
    for (var i = 3; i < data.length; i += 4) data[i] = 255;
    this.fb32 = new Uint32Array(data.buffer);
    this.ctx.putImageData(this.imageData, 0, 0);
  };

  RfbClient.prototype._sendSetPixelFormat = function () {
    var m = new Uint8Array(20);
    m[0] = 0;
    m[4] = 32; m[5] = 24; m[6] = 0; m[7] = 1;
    writeU16(m, 8, 255); writeU16(m, 10, 255); writeU16(m, 12, 255);
    m[14] = 16; m[15] = 8; m[16] = 0;
    this._send(m);
  };

  RfbClient.prototype._sendSetEncodings = function () {
    var encodings = [0, -223]; // Raw + DesktopSize pseudo-encoding
    var m = new Uint8Array(4 + encodings.length * 4);
    m[0] = 2;
    writeU16(m, 2, encodings.length);
    for (var i = 0; i < encodings.length; i++) writeI32(m, 4 + i * 4, encodings[i]);
    this._send(m);
  };

  RfbClient.prototype._requestUpdate = function (incremental) {
    var m = new Uint8Array(10);
    m[0] = 3;
    m[1] = incremental ? 1 : 0;
    writeU16(m, 2, 0); writeU16(m, 4, 0);
    writeU16(m, 6, this.width); writeU16(m, 8, this.height);
    this._send(m);
  };

  RfbClient.prototype._processServerMessage = function () {
    var b = this.rx;
    if (b.length < 1) return false;
    var type = b[0];
    if (type === 0) { // FramebufferUpdate
      if (b.length < 4) return false;
      var count = readU16(b, 2);
      var off = 4;
      var actions = [];
      for (var i = 0; i < count; i++) {
        if (b.length < off + 12) return false;
        var x = readU16(b, off), y = readU16(b, off + 2);
        var w = readU16(b, off + 4), h = readU16(b, off + 6);
        var enc = readI32(b, off + 8);
        off += 12;
        if (enc === 0) {
          var bytes = w * h * 4;
          if (b.length < off + bytes) return false;
          actions.push({ kind: 'raw', x: x, y: y, w: w, h: h, off: off, bytes: bytes });
          off += bytes;
        } else if (enc === -223) { // DesktopSize pseudo-encoding
          actions.push({ kind: 'resize', w: w, h: h });
        } else if (enc === -224) { // LastRect pseudo-encoding
          break;
        } else {
          throw new Error('不支持的 VNC 编码: ' + enc);
        }
      }
      var resized = false;
      for (var a = 0; a < actions.length; a++) {
        var act = actions[a];
        if (act.kind === 'resize') {
          this._resize(act.w, act.h);
          resized = true;
        } else {
          this._drawRaw(act.x, act.y, act.w, act.h, b.subarray(act.off, act.off + act.bytes));
        }
      }
      if (actions.length) this.ctx.putImageData(this.imageData, 0, 0);
      this.stats.frames++;
      this.rx = b.subarray(off);
      this._requestUpdate(!resized);
      return true;
    }
    if (type === 1) { // SetColourMapEntries
      if (b.length < 6) return false;
      var total = 6 + readU16(b, 4) * 6;
      if (b.length < total) return false;
      this.rx = b.subarray(total);
      return true;
    }
    if (type === 2) { // Bell
      this.rx = b.subarray(1);
      return true;
    }
    if (type === 3) { // ServerCutText
      if (b.length < 8) return false;
      var len = readU32(b, 4);
      if (len > 8 << 20) throw new Error('VNC 剪贴板文本过长');
      if (b.length < 8 + len) return false;
      this.rx = b.subarray(8 + len);
      return true;
    }
    throw new Error('不支持的 VNC 服务端消息类型: ' + type);
  };

  RfbClient.prototype._drawRaw = function (x, y, w, h, data) {
    if (!this.fb32 || !this.imageData) return;
    var fw = this.width, fh = this.height;
    var src;
    if ((data.byteOffset & 3) === 0 && (data.byteLength & 3) === 0) {
      src = new Uint32Array(data.buffer, data.byteOffset, w * h);
    } else {
      var tmp = new Uint8Array(w * h * 4);
      tmp.set(data);
      src = new Uint32Array(tmp.buffer);
    }
    var fb = this.fb32;
    for (var row = 0; row < h; row++) {
      var dy = y + row;
      if (dy < 0 || dy >= fh) continue;
      for (var col = 0; col < w; col++) {
        var dx = x + col;
        if (dx < 0 || dx >= fw) continue;
        var v = src[row * w + col];
        // Server pixel (little-endian) is 0x00RRGGBB; ImageData pixel is 0xAABBGGRR.
        fb[dy * fw + dx] = (0xff000000 | ((v & 0xff) << 16) | (v & 0xff00) | ((v >>> 16) & 0xff)) >>> 0;
      }
    }
  };

  // ---------- input ----------
  RfbClient.prototype._installInput = function () {
    if (this._listeners.length) return;
    var self = this;
    var c = this.canvas;
    var listen = function (el, name, fn, opts) {
      el.addEventListener(name, fn, opts);
      self._listeners.push([el, name, fn, opts]);
    };
    var releaseAll = function () { self._releaseAll(); };

    listen(c, 'keydown', function (ev) {
      if (self.state !== 'ready') return;
      var ks = keysymForEvent(ev);
      if (!ks) return;
      ev.preventDefault();
      if (!ev.repeat) self.pressedKeys.set(ev.code || ('key:' + ks), ks);
      else if (!self.pressedKeys.has(ev.code || ('key:' + ks))) self.pressedKeys.set(ev.code || ('key:' + ks), ks);
      self._sendKey(ks, true);
    });
    listen(c, 'keyup', function (ev) {
      if (self.state !== 'ready') return;
      var id = ev.code || ('key:' + keysymForEvent(ev));
      var ks = self.pressedKeys.get(id);
      if (ks === undefined) ks = keysymForEvent(ev);
      self.pressedKeys.delete(id);
      if (!ks) return;
      ev.preventDefault();
      self._sendKey(ks, false);
    });
    listen(window, 'blur', releaseAll);

    var pointerPos = function (ev) {
      var rect = c.getBoundingClientRect();
      if (!rect.width || !rect.height || !self.width || !self.height) return { x: 0, y: 0 };
      var x = Math.floor((ev.clientX - rect.left) * self.width / rect.width);
      var y = Math.floor((ev.clientY - rect.top) * self.height / rect.height);
      return {
        x: Math.max(0, Math.min(self.width - 1, x)),
        y: Math.max(0, Math.min(self.height - 1, y)),
      };
    };
    var sendPos = function (p) {
      self.lastX = p.x; self.lastY = p.y;
      self._sendPointer(p.x, p.y, self.buttons);
    };
    listen(c, 'mousedown', function (ev) {
      if (self.state !== 'ready') return;
      c.focus();
      var mask = ev.button === 0 ? 1 : (ev.button === 1 ? 2 : (ev.button === 2 ? 4 : 0));
      if (!mask) return;
      ev.preventDefault();
      var p = pointerPos(ev);
      self.lastX = p.x; self.lastY = p.y;
      self.buttons |= mask;
      self._sendPointer(p.x, p.y, self.buttons);
    });
    listen(window, 'mouseup', function (ev) {
      if (self.state !== 'ready' || !self.buttons) return;
      var mask = ev.button === 0 ? 1 : (ev.button === 1 ? 2 : (ev.button === 2 ? 4 : 0));
      if (!mask) return;
      self.buttons &= ~mask;
      self._sendPointer(self.lastX, self.lastY, self.buttons);
    });
    listen(c, 'mousemove', function (ev) {
      if (self.state !== 'ready') return;
      var p = pointerPos(ev);
      if (p.x === self.lastX && p.y === self.lastY) return;
      sendPos(p);
    });
    listen(c, 'contextmenu', function (ev) { ev.preventDefault(); });
    listen(c, 'wheel', function (ev) {
      if (self.state !== 'ready') return;
      ev.preventDefault();
      var p = pointerPos(ev);
      var mask = 0;
      if (ev.deltaY < 0) mask = 8;      // button 4: wheel up
      else if (ev.deltaY > 0) mask = 16; // button 5: wheel down
      else if (ev.deltaX < 0) mask = 32; // button 6: wheel left
      else if (ev.deltaX > 0) mask = 64; // button 7: wheel right
      if (!mask) return;
      self.lastX = p.x; self.lastY = p.y;
      self._sendPointer(p.x, p.y, self.buttons | mask);
      self._sendPointer(p.x, p.y, self.buttons);
    }, { passive: false });
  };

  RfbClient.prototype._removeInput = function () {
    for (var i = 0; i < this._listeners.length; i++) {
      var l = this._listeners[i];
      try { l[0].removeEventListener(l[1], l[2], l[3]); } catch (e) { /* ignore */ }
    }
    this._listeners = [];
  };

  RfbClient.prototype._releaseAll = function () {
    if (this.state === 'ready' && this.ws && this.ws.readyState === 1) {
      var self = this;
      this.pressedKeys.forEach(function (ks) { self._sendKey(ks, false); });
      if (this.buttons) this._sendPointer(this.lastX, this.lastY, 0);
    }
    this.pressedKeys.clear();
    this.buttons = 0;
  };

  RfbClient.prototype._sendKey = function (keysym, down) {
    var m = new Uint8Array(8);
    m[0] = 4;
    m[1] = down ? 1 : 0;
    writeU32(m, 4, keysym >>> 0);
    this.stats.keyEvents++;
    this._send(m);
  };

  RfbClient.prototype._sendPointer = function (x, y, mask) {
    var m = new Uint8Array(6);
    m[0] = 5;
    m[1] = mask & 0xff;
    writeU16(m, 2, Math.max(0, Math.min(65535, x)));
    writeU16(m, 4, Math.max(0, Math.min(65535, y)));
    this.stats.pointerEvents++;
    this._send(m);
  };

  RfbClient.prototype.sendCtrlAltDel = function () {
    if (this.state !== 'ready') return;
    var seq = [[0xffe3, true], [0xffe9, true], [0xffff, true], [0xffff, false], [0xffe9, false], [0xffe3, false]];
    for (var i = 0; i < seq.length; i++) this._sendKey(seq[i][0], seq[i][1]);
  };

  window.VirtAgentVNC = RfbClient;
})();
