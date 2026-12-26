// SPDX-License-Identifier: GPL-3.0-only

package main

import (
	"net/http"
	"strings"
)

// askPopupHTML 是全局置顶提醒弹窗的独立轻量页面，只负责展示当前传输请求
// 并回传接收/拒绝，主题色由服务端按当前外观设置注入，与主界面保持一致。
const askPopupHTML = `<!doctype html>
<html lang="zh-CN">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<meta name="color-scheme" content="light">
<title>光埠快传 · 收到传输请求</title>
<link rel="icon" type="image/png" href="/assets/icon.png?v=2">
<style id="accentVars">{{ACCENT_CSS}}</style>
<style>
*{box-sizing:border-box;margin:0;padding:0}
html,body{width:100%;height:100%;overflow:hidden;background:#eef5ff}
body{font-family:-apple-system,"SF Pro Display","SF Pro Text","PingFang SC","HarmonyOS Sans SC","Microsoft YaHei UI","Segoe UI",system-ui,sans-serif;
  color:#071a38;user-select:none;-webkit-user-select:none;-webkit-font-smoothing:antialiased;text-rendering:optimizeLegibility;letter-spacing:.01em}
button{font-family:inherit}
.stage{position:relative;width:100%;height:100%;display:flex;flex-direction:column;padding:24px 30px 16px;overflow:hidden;border-radius:28px;
  background:
    radial-gradient(96% 72% at 10% 0%,rgba(var(--acc-rgb),.20),transparent 60%),
    radial-gradient(74% 62% at 100% 8%,rgba(var(--acc-2-rgb),.16),transparent 62%),
    radial-gradient(82% 64% at 52% 112%,rgba(var(--acc-hi-rgb),.18),transparent 64%),
    linear-gradient(155deg,#fcfdff 0%,#eef6ff 46%,#f4f0ff 100%);
  box-shadow:inset 0 0 0 1px rgba(255,255,255,.96),inset 0 2px 22px rgba(255,255,255,.92);
  opacity:0;transform:scale(.94) translateY(12px);
  transition:opacity .26s ease,transform .44s cubic-bezier(.22,1.32,.36,1);
}
body.ready .stage{opacity:1;transform:none}
.aurora{position:absolute;border-radius:50%;filter:blur(44px);pointer-events:none;opacity:.55}
.a1{width:230px;height:230px;left:-86px;top:-96px;background:rgba(var(--acc-rgb),.36)}
.a2{width:210px;height:210px;right:-84px;top:86px;background:rgba(var(--acc-2-rgb),.28)}
.a3{width:220px;height:170px;left:30%;bottom:-100px;background:rgba(var(--acc-hi-rgb),.24)}
.bar{position:relative;z-index:2;display:flex;align-items:center;justify-content:space-between;flex:none}
.brand{display:flex;align-items:center;gap:9px;min-width:0}
.brand img{width:26px;height:26px;border-radius:8px;display:block;flex:none;filter:drop-shadow(0 4px 9px rgba(var(--acc-deep-rgb),.35))}
.brand b{font-size:13px;font-weight:800;letter-spacing:.06em;color:#071a38;white-space:nowrap}
.brand span{font-size:11.5px;font-weight:650;color:#6d85a9;white-space:nowrap}
.pin{display:inline-flex;align-items:center;gap:4px;height:24px;padding:0 9px;border-radius:999px;flex:none;
  font-size:10.5px;font-weight:750;color:var(--acc-deep);background:rgba(var(--acc-rgb),.10);
  box-shadow:inset 0 0 0 1px rgba(var(--acc-rgb),.22)}
.pin svg{width:11px;height:11px}
.body{position:relative;z-index:2;flex:1;display:flex;flex-direction:column;align-items:center;justify-content:center;text-align:center;min-height:0}
.hero{position:relative;width:104px;height:104px;margin-bottom:24px;display:grid;place-items:center}
.ring{position:absolute;inset:0;border-radius:50%;border:1.5px solid rgba(var(--acc-rgb),.46);animation:ripple 2.2s ease-out infinite;pointer-events:none}
.ring.r2{animation-delay:.75s}
.avatar{position:relative;width:94px;height:94px;border-radius:50%;display:grid;place-items:center;color:#fff;
  background:
    radial-gradient(122% 122% at 30% 18%,rgba(255,255,255,.62),rgba(255,255,255,.12) 30%,rgba(255,255,255,0) 48%),
    linear-gradient(150deg,var(--acc-hi),var(--acc-strong) 48%,var(--acc-2));
  box-shadow:0 24px 44px -14px rgba(var(--acc-deep-rgb),.66),inset 0 2px 3px rgba(255,255,255,.55),0 0 0 1px rgba(255,255,255,.92),0 0 46px -6px rgba(var(--acc-rgb),.5)}
.avatar svg{width:42px;height:42px}
h1{font-size:23px;font-weight:800;letter-spacing:.05em;color:#07182f;line-height:1.25}
.from{margin-top:11px;font-size:14px;font-weight:550;color:#516b91;max-width:350px;white-space:nowrap;overflow:hidden;text-overflow:ellipsis}
.from b{font-weight:750;color:var(--acc-deep)}
.meta{margin-top:15px;display:inline-flex;align-items:center;gap:8px;height:36px;padding:0 17px;border-radius:999px;
  font-size:12.5px;color:#38557f;background:rgba(255,255,255,.74);
  box-shadow:inset 0 0 0 1px rgba(96,140,210,.2),inset 0 1px 0 #fff,0 8px 18px -14px rgba(20,60,140,.4)}
.meta i{font-style:normal;color:#9db0cc}
.meta b{font-weight:800;color:#0d2c57;font-variant-numeric:tabular-nums}
.actions{margin-top:26px;width:100%;display:flex;gap:12px}
.btn{flex:1;height:50px;border:0;border-radius:999px;font-size:14.5px;font-weight:750;letter-spacing:.04em;cursor:pointer;
  transition:transform .16s ease,box-shadow .22s ease,filter .2s ease,background .2s ease}
.btn:focus-visible{outline:2px solid rgba(var(--acc-rgb),.65);outline-offset:3px}
.btn.ghost{color:#17355e;background:rgba(255,255,255,.86);
  box-shadow:inset 0 0 0 1px rgba(96,140,210,.34),inset 0 1px 0 #fff,0 6px 16px -8px rgba(30,70,150,.26)}
.btn.ghost:hover{background:#fff;color:var(--acc-deep);transform:translateY(-1px)}
.btn.primary{color:#fff;background:linear-gradient(140deg,var(--acc-hi) 0%,var(--acc) 42%,var(--acc-2) 100%);
  box-shadow:0 16px 28px -10px rgba(var(--acc-deep-rgb),.68),inset 0 1px 0 rgba(255,255,255,.55),inset 0 -8px 14px rgba(0,20,110,.28)}
.btn.primary:hover{filter:brightness(1.06);transform:translateY(-1px)}
.btn:active{transform:scale(.97)}
.btn:disabled{opacity:.62;cursor:default;transform:none;filter:saturate(.6)}
.hint{margin-top:17px;display:flex;align-items:center;justify-content:center;gap:5px;font-size:11.5px;color:#6f88ad}
.hint svg{width:12px;height:12px;flex:none;opacity:.8}
.foot{position:relative;z-index:2;flex:none;display:flex;align-items:center;justify-content:center;gap:7px;padding-top:13px;
  border-top:1px solid rgba(108,148,208,.14);font-size:10.5px;color:#7b92b4;letter-spacing:.02em;white-space:nowrap}
.foot .dot{width:6px;height:6px;border-radius:50%;background:var(--acc);box-shadow:0 0 0 4px rgba(var(--acc-rgb),.14);flex:none}
@keyframes ripple{0%{transform:scale(.84);opacity:.9}100%{transform:scale(1.56);opacity:0}}
@media (prefers-reduced-motion:reduce){.ring{animation:none;opacity:.4}.stage{transition:none}}
</style>
</head>
<body>
<div class="stage" id="stage">
  <div class="aurora a1"></div><div class="aurora a2"></div><div class="aurora a3"></div>
  <header class="bar">
    <div class="brand">
      <img src="/assets/icon.png?v=2" alt="">
      <b>光埠快传</b><span>· 桌面提醒</span>
    </div>
    <span class="pin" title="此提醒在所有窗口上方显示">
      <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M12 17v5"/><path d="M9 10.8V5.5a1 1 0 0 1 1-1h4a1 1 0 0 1 1 1v5.3l2.4 2.7a1 1 0 0 1-.75 1.65H7.35a1 1 0 0 1-.75-1.65z"/></svg>
      置顶
    </span>
  </header>
  <main class="body">
    <div class="hero">
      <div class="ring"></div><div class="ring r2"></div>
      <div class="avatar">
        <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round"><rect x="6.5" y="2.5" width="11" height="19" rx="3"/><path d="M10.5 18.5h3"/></svg>
      </div>
    </div>
    <h1>收到传输请求</h1>
    <p class="from">来自 <b id="fromName">—</b></p>
    <div class="meta"><span><b id="askCount">—</b> 个文件</span><i>·</i><span>共 <b id="askSize">—</b></span></div>
    <div class="actions">
      <button class="btn ghost" id="askDecline" type="button">拒绝</button>
      <button class="btn primary" id="askAccept" type="button">接收</button>
    </div>
    <p class="hint">
      <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round"><path d="M3.5 7.5A2 2 0 0 1 5.5 5.5h4l2 2h7a2 2 0 0 1 2 2v8a2 2 0 0 1-2 2h-13a2 2 0 0 1-2-2z"/></svg>
      确认后保存到本机「光埠快传」文件夹
    </p>
  </main>
  <footer class="foot"><span class="dot"></span>等待你的确认 · 此提醒在所有窗口上方显示</footer>
</div>
<script>
(function(){
  'use strict';
  var $ = function(s){ return document.querySelector(s); };
  var ask = null, closing = false, busy = false, closeTimer = 0, retried = 0;

  function postWin(action){
    try {
      if (window.chrome && window.chrome.webview) {
        window.chrome.webview.postMessage(JSON.stringify({ type: 'askwin', action: action }));
      }
    } catch (e) {}
  }
  function closeWin(){
    if (closing) return;
    closing = true;
    postWin('close');
    setTimeout(function(){ try { window.close(); } catch (e) {} }, 420);
  }
  function scheduleClose(ms){
    if (closeTimer) clearTimeout(closeTimer);
    closeTimer = setTimeout(function(){
      closeTimer = 0;
      if (!ask) closeWin();
    }, ms);
  }
  function fmtBytes(n){
    n = Number(n) || 0;
    if (n < 1024) return n + ' B';
    var u = ['KB','MB','GB','TB'], i = -1;
    do { n /= 1024; i++; } while (n >= 1024 && i < u.length - 1);
    return (n >= 100 ? n.toFixed(0) : n >= 10 ? n.toFixed(1) : n.toFixed(2)) + ' ' + u[i];
  }
  function render(a){
    if (!a || !a.id){
      ask = null;
      scheduleClose(650);
      return;
    }
    if (closeTimer){ clearTimeout(closeTimer); closeTimer = 0; }
    var isNew = !ask || ask.id !== a.id;
    ask = a;
    $('#fromName').textContent = a.peerName || a.peer || '未知设备';
    $('#askCount').textContent = String(a.count || 0);
    $('#askSize').textContent = fmtBytes(a.total || 0);
    if (isNew && !closing){
      // 连续收到新请求时复用同一个提醒窗口，并恢复按钮可用。
      busy = false;
      [$('#askDecline'), $('#askAccept')].forEach(function(b){ b.disabled = false; });
      document.body.classList.remove('ready');
      void document.body.offsetWidth;
      document.body.classList.add('ready');
      postWin('attention');
    }
  }
  async function answer(accept){
    if (!ask || busy || closing) return;
    busy = true;
    var id = ask.id;
    var btns = [$('#askDecline'), $('#askAccept')];
    btns.forEach(function(b){ b.disabled = true; });
    try {
      var r = await fetch('/api/receive/answer', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ id: id, accept: !!accept })
      });
      var j = {};
      try { j = await r.json(); } catch (e) {}
      if (r.ok && j && j.error && !accept && j.error.indexOf('失效') < 0) {
        busy = false;
        btns.forEach(function(b){ b.disabled = false; });
        return;
      }
    } catch (e) {
      // 服务可能刚好退出；直接关闭，不阻塞用户
    }
    ask = null;
    busy = false;
    // 不立刻销毁窗口：留一小段时间吸收紧随其后的下一条请求，避免连传时开两个弹窗。
    scheduleClose(550);
  }

  $('#askAccept').addEventListener('click', function(){ answer(true); });
  $('#askDecline').addEventListener('click', function(){ answer(false); });
  document.addEventListener('keydown', function(e){
    if (e.key === 'Escape'){ e.preventDefault(); answer(false); }
  });
  // 拖动整个提醒卡片（按住按钮时除外）
  document.addEventListener('mousedown', function(e){
    if (e.button !== 0) return;
    if (e.target && e.target.closest && e.target.closest('button')) return;
    e.preventDefault();
    postWin('drag');
  });

  fetch('/api/state', { cache: 'no-store' })
    .then(function(r){ return r.json(); })
    .then(function(st){ render(st && st.ask ? st.ask : null); })
    .catch(function(){ scheduleClose(900); });

  var es = null;
  try { es = new EventSource('/api/events?surface=popup'); } catch (e) {}
  if (es){
    es.onopen = function(){ retried = 0; };
    es.onmessage = function(ev){
      try {
        var m = JSON.parse(ev.data);
        if (m.type === 'ask') render(m.data || null);
      } catch (e) {}
    };
    es.onerror = function(){
      retried++;
      if (retried >= 3) closeWin();
    };
  }
})();
</script>
</body>
</html>
`

// handleAskPopup 提供全局置顶提醒弹窗页面（与主界面同主题色）。
func (a *uiApp) handleAskPopup(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "GET only", http.StatusMethodNotAllowed)
		return
	}
	page := strings.ReplaceAll(askPopupHTML, "{{ACCENT_CSS}}", buildPalette(loadConfig().Accent).cssVars())
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	if r.Method == http.MethodHead {
		return
	}
	_, _ = w.Write([]byte(page))
}
