// SPDX-License-Identifier: GPL-3.0-only
//
// pair_page.go: 手机/平板浏览器看到的「直连配对」页面（免装 App）。
// 连接后提供剪贴板双向同步与持久低功耗 WebSocket 常连；全部资源内联，离线可用。
package main

const pairPageHTML = `<!doctype html>
<html lang="zh-CN">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1,viewport-fit=cover">
<meta name="color-scheme" content="light">
<meta name="theme-color" content="#eef4ff">
<title>光埠快传 · 直连配对</title>
<link rel="icon" type="image/png" href="/assets/icon.png">
<style>
*{box-sizing:border-box;-webkit-tap-highlight-color:transparent}
html,body{margin:0;min-height:100%}
body{font-family:-apple-system,BlinkMacSystemFont,"SF Pro Text","PingFang SC","Microsoft YaHei",system-ui,sans-serif;
  color:#0c1a2e;background:#e9f1fc;min-height:100vh;padding:18px 14px 40px;position:relative;overflow-x:hidden}
#bg{position:fixed;inset:0;z-index:-2;background:radial-gradient(120% 90% at 50% 0%,#ffffff 0%,var(--tint1,#eaf2ff) 45%,var(--tint2,#dfeaff) 100%)}
.blob{position:fixed;z-index:-1;border-radius:50%;filter:blur(76px);pointer-events:none}
.b1{width:320px;height:320px;left:-110px;top:-100px;background:rgba(70,140,255,.32);opacity:.65}
.b2{width:300px;height:300px;right:-110px;top:100px;background:rgba(80,200,255,.26);opacity:.6}
.wrap{max-width:560px;margin:0 auto}
.top{display:flex;align-items:center;gap:12px;padding:2px 4px 14px}
.logo{width:50px;height:50px;border-radius:15px;flex:none;object-fit:contain;box-shadow:0 12px 24px -10px rgba(10,90,230,.5),0 0 0 1px rgba(255,255,255,.9)}
.top h1{margin:0;font-size:19px;font-weight:800;letter-spacing:.01em;color:#0a1b33}
.top p{margin:4px 0 0;font-size:12px;color:rgba(18,38,68,.68);display:flex;align-items:center;gap:6px;flex-wrap:wrap}
.dot{display:inline-block;width:7px;height:7px;border-radius:50%;background:#22c55e;box-shadow:0 0 0 3px rgba(34,197,94,.18);flex:none}
.dot.off{background:#f59e0b;box-shadow:0 0 0 3px rgba(245,158,11,.18)}
.dot.err{background:#ef4444;box-shadow:0 0 0 3px rgba(239,68,68,.18)}
.card{background:linear-gradient(135deg,rgba(255,255,255,.94),rgba(255,255,255,.74));
  border:1px solid rgba(255,255,255,.95);backdrop-filter:blur(24px) saturate(170%);-webkit-backdrop-filter:blur(24px) saturate(170%);
  box-shadow:0 22px 50px -24px rgba(30,64,128,.36),0 4px 14px rgba(30,64,128,.07),inset 0 1px 0 #fff;
  border-radius:22px;padding:18px 16px;margin-bottom:14px}
.hidden{display:none!important}
.kicker{display:inline-flex;align-items:center;gap:6px;height:25px;padding:0 10px;border-radius:999px;font-size:11px;font-weight:750;
  color:var(--acc-deep,#0a4fb5);background:rgba(var(--acc-rgb,10,118,255),.10);box-shadow:inset 0 0 0 1px rgba(var(--acc-rgb,10,118,255),.22)}
.lead{font-size:19px;font-weight:800;letter-spacing:-.01em;margin:12px 0 6px;color:#081a33}
.sub{margin:0 0 16px;font-size:12.5px;line-height:1.65;color:rgba(18,38,68,.68)}
.code-row{display:flex;justify-content:center;margin:8px 0 12px}
#codeInput{width:100%;max-width:280px;height:74px;border:0;outline:0;border-radius:20px;text-align:center;font-family:"SF Mono",ui-monospace,Menlo,Consolas,monospace;
  font-size:38px;font-weight:800;letter-spacing:.32em;padding-left:.32em;color:#081a33;background:rgba(255,255,255,.88);
  box-shadow:inset 0 0 0 1.5px rgba(var(--acc-rgb,10,118,255),.30),inset 0 2px 8px rgba(20,60,140,.08),0 8px 20px -14px rgba(20,70,160,.4);transition:.16s}
#codeInput:focus{box-shadow:inset 0 0 0 2px var(--acc,#0a76ff),0 0 0 4px rgba(var(--acc-rgb,10,118,255),.12)}
#codeInput::placeholder{color:rgba(30,60,110,.22);letter-spacing:.3em}
.btn{width:100%;border:0;border-radius:15px;height:48px;font-size:15px;font-weight:800;font-family:inherit;cursor:pointer;color:#fff;
  background:linear-gradient(140deg,var(--acc-hi,#3f9bff) 0%,var(--acc,#0a76ff) 45%,var(--acc-2,#0055d8) 100%);
  box-shadow:0 14px 26px -10px rgba(var(--acc-deep-rgb,8,64,170),.55),inset 0 1px 0 rgba(255,255,255,.45);transition:.15s}
.btn:active{transform:scale(.985)}
.btn:disabled{opacity:.55;cursor:default}
.btn.ghost{color:#20395f;background:rgba(255,255,255,.8);box-shadow:inset 0 0 0 1px rgba(120,160,220,.34),0 2px 6px -3px rgba(20,60,130,.2)}
.btn.small{height:38px;font-size:13px;border-radius:12px;width:auto;padding:0 15px}
.msg{min-height:18px;margin:9px 0 0;font-size:12.5px;text-align:center;line-height:1.5;color:rgba(18,38,68,.7)}
.msg.err{color:#c62828;font-weight:650}
.msg.ok{color:#0e7a3c;font-weight:650}
.steps{margin:16px 0 0;padding:12px 13px;border-radius:16px;background:rgba(255,255,255,.62);box-shadow:inset 0 0 0 1px rgba(130,165,225,.22);
  display:flex;flex-direction:column;gap:7px}
.steps div{display:flex;gap:8px;align-items:flex-start;font-size:12px;line-height:1.55;color:rgba(18,38,68,.72)}
.steps i{flex:none;width:18px;height:18px;border-radius:50%;display:grid;place-items:center;font-style:normal;font-size:10.5px;font-weight:800;
  color:var(--acc-deep,#0a4fb5);background:rgba(var(--acc-rgb,10,118,255),.12);margin-top:1px}
.conn-row{display:flex;align-items:center;gap:10px}
.conn-ic{width:42px;height:42px;border-radius:14px;display:grid;place-items:center;flex:none;color:#fff;
  background:linear-gradient(145deg,#34d17a,#0f9a55);box-shadow:0 10px 18px -8px rgba(15,150,80,.55)}
.conn-ic svg{width:21px;height:21px}
.conn-meta{min-width:0;flex:1}
.conn-meta b{display:block;font-size:14.5px;line-height:1.35;color:#08203d;white-space:normal;word-break:break-word}
.conn-meta span{display:block;margin-top:2px;font-size:11.5px;color:rgba(18,38,68,.62)}
.pill-row{display:flex;flex-wrap:wrap;gap:6px;margin-top:12px}
.pill{display:inline-flex;align-items:center;gap:5px;height:24px;padding:0 9px;border-radius:999px;font-size:11px;font-weight:700;
  color:#17355c;background:rgba(255,255,255,.78);box-shadow:inset 0 0 0 1px rgba(120,160,220,.3)}
.pill.g{color:#0b6b3a;background:rgba(34,197,94,.12);box-shadow:inset 0 0 0 1px rgba(34,197,94,.32)}
.sec-head{display:flex;align-items:center;justify-content:space-between;gap:10px;margin:0 0 10px}
.sec-head h2{margin:0;font-size:15px;font-weight:800;color:#081c38;display:flex;align-items:center;gap:7px}
.sec-head em{font-style:normal;font-size:10.5px;font-weight:750;padding:2px 8px;border-radius:999px;color:var(--acc-deep,#0a4fb5);background:rgba(var(--acc-rgb,10,118,255),.10)}
.mini{font-size:11.5px;color:rgba(18,38,68,.58);background:none;border:0;font-family:inherit;cursor:pointer;padding:5px 2px}
.mini.danger{color:#c0352b}
.latest{border-radius:16px;padding:12px;background:rgba(255,255,255,.82);box-shadow:inset 0 0 0 1px rgba(130,165,225,.24),0 4px 10px -8px rgba(20,60,140,.2)}
.latest-top{display:flex;align-items:center;justify-content:space-between;gap:8px;margin-bottom:6px}
.src{font-size:11px;font-weight:750;color:rgba(18,38,68,.62)}
.latest-text{font-size:13.5px;line-height:1.55;white-space:pre-wrap;word-break:break-word;max-height:110px;overflow:auto;color:#0b1b33}
.latest-empty{font-size:12.5px;color:rgba(18,38,68,.5);text-align:center;padding:10px 0}
.send-box{margin-top:12px}
textarea{width:100%;min-height:76px;resize:vertical;border:0;outline:0;border-radius:15px;padding:11px 12px;font-family:inherit;font-size:13.5px;line-height:1.55;
  color:#0b1b33;background:rgba(255,255,255,.86);box-shadow:inset 0 0 0 1px rgba(130,165,225,.3);display:block}
textarea:focus{box-shadow:inset 0 0 0 1.5px var(--acc,#0a76ff)}
.send-acts{display:flex;gap:8px;margin-top:8px}
.send-acts .btn{flex:1}
.sync-msg{min-height:17px;margin:7px 0 0;font-size:12px;color:rgba(18,38,68,.68)}
.sync-msg.ok{color:#0e7a3c;font-weight:650}.sync-msg.err{color:#c62828;font-weight:650}
.hist{display:flex;flex-direction:column;gap:8px;margin-top:6px}
.hitem{display:flex;align-items:flex-start;gap:9px;padding:9px 10px;border-radius:14px;background:rgba(255,255,255,.76);
  box-shadow:inset 0 0 0 1px rgba(130,165,225,.2)}
.hitem .hic{flex:none;width:28px;height:28px;border-radius:9px;display:grid;place-items:center;font-size:10px;font-weight:800;color:#fff}
.hitem .hic.pc{background:linear-gradient(145deg,#3d8bff,#1a5fe0)}
.hitem .hic.phone{background:linear-gradient(145deg,#25c17a,#0c8e55)}
.hitem .hic.ui{background:linear-gradient(145deg,#9b6bff,#5b44dd)}
.hitem .hm{min-width:0;flex:1}
.hitem .hm b{display:block;font-size:11px;font-weight:750;color:rgba(18,38,68,.68);margin-bottom:2px}
.hitem .hm p{margin:0;font-size:12.5px;line-height:1.5;color:#10233f;white-space:pre-wrap;word-break:break-word;max-height:58px;overflow:hidden}
.hitem .hcp{flex:none;align-self:center;border:0;border-radius:10px;padding:7px 10px;font-size:11.5px;font-weight:750;color:var(--acc-deep,#0a4fb5);
  background:rgba(var(--acc-rgb,10,118,255),.10);box-shadow:inset 0 0 0 1px rgba(var(--acc-rgb,10,118,255),.2);font-family:inherit;cursor:pointer}
.hist-empty{font-size:12px;color:rgba(18,38,68,.48);text-align:center;padding:12px 0 4px}
.foot{margin:14px 6px 0;font-size:11px;line-height:1.75;color:rgba(18,38,68,.55);text-align:center}
.reconnect{display:inline-flex;align-items:center;gap:6px;font-size:11.5px;font-weight:700;color:#9a5b00;background:rgba(245,158,11,.12);
  box-shadow:inset 0 0 0 1px rgba(245,158,11,.28);border-radius:999px;padding:4px 10px;margin-top:8px}
.toast{position:fixed;left:50%;bottom:22px;transform:translate(-50%,20px);opacity:0;pointer-events:none;transition:.22s;z-index:20;
  padding:10px 16px;border-radius:999px;background:rgba(12,26,46,.86);color:#fff;font-size:12.5px;font-weight:650;backdrop-filter:blur(14px);max-width:86vw;text-align:center}
.toast.on{opacity:1;transform:translate(-50%,0)}
@media (max-width:380px){.top h1{font-size:17px}.logo{width:45px;height:45px}#codeInput{font-size:33px;height:68px}}
</style>
<style id="accentVars">{{ACCENT_CSS}}</style>
</head>
<body data-code="{{CODE}}" data-pc="{{PC_NAME}}">
<div id="bg"></div><div class="blob b1"></div><div class="blob b2"></div>
<div class="wrap">
  <div class="top">
    <img class="logo" src="/assets/icon.png" alt="光埠快传">
    <div>
      <h1>光埠快传 · 直连配对</h1>
      <p><span class="dot" id="topDot"></span><span id="topSub">电脑：{{PC_NAME}} · 临时热点直连</span></p>
    </div>
  </div>

  <!-- 配对码入口 -->
  <section class="card" id="claimView">
    <span class="kicker">一次性配对码 · 5 分钟有效</span>
    <div class="lead">输入电脑上的 4 位配对码</div>
    <p class="sub">连接后手机与电脑保持低功耗常连，剪贴板双向同步；关闭热点或退出电脑软件即自动断开。</p>
    <div class="code-row">
      <input id="codeInput" inputmode="numeric" pattern="[0-9]*" maxlength="4" autocomplete="one-time-code" placeholder="••••" aria-label="4 位配对码">
    </div>
    <button class="btn" id="claimBtn" type="button">连接电脑</button>
    <p class="msg" id="claimMsg"></p>
    <div class="steps">
      <div><i>1</i><span>手机先连接电脑临时热点（名称以 <b>Lumferry-</b> 开头，密码见电脑端）</span></div>
      <div><i>2</i><span>输入电脑「剪贴板同步」页上的 4 位配对码；扫配对二维码时会自动带入</span></div>
      <div><i>3</i><span>连接成功后保持本页打开即可同步剪贴板；对端锁屏/切后台后回到本页会自动重连</span></div>
    </div>
  </section>

  <!-- 已配对主界面 -->
  <section id="mainView" class="hidden">
    <div class="card">
      <div class="conn-row">
        <span class="conn-ic"><svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.2" stroke-linecap="round" stroke-linejoin="round"><path d="M12 3l7 3v6c0 4.2-2.9 7.6-7 9-4.1-1.4-7-4.8-7-9V6z"/><path d="M9 12l2.2 2.2L15 10.5"/></svg></span>
        <div class="conn-meta">
          <b id="connTitle">已与 {{PC_NAME}} 建立持久连接</b>
          <span id="connSub">正在连接…</span>
        </div>
      </div>
      <div class="pill-row">
        <span class="pill g" id="livePill"><span class="dot"></span>低功耗常连</span>
        <span class="pill">心跳 45 秒</span>
        <span class="pill">仅变化时传输</span>
        <span class="pill" id="sessPill">本机：—</span>
      </div>
      <div id="reconnectWrap" class="hidden"><span class="reconnect"><span class="dot off"></span><span id="reconnectText">连接中断，正在重连…</span></span></div>
      <div style="display:flex;gap:8px;margin-top:12px">
        <button class="btn ghost small" id="retryBtn" type="button">立即重连</button>
        <button class="btn ghost small" id="disconnectBtn" type="button">断开并重新配对</button>
      </div>
    </div>

    <div class="card">
      <div class="sec-head">
        <h2>剪贴板同步 <em>实时</em></h2>
        <button class="mini" id="refreshClipBtn" type="button">复制最新</button>
      </div>
      <div class="latest">
        <div class="latest-top"><span class="src" id="latestMeta">电脑剪贴板</span><button class="mini" id="copyLatestBtn" type="button">复制</button></div>
        <div class="latest-text" id="latestText"><div class="latest-empty">还没有剪贴板内容。在电脑上复制一段文字，或把文字发到电脑试试。</div></div>
      </div>
      <div class="send-box">
        <textarea id="sendText" placeholder="粘贴或输入要发到电脑的文字…（浏览器不允许一键读取时，可长按输入框粘贴）"></textarea>
        <div class="send-acts">
          <button class="btn ghost small" id="readClipBtn" type="button">读取手机剪贴板</button>
          <button class="btn small" id="sendClipBtn" type="button">发送到电脑</button>
        </div>
        <p class="sync-msg" id="sendMsg"></p>
      </div>
    </div>

    <div class="card">
      <div class="sec-head">
        <h2>同步历史</h2>
        <button class="mini danger" id="clearHistBtn" type="button">仅清空本页显示</button>
      </div>
      <div class="hist" id="hist"><div class="hist-empty">暂无记录</div></div>
    </div>
  </section>

  <p class="foot">剪贴板内容只在本机与已配对设备之间经局域网直连传输，不上传云端；电脑端关闭配对或退出软件后立即失效。</p>
</div>
<div class="toast" id="toast"></div>
<script>
(function(){
  'use strict';
  var $ = function(id){ return document.getElementById(id); };
  var PC_NAME = document.body.getAttribute('data-pc') || '电脑';
  var PREFILL = (document.body.getAttribute('data-code') || '').replace(/\D/g, '').slice(0, 4);
  var TOKEN_KEY = 'lumferry_pair_token_v1';
  var HEARTBEAT = 45000;
  var WS = null, retry = 0, retryTimer = 0, hbTimer = 0, aliveTimer = 0, lastServerAt = 0;
  var state = { token: '', pcName: '', sessionName: '', clip: { entries: [] }, closedByUser: false, sending: false, histOpen: true };
  function esc(s){ return String(s == null ? '' : s).replace(/[&<>"']/g, function(c){ return ({'&':'&amp;','<':'&lt;','>':'&gt;','"':'&quot;',"'":'&#39;'})[c]; }); }
  function toast(msg){
    var t = $('toast'); t.textContent = msg; t.classList.add('on');
    clearTimeout(toast._t); toast._t = setTimeout(function(){ t.classList.remove('on'); }, 2200);
  }
  function timeStr(ts){
    var d = new Date(Number(ts) || Date.now());
    var p = function(n){ return String(n).padStart(2, '0'); };
    return p(d.getHours()) + ':' + p(d.getMinutes()) + ':' + p(d.getSeconds());
  }
  function sourceLabel(e){
    if (e.source === 'phone') return '来自 ' + (e.device || '手机');
    if (e.source === 'ui') return '电脑界面发送';
    return '电脑剪贴板';
  }
  function sourceShort(src){ return src === 'phone' ? '手机' : (src === 'ui' ? '发送' : '电脑'); }
  function copyText(text, okMsg){
    if (navigator.clipboard && navigator.clipboard.writeText){
      navigator.clipboard.writeText(text).then(function(){ toast(okMsg || '已复制'); }, function(){ fallbackCopy(text); });
    } else fallbackCopy(text);
  }
  function fallbackCopy(text){
    try {
      var ta = document.createElement('textarea');
      ta.value = text; ta.style.position = 'fixed'; ta.style.left = '-9999px';
      document.body.appendChild(ta); ta.focus(); ta.select();
      var ok = document.execCommand('copy');
      ta.remove();
      toast(ok ? '已复制' : '复制失败，请长按文字手动复制');
    } catch (e){ toast('复制失败，请长按文字手动复制'); }
  }
  function setTop(ok, text){
    var d = $('topDot');
    d.className = 'dot' + (ok === true ? '' : ok === false ? ' err' : ' off');
    if (text) $('topSub').textContent = text;
  }
  function showClaim(msg, isErr){
    $('mainView').classList.add('hidden');
    $('claimView').classList.remove('hidden');
    $('claimMsg').textContent = msg || '';
    $('claimMsg').className = 'msg' + (isErr ? ' err' : '');
    setTop(null, '电脑：' + (state.pcName || PC_NAME) + ' · 等待配对');
  }
  function showMain(){
    $('claimView').classList.add('hidden');
    $('mainView').classList.remove('hidden');
    $('connTitle').textContent = '已与 ' + (state.pcName || PC_NAME) + ' 建立持久连接';
    $('sessPill').textContent = '本机：' + (state.sessionName || '浏览器');
  }
  function renderClip(){
    var list = (state.clip && Array.isArray(state.clip.entries)) ? state.clip.entries : [];
    var latest = list[0];
    if (latest){
      $('latestMeta').textContent = sourceLabel(latest) + ' · ' + timeStr(latest.at);
      var box = $('latestText');
      box.textContent = latest.text;
    } else {
      $('latestMeta').textContent = '电脑剪贴板';
      $('latestText').innerHTML = '<div class="latest-empty">还没有剪贴板内容。在电脑上复制一段文字，或把文字发到电脑试试。</div>';
    }
    var hist = $('hist');
    if (!list.length){ hist.innerHTML = '<div class="hist-empty">暂无记录</div>'; return; }
    hist.innerHTML = list.slice(0, 30).map(function(e){
      var src = e.source === 'phone' ? 'phone' : (e.source === 'ui' ? 'ui' : 'pc');
      return '<div class="hitem"><span class="hic ' + src + '">' + sourceShort(src) + '</span>' +
        '<div class="hm"><b>' + esc(sourceLabel(e)) + ' · ' + timeStr(e.at) + '</b><p>' + esc(e.text) + '</p></div>' +
        '<button class="hcp" type="button" data-copy-id="' + esc(e.id) + '">复制</button></div>';
    }).join('');
  }
  function upsertEntry(e){
    if (!e || !e.text) return;
    var list = (state.clip && Array.isArray(state.clip.entries)) ? state.clip.entries : [];
    list = list.filter(function(x){ return x.id !== e.id; });
    list.unshift(e);
    state.clip = { entries: list.slice(0, 40) };
    renderClip();
  }
  function copyEntryById(id){
    var list = (state.clip && state.clip.entries) || [];
    for (var i = 0; i < list.length; i++) if (String(list[i].id) === String(id)){ copyText(list[i].text); return; }
  }
  function setConn(on, sub){
    var pill = $('livePill');
    pill.className = 'pill' + (on ? ' g' : '');
    pill.innerHTML = '<span class="dot' + (on ? '' : ' off') + '"></span>' + (on ? '低功耗常连' : '等待重连');
    $('connSub').textContent = sub || (on ? '已连接 · 剪贴板实时同步' : '连接中断，正在自动重连…');
    $('reconnectWrap').classList.toggle('hidden', !!on);
    if (on){ $('reconnectWrap').classList.add('hidden'); setTop(true, '已连接：' + (state.pcName || PC_NAME) + ' · 直连常开'); }
    else { $('reconnectWrap').classList.remove('hidden'); setTop(null, '与电脑的连接暂时中断，正在重连…'); }
  }
  function stopTimers(){
    clearInterval(hbTimer); hbTimer = 0;
    clearInterval(aliveTimer); aliveTimer = 0;
    clearTimeout(retryTimer); retryTimer = 0;
  }
  function sendJSON(obj){
    if (WS && WS.readyState === 1){ try { WS.send(JSON.stringify(obj)); return true; } catch (e){} }
    return false;
  }
  function scheduleReconnect(){
    stopTimers();
    if (state.closedByUser) return;
    var delays = [1000, 2000, 5000, 10000, 20000, 30000];
    var wait = delays[Math.min(retry, delays.length - 1)];
    retry++;
    $('reconnectText').textContent = '连接中断，' + Math.round(wait / 1000) + ' 秒后自动重连…';
    retryTimer = setTimeout(function(){ openWS(state.token); }, wait);
  }
  function openWS(token){
    if (!token || state.closedByUser) return;
    if (WS && (WS.readyState === 0 || WS.readyState === 1)) return;
    stopTimers();
    setConn(false, '正在连接电脑…');
    var proto = location.protocol === 'https:' ? 'wss://' : 'ws://';
    var sock;
    try { sock = new WebSocket(proto + location.host + '/pair/ws?token=' + encodeURIComponent(token)); }
    catch (e){ scheduleReconnect(); return; }
    WS = sock;
    sock.onopen = function(){
      retry = 0; lastServerAt = Date.now();
      setConn(true);
      hbTimer = setInterval(function(){
        if (!sendJSON({ t: 'ping' })) return;
        // 页面切到后台时手机浏览器可能暂停定时器；恢复后若发现久无响应就主动重连。
        if (Date.now() - lastServerAt > 150000){ try { sock.close(); } catch (e){} }
      }, HEARTBEAT);
    };
    sock.onmessage = function(ev){
      lastServerAt = Date.now();
      var m = null;
      try { m = JSON.parse(ev.data); } catch (e){ return; }
      if (!m || !m.t) return;
      if (m.t === 'hello'){
        state.pcName = m.pcName || state.pcName;
        state.sessionName = m.session || state.sessionName;
        state.clip = m.clip || { entries: [] };
        showMain(); renderClip(); setConn(true);
      } else if (m.t === 'clip'){
        upsertEntry(m.entry);
        toast('已同步新的剪贴板内容');
      } else if (m.t === 'clip_ack'){
        state.sending = false;
        $('sendClipBtn').disabled = false; $('sendClipBtn').textContent = '发送到电脑';
        $('sendMsg').textContent = '已发送并写入电脑剪贴板 · ' + timeStr(m.entry && m.entry.at);
        $('sendMsg').className = 'sync-msg ok';
        $('sendText').value = '';
        upsertEntry(m.entry);
      } else if (m.t === 'error'){
        state.sending = false;
        $('sendClipBtn').disabled = false; $('sendClipBtn').textContent = '发送到电脑';
        $('sendMsg').textContent = m.error || '发送失败，请重试';
        $('sendMsg').className = 'sync-msg err';
      }
    };
    sock.onclose = function(){
      if (WS !== sock) return;
      WS = null;
      if (state.closedByUser) return;
      setConn(false);
      // 连续多次握手失败，说明电脑端重启或重新生成过配对码，旧令牌已失效：回到配对码入口。
      if (retry >= 3 && state.token){
        state.token = '';
        try { localStorage.removeItem(TOKEN_KEY); } catch (e){}
        stopTimers();
        showClaim('配对已失效，请输入电脑上新的 4 位配对码', true);
        return;
      }
      scheduleReconnect();
    };
    sock.onerror = function(){ try { sock.close(); } catch (e){} };
  }
  function claim(){
    var code = ($('codeInput').value || '').replace(/\D/g, '').slice(0, 4);
    if (code.length !== 4){ $('claimMsg').textContent = '请输入 4 位数字配对码'; $('claimMsg').className = 'msg err'; return; }
    var btn = $('claimBtn'); btn.disabled = true; btn.textContent = '正在连接…';
    $('claimMsg').textContent = ''; $('claimMsg').className = 'msg';
    fetch('/pair/api/claim', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ code: code }) })
      .then(function(r){ return r.json(); })
      .then(function(j){
        btn.disabled = false; btn.textContent = '连接电脑';
        if (!j || !j.ok){ throw new Error((j && j.error) || '配对失败'); }
        state.token = j.token; state.pcName = j.pcName || state.pcName; state.sessionName = (j.session && j.session.name) || '浏览器';
        state.clip = j.clip || { entries: [] };
        try { localStorage.setItem(TOKEN_KEY, j.token); } catch (e){}
        state.closedByUser = false; retry = 0;
        showMain(); renderClip(); openWS(j.token);
      })
      .catch(function(e){
        btn.disabled = false; btn.textContent = '连接电脑';
        $('claimMsg').textContent = e.message || '配对失败，请重试';
        $('claimMsg').className = 'msg err';
      });
  }
  function disconnect(){
    state.closedByUser = true;
    stopTimers();
    if (WS){ sendJSON({ t: 'bye' }); try { WS.close(); } catch (e){} WS = null; }
    state.token = ''; try { localStorage.removeItem(TOKEN_KEY); } catch (e){}
    $('codeInput').value = ''; $('sendMsg').textContent = ''; $('sendText').value = '';
    showClaim('已断开，请重新输入电脑上的 4 位配对码', false);
  }
  function sendClip(){
    if (state.sending) return;
    var text = ($('sendText').value || '').trim();
    if (!text){ $('sendMsg').textContent = '请先输入或粘贴要发送的文字'; $('sendMsg').className = 'sync-msg err'; return; }
    if (!sendJSON({ t: 'clip', text: text })){ $('sendMsg').textContent = '尚未连接电脑，请稍候重连后再发送'; $('sendMsg').className = 'sync-msg err'; return; }
    state.sending = true;
    var btn = $('sendClipBtn'); btn.disabled = true; btn.textContent = '发送中…';
    $('sendMsg').textContent = ''; $('sendMsg').className = 'sync-msg';
    setTimeout(function(){
      if (!state.sending) return;
      state.sending = false; btn.disabled = false; btn.textContent = '发送到电脑';
      $('sendMsg').textContent = '电脑未在预期时间内确认，请检查连接后重试'; $('sendMsg').className = 'sync-msg err';
    }, 7000);
  }
  $('codeInput').addEventListener('input', function(){
    var v = this.value.replace(/\D/g, '').slice(0, 4);
    this.value = v;
    if (v.length === 4) claim();
  });
  $('claimBtn').addEventListener('click', claim);
  $('disconnectBtn').addEventListener('click', disconnect);
  $('retryBtn').addEventListener('click', function(){ retry = 0; if (state.token) openWS(state.token); });
  $('sendClipBtn').addEventListener('click', sendClip);
  $('readClipBtn').addEventListener('click', function(){
    if (navigator.clipboard && navigator.clipboard.readText){
      navigator.clipboard.readText().then(function(t){
        if (t){ $('sendText').value = t; toast('已读取手机剪贴板，点「发送到电脑」即可'); }
        else toast('手机剪贴板为空');
      }, function(){ toast('浏览器不允许读取剪贴板，请长按输入框粘贴'); $('sendText').focus(); });
    } else { toast('浏览器不允许读取剪贴板，请长按输入框粘贴'); $('sendText').focus(); }
  });
  $('copyLatestBtn').addEventListener('click', function(){
    var list = (state.clip && state.clip.entries) || [];
    if (list[0]) copyText(list[0].text); else toast('暂无可复制的内容');
  });
  $('refreshClipBtn').addEventListener('click', function(){
    var list = (state.clip && state.clip.entries) || [];
    if (list[0]) copyText(list[0].text); else toast('暂无可复制的内容');
  });
  $('clearHistBtn').addEventListener('click', function(){
    state.clip = { entries: (state.clip.entries || []).slice(0, 1) };
    renderClip(); toast('已清空本页历史显示（不影响电脑端）');
  });
  $('hist').addEventListener('click', function(e){
    var b = e.target.closest('[data-copy-id]');
    if (b) copyEntryById(b.getAttribute('data-copy-id'));
  });
  document.addEventListener('visibilitychange', function(){
    if (document.visibilityState === 'visible' && state.token && !state.closedByUser){
      if (!WS || WS.readyState > 1){ retry = 0; openWS(state.token); }
      else sendJSON({ t: 'ping' });
    }
  });
  window.addEventListener('online', function(){
    if (state.token && !state.closedByUser && (!WS || WS.readyState > 1)){ retry = 0; openWS(state.token); }
  });

  // 初始化：若 URL 带 4 位配对码（扫电脑上的配对二维码），自动连接；否则恢复上次会话。
  $('codeInput').value = PREFILL;
  if (PREFILL.length === 4){
    setTimeout(claim, 180);
  } else {
    var saved = '';
    try { saved = localStorage.getItem(TOKEN_KEY) || ''; } catch (e){}
    if (saved){ state.token = saved; showMain(); renderClip(); openWS(saved); }
    else showClaim('', false);
  }
})();
</script>
</body>
</html>`
