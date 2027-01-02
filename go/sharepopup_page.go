// SPDX-License-Identifier: GPL-3.0-only

package main

import (
	"net/http"
	"strings"
)

// sharePopupHTML 是 Windows「发送到手机」迷你分享窗页面：只做三件事——
// 展示待发送文件、列出可直发的手机/设备、点一下立即发送，和主界面共用同一套后端。
const sharePopupHTML = `<!doctype html>
<html lang="zh-CN">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<meta name="color-scheme" content="light">
<title>光埠快传 · 发送到手机</title>
<link rel="icon" type="image/png" href="/assets/icon.png?v=2">
<style id="accentVars">{{ACCENT_CSS}}</style>
<style>
*{box-sizing:border-box;margin:0;padding:0}
html,body{width:100%;height:100%;overflow:hidden;background:#eef7ff}
body{font-family:-apple-system,"SF Pro Display","SF Pro Text","PingFang SC","HarmonyOS Sans SC","Microsoft YaHei UI","Segoe UI",system-ui,sans-serif;
  color:#071a38;user-select:none;-webkit-user-select:none;-webkit-font-smoothing:antialiased;text-rendering:optimizeLegibility;letter-spacing:.01em}
button{font-family:inherit}
.stage{--acc:#4fa8ff;--acc-hi:#8fd4ff;--acc-2:#6cc0ff;--acc-strong:#3d9bf0;--acc-deep:#2678d6;
  --acc-rgb:79,168,255;--acc-hi-rgb:143,212,255;--acc-2-rgb:108,192,255;--acc-deep-rgb:38,120,214;
  position:relative;width:100%;height:100%;display:flex;flex-direction:column;padding:20px 22px 18px;overflow:hidden;border-radius:26px;
  background:
    radial-gradient(96% 72% at 10% 0%,rgba(143,212,255,.30),transparent 60%),
    radial-gradient(74% 62% at 100% 8%,rgba(108,192,255,.18),transparent 62%),
    radial-gradient(82% 64% at 52% 112%,rgba(214,236,255,.22),transparent 64%),
    linear-gradient(155deg,#ffffff 0%,#f6fbff 50%,#f1f9ff 100%);
  box-shadow:inset 0 0 0 1px rgba(255,255,255,.96),inset 0 2px 22px rgba(255,255,255,.92);
  opacity:0;transform:scale(.95) translateY(10px);
  transition:opacity .24s ease,transform .42s cubic-bezier(.22,1.32,.36,1)}
body.ready .stage{opacity:1;transform:none}
.aurora{position:absolute;border-radius:50%;filter:blur(44px);pointer-events:none;opacity:.5}
.a1{width:210px;height:210px;left:-80px;top:-92px;background:rgba(143,212,255,.38)}
.a2{width:200px;height:200px;right:-82px;top:70px;background:rgba(108,192,255,.24)}
.a3{width:200px;height:150px;left:30%;bottom:-92px;background:rgba(190,232,255,.32)}
.top{position:relative;z-index:2;display:flex;align-items:center;gap:10px;flex:none;cursor:grab}
.top:active{cursor:grabbing}
.logo{width:36px;height:36px;border-radius:12px;display:grid;place-items:center;flex:none;color:#fff;font-size:16px;font-weight:800;
  background:linear-gradient(150deg,#8fd4ff,#4fa8ff 72%);
  box-shadow:0 6px 14px -8px rgba(38,120,214,.38),inset 0 1px 0 rgba(255,255,255,.55)}
.ttl{flex:1;min-width:0}
.ttl b{display:block;font-size:17.5px;font-weight:800;color:#17324f;letter-spacing:.03em;line-height:1.2}
.ttl span{display:block;margin-top:2px;font-size:11px;font-weight:600;color:#6f8fb5;white-space:nowrap;overflow:hidden;text-overflow:ellipsis}
.x{width:30px;height:30px;border:0;border-radius:50%;flex:none;cursor:pointer;color:#5d83ae;font-size:17px;line-height:1;font-weight:600;
  background:rgba(255,255,255,.76);box-shadow:inset 0 0 0 1px rgba(150,178,216,.26),0 4px 10px -7px rgba(60,95,145,.24);transition:background .18s,transform .18s}
.x:hover{background:#fff;color:#143663;transform:scale(1.04)}
.x:active{transform:scale(.94)}
.body{position:relative;z-index:2;flex:1;min-height:0;display:flex;flex-direction:column;gap:10px;margin-top:14px;overflow:hidden}
.sec-label{display:flex;align-items:baseline;justify-content:space-between;flex:none;padding:0 2px}
.sec-label b{font-size:12px;font-weight:800;color:#5d83ae;letter-spacing:.06em}
.sec-label span{font-size:11px;font-weight:600;color:#8fb0d4}
.files{flex:none;display:flex;flex-direction:column;gap:6px;max-height:168px;overflow:auto;padding-right:2px}
.files::-webkit-scrollbar,.targets::-webkit-scrollbar{width:5px}
.files::-webkit-scrollbar-thumb,.targets::-webkit-scrollbar-thumb{background:rgba(79,168,255,.32);border-radius:999px}
.file{display:flex;align-items:center;gap:9px;padding:8px 10px;border-radius:13px;background:rgba(255,255,255,.82);
  box-shadow:inset 0 0 0 1px rgba(130,192,255,.26),inset 0 1px 0 #fff}
.badge{width:30px;height:30px;border-radius:10px;display:grid;place-items:center;flex:none;color:#fff;font-size:12.5px;font-weight:800;
  background:linear-gradient(150deg,#8fd4ff,#55adff);box-shadow:0 4px 9px -6px rgba(38,120,214,.32)}
.file-main{flex:1;min-width:0}
.file-name{font-size:13px;font-weight:700;color:#17324f;white-space:nowrap;overflow:hidden;text-overflow:ellipsis}
.file-size{font-size:10.5px;font-weight:600;color:#7f9fc4;margin-top:1px}
.more{font-size:11px;font-weight:650;color:#6790bc;text-align:center;padding:2px 0 0}
.targets{flex:none;display:flex;flex-direction:column;gap:6px;max-height:172px;overflow:auto;padding-right:2px}
.target{display:flex;align-items:center;gap:9px;width:100%;padding:9px 10px;border:0;cursor:pointer;text-align:left;border-radius:14px;
  background:rgba(255,255,255,.76);box-shadow:inset 0 0 0 1px rgba(130,192,255,.26),inset 0 1px 0 #fff;
  transition:background .18s,box-shadow .2s,transform .16s}
.target:hover{background:#fff;transform:translateY(-1px)}
.target.sel{background:linear-gradient(145deg,#ffffff,#e9f5ff);
  box-shadow:inset 0 0 0 1.4px #7fbfff,0 6px 16px -12px rgba(38,120,214,.4)}
.target:active{transform:scale(.985)}
.t-ico{width:34px;height:34px;border-radius:12px;display:grid;place-items:center;flex:none;font-size:14px;font-weight:800;color:#fff;
  background:linear-gradient(150deg,#8fd4ff,#55adff);box-shadow:0 4px 9px -7px rgba(38,120,214,.32)}
.target.sel .t-ico{background:linear-gradient(150deg,#59b2ff,#3d9bf0)}
.t-main{flex:1;min-width:0}
.t-name{display:block;font-size:13.5px;font-weight:750;color:#17324f;white-space:nowrap;overflow:hidden;text-overflow:ellipsis}
.t-sub{display:block;font-size:10.5px;font-weight:600;color:#7f9fc4;margin-top:1px;white-space:nowrap;overflow:hidden;text-overflow:ellipsis}
.radio{width:18px;height:18px;border-radius:50%;flex:none;display:grid;place-items:center;background:rgba(255,255,255,.9);
  box-shadow:inset 0 0 0 1.4px rgba(127,191,255,.65);color:#fff;font-size:11px;font-weight:800}
.target.sel .radio{background:#4fa8ff;box-shadow:inset 0 0 0 1.4px #4fa8ff}
.empty{flex:none;padding:14px 13px;border-radius:14px;background:rgba(255,255,255,.74);
  box-shadow:inset 0 0 0 1px rgba(130,192,255,.26);font-size:12px;line-height:1.6;color:#6489b3;text-align:center}
.empty b{display:block;font-size:13px;color:#21578f;margin-bottom:3px}
.status{flex:none;display:none;padding:9px 12px;border-radius:12px;font-size:12px;font-weight:650;line-height:1.45}
.status.show{display:block}
.status.err{color:#c24c5b;background:rgba(254,240,242,.95);box-shadow:inset 0 0 0 1px rgba(224,107,120,.24)}
.status.ok{color:#1e8c66;background:rgba(235,250,244,.95);box-shadow:inset 0 0 0 1px rgba(52,185,140,.24)}
.foot{position:relative;z-index:2;flex:none;margin-top:12px}
.go{width:100%;height:48px;border:0;border-radius:999px;cursor:pointer;color:#fff;font-size:14.5px;font-weight:800;letter-spacing:.04em;
  background:linear-gradient(140deg,#6cc0ff 0%,#43a0f2 55%,#5bb4ff 100%);
  box-shadow:0 12px 22px -14px rgba(38,120,214,.42),inset 0 1px 0 rgba(255,255,255,.6),inset 0 -6px 12px rgba(20,85,160,.14);
  text-shadow:0 1px 1px rgba(20,85,160,.25);
  transition:transform .16s ease,filter .2s ease,opacity .2s ease}
.go:hover{filter:brightness(1.06);transform:translateY(-1px)}
.go:active{transform:scale(.975)}
.go:disabled{opacity:.5;cursor:default;transform:none;filter:saturate(.55)}
.hint{margin-top:8px;text-align:center;font-size:10.5px;font-weight:600;color:#7f9fc4;white-space:nowrap;overflow:hidden;text-overflow:ellipsis}
</style>
</head>
<body>
<div class="stage">
  <div class="aurora a1"></div><div class="aurora a2"></div><div class="aurora a3"></div>
  <div class="top" id="dragBar">
    <div class="logo">光</div>
    <div class="ttl"><b>发送到手机</b><span>光埠快传 · 端到端加密 · 不经过云端</span></div>
    <button class="x" type="button" data-close title="关闭">×</button>
  </div>
  <div class="body">
    <div class="sec-label"><b>待发送内容</b><span id="countLbl"></span></div>
    <div class="files" id="files"></div>
    <div class="sec-label"><b>发送到</b><span id="targetLbl"></span></div>
    <div class="targets" id="targets"></div>
    <div class="status" id="status"></div>
  </div>
  <div class="foot">
    <button class="go" id="go" type="button" disabled>请选择设备</button>
    <div class="hint">文件只在局域网内点对点传输，不经过任何服务器</div>
  </div>
</div>
<script>
(function(){
  var $ = function(s){ return document.querySelector(s); };
  var items = [], seen = {}, targets = [], selKey = '', sending = false, success = false;
  var note = '', lastFilesSig = '', lastTargetsSig = '', lastFootSig = '';
  function esc(s){ return String(s == null ? '' : s).replace(/[&<>"']/g, function(c){ return {'&':'&amp;','<':'&lt;','>':'&gt;','"':'&quot;',"'":'&#39;'}[c]; }); }
  function fmtBytes(n){
    n = Number(n) || 0;
    if (n < 1024) return n + ' B';
    if (n < 1048576) return (n / 1024).toFixed(n < 10240 ? 1 : 0) + ' KB';
    if (n < 1073741824) return (n / 1048576).toFixed(n < 10485760 ? 1 : 0) + ' MB';
    return (n / 1073741824).toFixed(2) + ' GB';
  }
  function postWin(action){
    try { window.chrome.webview.postMessage(JSON.stringify({ type: 'sharewin', action: action })); } catch(e){}
  }
  function extractErr(xhr){
    try { var j = JSON.parse(xhr.responseText || '{}'); return j.error || ''; } catch(e){ return ''; }
  }
  function api(path, body){
    return new Promise(function(resolve, reject){
      var x = new XMLHttpRequest();
      x.open(body === undefined ? 'GET' : 'POST', path, true);
      if (body !== undefined) x.setRequestHeader('Content-Type', 'application/json');
      x.onreadystatechange = function(){
        if (x.readyState !== 4) return;
        var j = null;
        try { j = JSON.parse(x.responseText || '{}'); } catch(e){}
        if (x.status >= 200 && x.status < 300 && (!j || j.ok !== false)) resolve(j || {});
        else reject(new Error((j && j.error) || extractErr(x) || ('请求失败 ' + x.status)));
      };
      x.onerror = function(){ reject(new Error('无法连接光埠快传后台服务')); };
      x.send(body === undefined ? null : JSON.stringify(body));
    });
  }
  function selectedTarget(){
    for (var i = 0; i < targets.length; i++) if (targets[i].key === selKey) return targets[i];
    return null;
  }
  function renderFiles(){
    var sig = items.map(function(it){ return it.id + ':' + it.name + ':' + it.size; }).join('|');
    if (sig === lastFilesSig) return;
    lastFilesSig = sig;
    var box = $('#files');
    if (!items.length){
      box.innerHTML = '<div class="empty"><b>还没有选择文件</b>在资源管理器里右键文件，选择「发送到 → 光埠快传」或「用光埠快传发送」</div>';
      $('#countLbl').textContent = '';
      return;
    }
    $('#countLbl').textContent = '共 ' + items.length + ' 项';
    var html = '';
    var show = Math.min(items.length, 5);
    for (var i = 0; i < show; i++){
      var it = items[i];
      html += '<div class="file"><div class="badge">件</div><div class="file-main">'
        + '<div class="file-name" title="' + esc(it.path) + '">' + esc(it.name || '文件') + '</div>'
        + '<div class="file-size">' + esc(fmtBytes(it.size)) + '</div></div></div>';
    }
    if (items.length > show) html += '<div class="more">另有 ' + (items.length - show) + ' 个文件，将一并发送</div>';
    box.innerHTML = html;
  }
  function renderTargets(){
    var sig = targets.map(function(t){ return t.key + ':' + t.name + ':' + t.sub; }).join('|') + '#' + selKey + '#' + (sending ? '1' : '0');
    if (sig === lastTargetsSig) return;
    lastTargetsSig = sig;
    var box = $('#targets');
    $('#targetLbl').textContent = targets.length ? ('发现 ' + targets.length + ' 台设备') : '';
    if (!targets.length){
      box.innerHTML = '<div class="empty"><b>附近没有发现可发送的设备</b>请确认手机和电脑连同一个 Wi-Fi；华为分享选择「所有人可见（10 分钟）」，或打开手机端光埠快传 App。</div>';
      return;
    }
    var html = '';
    for (var i = 0; i < targets.length; i++){
      var t = targets[i], sel = t.key === selKey;
      html += '<button type="button" class="target' + (sel ? ' sel' : '') + '" data-target="' + esc(t.key) + '">'
        + '<span class="t-ico">机</span><span class="t-main"><span class="t-name">' + esc(t.name) + '</span>'
        + '<span class="t-sub">' + esc(t.sub) + '</span></span>'
        + '<span class="radio">' + (sel ? '✓' : '') + '</span></button>';
    }
    box.innerHTML = html;
  }
  function renderFoot(){
    var t = selectedTarget();
    var label = '请选择设备';
    if (t){
      var nm = t.name && t.name.length > 12 ? t.name.slice(0, 11) + '…' : (t.name || '设备');
      label = '发送到「' + nm + '」';
    }
    var disabled = sending || success || !items.length || !t;
    var sig = label + '#' + (disabled ? '1' : '0') + '#' + sending + '#' + success;
    if (sig !== lastFootSig){
      lastFootSig = sig;
      var go = $('#go');
      go.textContent = sending ? '正在发送…' : (success ? '已发送' : label);
      go.disabled = disabled;
    }
    var st = $('#status');
    var msg = '', cls = '';
    if (success){ msg = success; cls = 'ok'; }
    else if (note){ msg = note; cls = 'err'; }
    else if (sending){ msg = '正在准备发送…'; cls = ''; }
    if (!msg){ st.className = 'status'; st.textContent = ''; }
    else { st.className = 'status show ' + cls; st.textContent = msg; }
  }
  function render(){ renderFiles(); renderTargets(); renderFoot(); }
  var lastNote = '', lastSuccess = '';
  function setNote(s){ note = s || ''; if (note !== lastNote){ lastNote = note; lastFootSig = ''; } render(); }
  function setSuccess(s){ success = s || ''; if (success !== lastSuccess){ lastSuccess = success; lastFootSig = ''; } render(); }

  function pollPending(){
    if (sending) return;
    fetch('/api/send/share-pending', { cache: 'no-store' }).then(function(r){ return r.json(); }).then(function(j){
      var list = (j && j.items) || [], added = false;
      for (var i = 0; i < list.length; i++){
        var it = list[i];
        if (!it || !it.id || seen[it.id]) continue;
        seen[it.id] = true; items.push(it); added = true;
      }
      if (added){ if (note) { note = ''; lastNote = ''; } render(); }
    }).catch(function(){});
  }
  function loadTargets(){
    fetch('/api/state', { cache: 'no-store' }).then(function(r){ return r.json(); }).then(function(j){
      var out = [], lan = (j && j.devices) || [];
      for (var i = 0; i < lan.length; i++){
        var d = lan[i];
        if (!d || !d.host || d.old) continue;
        var src = d.source || '';
        if (src === 'mdns' || src === 'apppair' || src === 'adbpair' || src === 'adbdisc' || src === 'appnear') continue;
        out.push({ key: 'lan:' + d.host, kind: src === 'adb' ? 'adb' : 'lan', peer: d.host, port: d.port || 53319,
          serial: d.serial || '', name: d.name || d.host, sub: src === 'adb' ? 'ADB 调试直推' : '华为分享 / 局域网直传' });
      }
      var m = (j && j.mirror) || {}, devs = m.devices || [];
      for (var k = 0; k < devs.length; k++){
        var a = devs[k];
        if (!a || a.state !== 'device' || !a.serial) continue;
        var nm = a.name || a.model || a.serial;
        var dup = false;
        for (var x = 0; x < out.length; x++){ if (out[x].serial === a.serial || out[x].name === nm){ dup = true; break; } }
        if (dup) continue;
        out.push({ key: 'adb:' + a.serial, kind: 'adb', serial: a.serial, name: nm, sub: 'ADB 调试直推' });
      }
      targets = out;
      var alive = false;
      for (var v = 0; v < targets.length; v++) if (targets[v].key === selKey) alive = true;
      if (!alive) selKey = targets.length ? targets[0].key : '';
      render();
    }).catch(function(){});
  }
  function sendNow(){
    if (sending || success) return;
    var t = selectedTarget();
    if (!t){ setNote('请先选择要发送到的设备'); return; }
    if (!items.length){ setNote('没有待发送的文件'); return; }
    sending = true; setNote(''); render();
    var files = items.map(function(x){ return x.path; });
    var ids = items.map(function(x){ return x.id; });
    api('/api/send/share-ack', { ids: ids }).catch(function(){});
    var req = t.kind === 'adb'
      ? api('/api/mirror/push-device', { serial: t.serial, files: files })
      : api('/api/send', { peer: t.peer, port: t.port || 53319, files: files });
    req.then(function(j){
      sending = false;
      if (t.kind === 'adb'){
        var n = Number(j && j.count) || files.length;
        setSuccess('已推送到「' + t.name + '」的下载目录（' + n + ' 个文件）');
      } else {
        setSuccess('已向「' + t.name + '」发起加密传输，请在手机上确认接收');
      }
      setTimeout(function(){ postWin('close'); }, 1700);
    }).catch(function(e){
      sending = false;
      setNote('发送失败：' + ((e && e.message) || '请重试'));
    });
  }

  document.addEventListener('click', function(ev){
    var t = ev.target;
    var closeEl = t.closest && t.closest('[data-close]');
    if (closeEl){ postWin('close'); return; }
    var tgtEl = t.closest && t.closest('[data-target]');
    if (tgtEl){
      if (sending || success) return;
      selKey = tgtEl.getAttribute('data-target'); render(); return;
    }
    if (t.closest && t.closest('#go')) sendNow();
  });
  var dragBar = $('#dragBar');
  dragBar.addEventListener('mousedown', function(ev){
    if (ev.button !== 0) return;
    if (ev.target.closest && ev.target.closest('button')) return;
    postWin('drag');
  });
  pollPending(); loadTargets(); render();
  setInterval(pollPending, 700);
  setInterval(loadTargets, 1800);
  requestAnimationFrame(function(){ document.body.classList.add('ready'); });
})();
</script>
</body>
</html>
`

// handleSharePopup 提供 Windows 迷你分享窗页面（与主界面同主题色）。
func (a *uiApp) handleSharePopup(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "GET only", http.StatusMethodNotAllowed)
		return
	}
	page := strings.ReplaceAll(sharePopupHTML, "{{ACCENT_CSS}}", buildPalette(loadConfig().Accent).cssVars())
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	if r.Method == http.MethodHead {
		return
	}
	_, _ = w.Write([]byte(page))
}
