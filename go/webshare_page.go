// SPDX-License-Identifier: GPL-3.0-only
//
// webshare_page.go: “网页互传”给手机 / 平板 / 苹果设备浏览器看的免安装页面。
// 单文件内联 CSS/JS + 内嵌 tweetnacl（{{NACL}}），不依赖任何外部资源（局域网离线也能用）。
// 页面配色与主界面“浅色液态玻璃”主题保持同步：白底 + 淡蓝渐变 + 深蓝主按钮。
// 传输全程端到端加密（LB-E2E v1）：X25519 密钥交换（链接令牌做握手认证）+ XSalsa20-Poly1305。
package main

import _ "embed"

//go:embed webshare_nacl.js
var webShareNACLJS string

const webSharePageHTML = `<!doctype html>
<html lang="zh-CN">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1,viewport-fit=cover">
<meta name="color-scheme" content="light">
<meta name="theme-color" content="#eef4ff">
<title>光埠快传 · 网页互传</title>
<link rel="icon" type="image/png" href="assets/icon.png">
<link rel="apple-touch-icon" href="assets/icon.png">
<style>
*{box-sizing:border-box;-webkit-tap-highlight-color:transparent}
html,body{margin:0;min-height:100%}
body{
  font-family:-apple-system,BlinkMacSystemFont,"SF Pro Text","PingFang SC","Microsoft YaHei",system-ui,sans-serif;
  color:#0c1a2e;background:#e8effa;position:relative;overflow-x:hidden;
  min-height:100vh;padding:20px 14px 44px;
}
#bg{position:fixed;inset:0;z-index:-2;background:radial-gradient(120% 90% at 50% 0%,#ffffff 0%,var(--tint1) 42%,var(--tint2) 100%)}
.blob{position:fixed;z-index:-1;border-radius:50%;filter:blur(78px);pointer-events:none}
.b1{width:340px;height:340px;left:-110px;top:-90px;background:radial-gradient(circle at 35% 35%,var(--b1c),transparent 65%);opacity:.62}
.b2{width:330px;height:330px;right:-120px;top:60px;background:radial-gradient(circle at 50% 40%,var(--b2c),transparent 65%);opacity:.55}
.b3{width:320px;height:320px;left:20%;bottom:-140px;background:radial-gradient(circle at 50% 50%,var(--b3c),transparent 62%);opacity:.5}
.wrap{max-width:580px;margin:0 auto;position:relative}
.top{display:flex;align-items:center;gap:13px;padding:4px 4px 14px}
.logo{width:54px;height:54px;border-radius:16px;flex:none;display:block;object-fit:contain;
  box-shadow:0 14px 26px -10px rgba(10,90,230,.5),0 0 0 1px rgba(255,255,255,.9)}
.top h1{margin:0;font-size:21px;letter-spacing:.01em;font-weight:800;
  background:linear-gradient(100deg,#071a33 8%,var(--acc-deep) 56%,var(--acc-2) 100%);-webkit-background-clip:text;background-clip:text;color:transparent}
.top p{margin:4px 0 0;font-size:12.5px;color:rgba(18,38,68,.72);display:flex;align-items:center;flex-wrap:wrap;gap:6px}
.live{display:inline-block;width:7px;height:7px;border-radius:50%;background:#22c55e;margin-right:1px;box-shadow:0 0 0 3px rgba(34,197,94,.2)}
.pills{display:flex;flex-wrap:wrap;gap:7px;padding:0 4px 14px}
.pill{display:inline-flex;align-items:center;gap:5px;height:26px;padding:0 11px;border-radius:999px;font-size:11.5px;font-weight:700;letter-spacing:.02em;
  color:#12294a;background:rgba(255,255,255,.8);box-shadow:inset 0 0 0 1px rgba(120,160,220,.3),inset 0 1px 0 #fff,0 2px 8px -4px rgba(30,70,150,.18)}
.pill svg{width:12px;height:12px;flex:none}
.pill.enc{color:#0b6b3a;background:rgba(34,197,94,.13);box-shadow:inset 0 0 0 1px rgba(34,197,94,.36),inset 0 1px 0 rgba(255,255,255,.7)}
.pill.enc.wait{color:var(--acc-deep);background:rgba(var(--acc-rgb),.12);box-shadow:inset 0 0 0 1px rgba(var(--acc-rgb),.32)}
.pill.enc.err{color:#b42318;background:rgba(224,53,43,.12);box-shadow:inset 0 0 0 1px rgba(224,53,43,.36)}
.card{position:relative;background:linear-gradient(135deg,rgba(255,255,255,.93) 0%,rgba(255,255,255,.76) 34%,rgba(255,255,255,.66) 66%,rgba(255,255,255,.88) 100%);
  border:1px solid rgba(255,255,255,.95);backdrop-filter:blur(26px) saturate(180%);-webkit-backdrop-filter:blur(26px) saturate(180%);
  box-shadow:0 24px 54px -24px rgba(30,64,128,.38),0 4px 14px rgba(30,64,128,.08),inset 0 1px 0 rgba(255,255,255,.98);
  border-radius:24px;padding:17px 16px 16px;margin:0 0 14px}
.card h2{margin:0 0 5px;font-size:15.5px;font-weight:800;display:flex;align-items:center;gap:8px;color:#0b1b33}
.card h2 em{font-style:normal;font-size:10.5px;font-weight:700;color:var(--acc-deep);background:rgba(var(--acc-rgb),.11);box-shadow:inset 0 0 0 1px rgba(var(--acc-rgb),.24);border-radius:999px;padding:2px 8px}
.desc{margin:0 0 12px;font-size:12.5px;line-height:1.65;color:rgba(18,38,68,.72)}
.desc b{color:#0b1b33}
.seal{display:flex;align-items:flex-start;gap:10px;margin:0 0 14px;padding:12px 13px;border-radius:18px;
  background:linear-gradient(135deg,rgba(34,197,94,.13),rgba(var(--acc-rgb),.08));box-shadow:inset 0 0 0 1px rgba(34,197,94,.26),inset 0 1px 0 rgba(255,255,255,.8)}
.seal .ic{width:30px;height:30px;border-radius:10px;flex:none;display:grid;place-items:center;color:#fff;
  background:linear-gradient(145deg,#34d17a,#149a4e);box-shadow:0 8px 16px -6px rgba(20,150,80,.55)}
.seal .ic svg{width:16px;height:16px}
.seal b{display:block;font-size:13px;color:#0b3d24}
.seal span{display:block;margin-top:2px;font-size:11.5px;line-height:1.6;color:rgba(18,50,40,.78)}
.drop{border:1.6px dashed rgba(var(--acc-rgb),.5);border-radius:18px;padding:22px 14px;text-align:center;cursor:pointer;
  background:linear-gradient(160deg,rgba(var(--acc-rgb),.10),rgba(var(--acc-2-rgb),.04));transition:.18s}
.drop:active,.drop.over{background:rgba(var(--acc-rgb),.16);border-color:var(--acc);transform:scale(.995)}
.drop .big{width:46px;height:46px;margin:0 auto 9px;border-radius:15px;display:grid;place-items:center;color:#fff;
  background:linear-gradient(145deg,var(--acc-hi),var(--acc) 55%,var(--acc-2));box-shadow:0 12px 22px -8px rgba(var(--acc-deep-rgb),.62),inset 0 1px 0 rgba(255,255,255,.5)}
.drop .big svg{width:22px;height:22px}
.drop b{display:block;font-size:14.5px;color:#0b1b33}
.drop span{display:block;margin-top:4px;font-size:12px;color:rgba(18,38,68,.64)}
.files{margin:12px 0 0;display:flex;flex-direction:column;gap:8px}
.fitem{display:flex;align-items:center;gap:10px;padding:9px 10px;border-radius:14px;background:rgba(255,255,255,.86);
  box-shadow:inset 0 0 0 1px rgba(120,160,220,.24),inset 0 1px 0 #fff}
.fitem .ic{width:36px;height:36px;border-radius:11px;flex:none;display:grid;place-items:center;font-size:10px;font-weight:800;color:#fff;
  background:linear-gradient(145deg,var(--acc-hi),var(--acc));letter-spacing:.02em;box-shadow:0 6px 12px -6px rgba(var(--acc-deep-rgb),.5)}
.fitem .ic.doc{background:linear-gradient(145deg,#ffb340,#ea7c00)}
.fitem .ic.media{background:linear-gradient(145deg,#a86bff,#5148e0)}
.fitem .ic.zip{background:linear-gradient(145deg,#3fd67c,#129a4a)}
.fitem .meta{min-width:0;flex:1}
.fitem .meta b{display:block;font-size:13px;font-weight:650;white-space:nowrap;overflow:hidden;text-overflow:ellipsis;color:#0b1b33}
.fitem .meta span{display:block;font-size:11px;color:rgba(18,38,68,.6);margin-top:1px}
.fitem .go{flex:none;border:0;border-radius:11px;padding:8px 13px;font-size:12.5px;font-weight:750;color:var(--acc-deep);background:rgba(var(--acc-rgb),.13);
  box-shadow:inset 0 0 0 1px rgba(var(--acc-rgb),.22);cursor:pointer;font-family:inherit;text-decoration:none;transition:.15s}
.fitem .go:active{transform:scale(.96);background:rgba(var(--acc-rgb),.22)}
.fitem .go.plain{color:#3d557a;background:rgba(20,50,100,.07);box-shadow:inset 0 0 0 1px rgba(120,160,220,.26)}
.fitem .go:disabled{opacity:.5}
.card.sent{border-color:rgba(var(--acc-rgb),.34);background:linear-gradient(135deg,rgba(255,255,255,.96) 0%,rgba(236,246,255,.84) 46%,rgba(255,255,255,.92) 100%)}
.card.sent h2 em{color:#0b6b3a;background:rgba(34,197,94,.13);box-shadow:inset 0 0 0 1px rgba(34,197,94,.32)}
.sitem{display:flex;align-items:center;gap:10px;padding:9px 10px;border-radius:14px;background:rgba(255,255,255,.9);
  box-shadow:inset 0 0 0 1px rgba(120,160,220,.26),inset 0 1px 0 #fff}
.sitem .ic{width:36px;height:36px;border-radius:11px;flex:none;display:grid;place-items:center;font-size:10px;font-weight:800;color:#fff;
  background:linear-gradient(145deg,var(--acc-hi),var(--acc));letter-spacing:.02em;box-shadow:0 6px 12px -6px rgba(var(--acc-deep-rgb),.5)}
.sitem .ic.doc{background:linear-gradient(145deg,#ffb340,#ea7c00)}
.sitem .ic.media{background:linear-gradient(145deg,#a86bff,#5148e0)}
.sitem .ic.zip{background:linear-gradient(145deg,#3fd67c,#129a4a)}
.sitem .ic.link{background:linear-gradient(145deg,#4db8ff,#1478e6);font-size:8.5px;letter-spacing:.04em}
.sitem .meta{min-width:0;flex:1}
.sitem .meta b{display:block;font-size:13px;font-weight:650;white-space:nowrap;overflow:hidden;text-overflow:ellipsis;color:#0b1b33}
.sitem .meta span{display:block;font-size:11px;color:rgba(18,38,68,.6);margin-top:1px;white-space:nowrap;overflow:hidden;text-overflow:ellipsis}
.sitem .acts{display:flex;align-items:center;gap:6px;flex:none}
.sitem .go{flex:none;border:0;border-radius:11px;padding:8px 11px;font-size:12.5px;font-weight:750;color:var(--acc-deep);background:rgba(var(--acc-rgb),.13);
  box-shadow:inset 0 0 0 1px rgba(var(--acc-rgb),.22);cursor:pointer;font-family:inherit;text-decoration:none;transition:.15s;line-height:1.2}
.sitem .go:active{transform:scale(.96);background:rgba(var(--acc-rgb),.22)}
.sitem .go.plain{color:#3d557a;background:rgba(20,50,100,.07);box-shadow:inset 0 0 0 1px rgba(120,160,220,.26)}
.sitem .go:disabled{opacity:.5}
.btn{width:100%;margin-top:12px;border:0;border-radius:15px;height:48px;font-size:15px;font-weight:800;letter-spacing:.03em;font-family:inherit;color:#fff;cursor:pointer;
  background:linear-gradient(140deg,var(--acc-hi) 0%,var(--acc) 40%,var(--acc-2) 100%);
  box-shadow:0 14px 28px -10px rgba(var(--acc-deep-rgb),.7),inset 0 1px 0 rgba(255,255,255,.52),inset 0 -8px 14px rgba(0,20,110,.32);transition:.16s}
.btn:disabled{cursor:default;background:linear-gradient(140deg,var(--dis1) 0%,var(--dis2) 45%,var(--dis3) 100%);
  box-shadow:0 8px 18px -10px rgba(var(--acc-deep-rgb),.45),inset 0 1px 0 rgba(255,255,255,.45);opacity:.9}
.btn:not(:disabled):active{transform:scale(.985);filter:brightness(1.06)}
.bar{height:8px;border-radius:999px;background:rgba(20,50,100,.13);overflow:hidden;margin-top:13px;display:none;box-shadow:inset 0 1px 2px rgba(20,50,100,.16)}
.bar.on{display:block}
.bar i{display:block;height:100%;width:0;border-radius:999px;background:linear-gradient(90deg,var(--acc-hi),var(--acc) 55%,var(--acc-2));transition:width .12s linear}
.status{margin:9px 0 0;font-size:12.5px;min-height:18px;line-height:1.55;color:rgba(18,38,68,.72)}
.status.ok{color:#0e7a3c;font-weight:600}.status.err{color:#c62828;font-weight:600}
.empty{padding:16px 8px;text-align:center;font-size:12.5px;color:rgba(18,38,68,.58)}
.foot{margin:18px 8px 0;font-size:11.5px;line-height:1.8;color:rgba(18,38,68,.62);text-align:center}
.foot b{color:#16335a;font-weight:700}
.foot .row{display:flex;align-items:flex-start;gap:6px;justify-content:center;text-align:left;max-width:470px;margin:4px auto 0}
.foot .row svg{width:13px;height:13px;flex:none;margin-top:3px;color:#0b7a3f}
@media (max-width:380px){ .top h1{font-size:19px} .logo{width:48px;height:48px} }
</style>
<style id="accentVars">{{ACCENT_CSS}}</style>
</head>
<body>
<div id="bg"></div><div class="blob b1"></div><div class="blob b2"></div><div class="blob b3"></div>
<div class="wrap">
  <div class="top">
    <img class="logo" src="assets/icon.png" alt="光埠快传 Lumferry">
    <div>
      <h1>光埠快传 · 网页互传</h1>
      <p><span><i class="live"></i>已连接：{{NAME}}</span></p>
    </div>
  </div>
  <div class="pills">
    <span class="pill enc wait" id="encPill"><svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.2" stroke-linecap="round" stroke-linejoin="round"><rect x="5" y="11" width="14" height="9" rx="2.2"/><path d="M8 11V8a4 4 0 0 1 8 0v3"/></svg><span id="encText">正在建立端到端加密…</span></span>
    <span class="pill"><svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.2" stroke-linecap="round" stroke-linejoin="round"><path d="M4 9.5a12 12 0 0 1 16 0M7 13a7.5 7.5 0 0 1 10 0M10 16.5a3 3 0 0 1 4 0"/><circle cx="12" cy="19.5" r="1" fill="currentColor" stroke="none"/></svg>同一 Wi-Fi 直连</span>
    <span class="pill"><svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.2" stroke-linecap="round" stroke-linejoin="round"><path d="M12 3l7 3v6c0 4.2-2.9 7.6-7 9-4.1-1.4-7-4.8-7-9V6z"/><path d="M9 12l2.2 2.2L15 10.5"/></svg>不经过任何服务器</span>
  </div>

  <section class="card sent" id="sentCard">
    <h2>电脑发来的内容 <em>来自电脑</em></h2>
    <p class="desc">电脑在「网页互传 / 临时专属通道」里发来的<b>文件与链接</b>会出现在这里：文件点“下载”后加密传到手机并自动解密，链接可直接打开或复制。</p>
    <div class="files" id="sentList"><div class="empty">正在等待电脑发送…</div></div>
    <p class="status" id="sentStatus"></p>
  </section>

  <section class="card">
    <div class="seal">
      <span class="ic"><svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.2" stroke-linecap="round" stroke-linejoin="round"><rect x="5" y="11" width="14" height="9" rx="2.2"/><path d="M8 11V8a4 4 0 0 1 8 0v3"/></svg></span>
      <div><b>端到端加密传输 · 密钥只在这台手机和电脑里</b>
      <span>文件在本机浏览器里用 X25519 + XSalsa20-Poly1305 加密后才发出 / 落盘，Wi-Fi 上其他设备即使抓包也只能看到密文；文件只写进电脑本机磁盘，不上传云端、不留副本到任何服务器。</span></div>
    </div>

    <h2>发送文件到电脑 <em>加密上传</em></h2>
    <p class="desc">选择照片、视频或任意文件，<b>加密后</b>直接传进电脑的保存文件夹。</p>
    <div class="drop" id="drop">
      <div class="big"><svg viewBox="0 0 24 24" fill="none" stroke="#fff" stroke-width="2.2" stroke-linecap="round" stroke-linejoin="round"><path d="M12 16V5M7.5 9.5L12 5l4.5 4.5"/><path d="M4.5 15.5v2.2a1.8 1.8 0 0 0 1.8 1.8h11.4a1.8 1.8 0 0 0 1.8-1.8v-2.2"/></svg></div>
      <b>点击选择文件</b>
      <span>支持一次选多个 · 相册 / 文件 / 相机都行</span>
    </div>
    <input type="file" id="picker" multiple hidden>
    <div class="files" id="picked"></div>
    <div class="bar" id="bar"><i id="barFill"></i></div>
    <button class="btn" id="btnUpload" type="button" disabled>加密上传到电脑</button>
    <p class="status" id="upStatus"></p>
  </section>

  <section class="card">
    <h2>电脑上的文件 <em>保存目录</em></h2>
    <p class="desc">这里是电脑保存文件夹里的文件，点“下载”会<b>加密传到手机并自动解密</b>保存到手机“下载”里。</p>
    <div class="files" id="list"><div class="empty">正在读取…</div></div>
    <p class="status" id="dlStatus"></p>
  </section>

  <p class="foot">
    <b>同一 Wi-Fi 直连</b> · 文件不经过任何服务器、不上传云端<br>
    <span class="row"><svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.4" stroke-linecap="round" stroke-linejoin="round"><path d="M12 3l7 3v6c0 4.2-2.9 7.6-7 9-4.1-1.4-7-4.8-7-9V6z"/><path d="M9 12l2.2 2.2L15 10.5"/></svg><span><b>隐私承诺：</b>收到的文件只保存在这台电脑本机的保存目录里，不会保存到除本机以外的任何地方，也不会发给第三方。</span></span>
    <span class="row"><svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.4" stroke-linecap="round" stroke-linejoin="round"><rect x="5" y="11" width="14" height="9" rx="2.2"/><path d="M8 11V8a4 4 0 0 1 8 0v3"/></svg><span>由电脑上的 <b>光埠快传・Lumferry</b> 提供 · 关闭网页互传或退出软件后，本链接立即失效。</span></span>
  </p>
</div>
<script>{{NACL}}</script>
<script>
(function(){
  'use strict';
  var TOKEN = '{{TOKEN}}';
  var BASE = '/w/' + TOKEN + '/';
  var CHUNK = 1048576; // 1 MiB，与电脑端 wsChunkMax 一致
  var $ = function(s){ return document.querySelector(s); };
  var picked = [];
  var curFiles = [];
  var curOutbox = [];
  var SID = '', KEY = null, dlBusy = false;
  var canEnc = (typeof nacl !== 'undefined') && nacl.box && nacl.secretbox && nacl.hash && nacl.box.keyPair && (typeof BigInt !== 'undefined') && window.TextEncoder && window.TextDecoder;

  var esc = function(s){ return String(s == null ? '' : s).replace(/[&<>"']/g, function(c){ return {'&':'&amp;','<':'&lt;','>':'&gt;','"':'&quot;',"'":'&#39;'}[c]; }); };
  function fmtBytes(n){
    n = Number(n) || 0;
    if (n < 1024) return n + ' B';
    var u = ['KB','MB','GB','TB'], i = -1;
    do { n /= 1024; i++; } while (n >= 1024 && i < u.length - 1);
    return (n >= 100 ? n.toFixed(0) : n >= 10 ? n.toFixed(1) : n.toFixed(2)) + ' ' + u[i];
  }
  function fmtSpeed(bps){
    if (!(bps > 0)) return '';
    return fmtBytes(bps) + '/s';
  }
  /* ---- 电脑发来的内容（发件箱）与保存目录文件 ---- */
  var listEl = $('#list'), dlStatus = $('#dlStatus');
  var sentListEl = $('#sentList'), sentStatus = $('#sentStatus');
  function icClass(name){
    var e = (String(name).split('.').pop() || '').toLowerCase();
    if (['jpg','jpeg','png','gif','webp','heic','heif','bmp','svg','mp4','mov','mkv','avi','mp3','wav','flac','m4a'].indexOf(e) >= 0) return 'media';
    if (['zip','rar','7z','tar','gz'].indexOf(e) >= 0) return 'zip';
    if (['pdf','doc','docx','xls','xlsx','ppt','pptx','txt','md','csv'].indexOf(e) >= 0) return 'doc';
    return '';
  }
  function icText(name){
    var e = (String(name).split('.').pop() || '').toLowerCase();
    return e ? e.slice(0, 4).toUpperCase() : 'FILE';
  }
  function setStatus(el, text, kind){
    el.textContent = text || '';
    el.className = 'status' + (kind ? ' ' + kind : '');
  }
  function setEnc(state, text){
    var pill = $('#encPill');
    pill.className = 'pill enc' + (state ? ' ' + state : '');
    $('#encText').textContent = text;
  }

  /* ---- 字节 / base64 / 加密信封 ---- */
  function utf8(s){ return new TextEncoder().encode(s); }
  function b64enc(u8){
    var s = '';
    for (var i = 0; i < u8.length; i += 0x8000) s += String.fromCharCode.apply(null, u8.subarray(i, i + 0x8000));
    return btoa(s);
  }
  function b64dec(str){
    var bin = atob(str), u = new Uint8Array(bin.length);
    for (var i = 0; i < bin.length; i++) u[i] = bin.charCodeAt(i);
    return u;
  }
  function tokenKey(){
    return nacl.hash(utf8('linkbeam-web-e2e-v1:' + TOKEN)).slice(0, 32);
  }
  /* ---- 纯 JS HMAC-SHA-512（与电脑端 Go hmac.New(sha512.New) 一致；不依赖 crypto.subtle，局域网 HTTP 页面也能用）---- */
  var SHA512_K = [0x428a2f98d728ae22n, 0x7137449123ef65cdn, 0xb5c0fbcfec4d3b2fn, 0xe9b5dba58189dbbcn, 0x3956c25bf348b538n, 0x59f111f1b605d019n, 0x923f82a4af194f9bn, 0xab1c5ed5da6d8118n, 0xd807aa98a3030242n, 0x12835b0145706fben, 0x243185be4ee4b28cn, 0x550c7dc3d5ffb4e2n, 0x72be5d74f27b896fn, 0x80deb1fe3b1696b1n, 0x9bdc06a725c71235n, 0xc19bf174cf692694n, 0xe49b69c19ef14ad2n, 0xefbe4786384f25e3n, 0x0fc19dc68b8cd5b5n, 0x240ca1cc77ac9c65n, 0x2de92c6f592b0275n, 0x4a7484aa6ea6e483n, 0x5cb0a9dcbd41fbd4n, 0x76f988da831153b5n, 0x983e5152ee66dfabn, 0xa831c66d2db43210n, 0xb00327c898fb213fn, 0xbf597fc7beef0ee4n, 0xc6e00bf33da88fc2n, 0xd5a79147930aa725n, 0x06ca6351e003826fn, 0x142929670a0e6e70n, 0x27b70a8546d22ffcn, 0x2e1b21385c26c926n, 0x4d2c6dfc5ac42aedn, 0x53380d139d95b3dfn, 0x650a73548baf63den, 0x766a0abb3c77b2a8n, 0x81c2c92e47edaee6n, 0x92722c851482353bn, 0xa2bfe8a14cf10364n, 0xa81a664bbc423001n, 0xc24b8b70d0f89791n, 0xc76c51a30654be30n, 0xd192e819d6ef5218n, 0xd69906245565a910n, 0xf40e35855771202an, 0x106aa07032bbd1b8n, 0x19a4c116b8d2d0c8n, 0x1e376c085141ab53n, 0x2748774cdf8eeb99n, 0x34b0bcb5e19b48a8n, 0x391c0cb3c5c95a63n, 0x4ed8aa4ae3418acbn, 0x5b9cca4f7763e373n, 0x682e6ff3d6b2b8a3n, 0x748f82ee5defb2fcn, 0x78a5636f43172f60n, 0x84c87814a1f0ab72n, 0x8cc702081a6439ecn, 0x90befffa23631e28n, 0xa4506cebde82bde9n, 0xbef9a3f7b2c67915n, 0xc67178f2e372532bn, 0xca273eceea26619cn, 0xd186b8c721c0c207n, 0xeada7dd6cde0eb1en, 0xf57d4f7fee6ed178n, 0x06f067aa72176fban, 0x0a637dc5a2c898a6n, 0x113f9804bef90daen, 0x1b710b35131c471bn, 0x28db77f523047d84n, 0x32caab7b40c72493n, 0x3c9ebe0a15c9bebcn, 0x431d67c49c100d4cn, 0x4cc5d4becb3e42b6n, 0x597f299cfc657e2an, 0x5fcb6fab3ad6faecn, 0x6c44198c4a475817n];
  var SHA512_H0 = [0x6a09e667f3bcc908n, 0xbb67ae8584caa73bn, 0x3c6ef372fe94f82bn, 0xa54ff53a5f1d36f1n, 0x510e527fade682d1n, 0x9b05688c2b3e6c1fn, 0x1f83d9abfb41bd6bn, 0x5be0cd19137e2179n];
  var MASK64 = (1n << 64n) - 1n;
  function rotr64(x, n){ var s = BigInt(n); return ((x >> s) | ((x << (64n - s)) & MASK64)) & MASK64; }
  function sha512Bytes(data){
    var l = data.length;
    var padZeros = (112 - ((l + 1) % 128) + 128) % 128;
    var total = l + 1 + padZeros + 16;
    var buf = new Uint8Array(total);
    buf.set(data, 0); buf[l] = 0x80;
    var bits = BigInt(l) * 8n;
    for (var i = 0; i < 16; i++) buf[total - 1 - i] = Number((bits >> BigInt(8 * i)) & 0xffn);
    var H = SHA512_H0.slice(), w = new Array(80);
    for (var off = 0; off < total; off += 128){
      for (var t = 0; t < 16; t++){
        var v = 0n;
        for (var j = 0; j < 8; j++) v = (v << 8n) | BigInt(buf[off + t * 8 + j]);
        w[t] = v;
      }
      for (t = 16; t < 80; t++){
        var s0 = rotr64(w[t - 15], 1) ^ rotr64(w[t - 15], 8) ^ (w[t - 15] >> 7n);
        var s1 = rotr64(w[t - 2], 19) ^ rotr64(w[t - 2], 61) ^ (w[t - 2] >> 6n);
        w[t] = (w[t - 16] + s0 + w[t - 7] + s1) & MASK64;
      }
      var a = H[0], b = H[1], c = H[2], d = H[3], e = H[4], f = H[5], g = H[6], h = H[7];
      for (t = 0; t < 80; t++){
        var S1 = rotr64(e, 14) ^ rotr64(e, 18) ^ rotr64(e, 41);
        var ch = (e & f) ^ ((~e & MASK64) & g);
        var t1 = (h + S1 + ch + SHA512_K[t] + w[t]) & MASK64;
        var S0 = rotr64(a, 28) ^ rotr64(a, 34) ^ rotr64(a, 39);
        var maj = (a & b) ^ (a & c) ^ (b & c);
        var t2 = (S0 + maj) & MASK64;
        h = g; g = f; f = e; e = (d + t1) & MASK64; d = c; c = b; b = a; a = (t1 + t2) & MASK64;
      }
      H[0] = (H[0] + a) & MASK64; H[1] = (H[1] + b) & MASK64; H[2] = (H[2] + c) & MASK64; H[3] = (H[3] + d) & MASK64;
      H[4] = (H[4] + e) & MASK64; H[5] = (H[5] + f) & MASK64; H[6] = (H[6] + g) & MASK64; H[7] = (H[7] + h) & MASK64;
    }
    var out = new Uint8Array(64);
    for (var k = 0; k < 8; k++){
      var val = H[k];
      for (var b2 = 0; b2 < 8; b2++) out[k * 8 + 7 - b2] = Number((val >> BigInt(8 * b2)) & 0xffn);
    }
    return out;
  }
  function hmacSha512(key, msg){
    var k = key.length > 128 ? sha512Bytes(key) : key;
    var ipad = new Uint8Array(128), opad = new Uint8Array(128);
    for (var i = 0; i < 128; i++){ var kb = i < k.length ? k[i] : 0; ipad[i] = kb ^ 0x36; opad[i] = kb ^ 0x5c; }
    var inner = new Uint8Array(128 + msg.length); inner.set(ipad, 0); inner.set(msg, 128);
    var ih = sha512Bytes(inner);
    var outer = new Uint8Array(192); outer.set(opad, 0); outer.set(ih, 128);
    return sha512Bytes(outer);
  }
  function auth32(key, msg){ return hmacSha512(key, msg).slice(0, 32); }
  function encJSON(obj){
    var nonce = nacl.randomBytes(24);
    var sealed = nacl.secretbox(utf8(JSON.stringify(obj)), nonce, KEY);
    return { n: b64enc(nonce), d: b64enc(sealed) };
  }
  function decJSON(j){
    var nonce = b64dec(j.n), data = b64dec(j.d);
    var pt = nacl.secretbox.open(data, nonce, KEY);
    if (!pt) throw new Error('解密失败：会话密钥不匹配或内容被篡改');
    return JSON.parse(new TextDecoder().decode(pt));
  }
  function apiEnc(path, obj){
    return fetch(BASE + path, {
      method: 'POST', cache: 'no-store',
      headers: { 'Content-Type': 'application/json', 'X-LB-Sid': SID },
      body: JSON.stringify(encJSON(obj || {}))
    }).then(function(r){ return r.json(); }).then(function(j){
      if (!j || !j.ok) throw new Error((j && j.error) || '请求失败');
      return decJSON(j);
    });
  }

  /* ---- 握手：X25519 + 令牌认证 ---- */
  function handshake(){
    return new Promise(function(resolve, reject){
      if (!canEnc) return reject(new Error('当前浏览器不支持加密组件，请换用系统浏览器 / Chrome / Safari 或新版微信打开'));
      var kp = nacl.box.keyPair();
      var pkB64 = b64enc(kp.publicKey);
      var key = tokenKey();
      var mac = b64enc(auth32(key, utf8('lb-hs-c1:' + pkB64)));
      fetch(BASE + 'api/hs', {
        method: 'POST', cache: 'no-store', headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ pk: pkB64, mac: mac })
      }).then(function(r){ return r.json(); }).then(function(j){
        if (!j || !j.ok) throw new Error((j && j.error) || '与电脑握手失败');
        var spk = b64dec(j.pk);
        if (spk.length !== 32) throw new Error('电脑端公钥长度异常');
        var wantMac = b64enc(auth32(key, utf8('lb-hs-s1:' + j.pk)));
        if (wantMac !== j.mac) throw new Error('电脑端身份校验失败（链接可能被篡改）');
        KEY = nacl.box.before(spk, kp.secretKey);
        SID = j.sid;
        resolve();
      }).catch(function(e){ reject(e); });
    });
  }

  /* ---- 选择文件 ---- */
  var drop = $('#drop'), picker = $('#picker'), pickedEl = $('#picked'), btn = $('#btnUpload');
  var bar = $('#bar'), barFill = $('#barFill'), upStatus = $('#upStatus');

  function renderPicked(){
    pickedEl.innerHTML = picked.map(function(f, i){
      return '<div class="fitem"><span class="ic ' + icClass(f.name) + '">' + esc(icText(f.name)) + '</span>' +
        '<div class="meta"><b>' + esc(f.name) + '</b><span>' + fmtBytes(f.size) + '</span></div>' +
        '<button class="go plain" type="button" data-rm="' + i + '">移除</button></div>';
    }).join('');
    btn.disabled = picked.length === 0 || !KEY;
    btn.textContent = picked.length ? ('加密上传到电脑（' + picked.length + ' 个文件）') : '加密上传到电脑';
  }
  drop.addEventListener('click', function(){ picker.click(); });
  picker.addEventListener('change', function(){
    picked = picked.concat(Array.from(picker.files || []));
    picker.value = '';
    setStatus(upStatus, '');
    renderPicked();
  });
  ['dragenter','dragover'].forEach(function(ev){ drop.addEventListener(ev, function(e){ e.preventDefault(); drop.classList.add('over'); }); });
  ['dragleave','drop'].forEach(function(ev){ drop.addEventListener(ev, function(e){ e.preventDefault(); drop.classList.remove('over'); }); });
  drop.addEventListener('drop', function(e){
    if (e.dataTransfer && e.dataTransfer.files && e.dataTransfer.files.length){
      picked = picked.concat(Array.from(e.dataTransfer.files));
      setStatus(upStatus, ''); renderPicked();
    }
  });
  pickedEl.addEventListener('click', function(e){
    var b = e.target.closest('[data-rm]'); if (!b) return;
    picked.splice(parseInt(b.dataset.rm, 10), 1); renderPicked();
  });

  /* ---- 加密上传：逐文件、逐 1 MiB 分片加密 ---- */
  function putChunk(fid, off, u8){
    var nonce = nacl.randomBytes(24);
    var sealed = nacl.secretbox(u8, nonce, KEY);
    var out = new Uint8Array(24 + sealed.length);
    out.set(nonce, 0); out.set(sealed, 24);
    return fetch(BASE + 'api/e2e/ul/chunk', {
      method: 'POST', cache: 'no-store',
      headers: { 'X-LB-Sid': SID, 'X-LB-Fid': fid, 'X-LB-Off': String(off) },
      body: out
    }).then(function(r){ return r.json(); }).then(function(j){
      if (!j || !j.ok) throw new Error((j && j.error) || '分片上传失败');
      return j;
    });
  }
  function randBid(){
    var b = nacl.randomBytes(6), s = '';
    for (var i = 0; i < b.length; i++) s += ('0' + b[i].toString(16)).slice(-2);
    return s;
  }
  btn.addEventListener('click', function(){
    if (!picked.length || !KEY) return;
    var files = picked.slice(), total = 0;
    files.forEach(function(f){ total += f.size || 0; });
    var bid = randBid(), doneBytes = 0, sent = 0;
    var t0 = performance.now(), lastT = t0, lastB = 0, speed = 0, lastUi = 0;
    btn.disabled = true; btn.textContent = '正在加密并上传…';
    bar.classList.add('on'); barFill.style.width = '0%';
    setStatus(upStatus, '正在建立加密通道并上传…');

    function tick(){
      var p = total ? Math.min(100, Math.round(doneBytes / total * 100)) : 0;
      barFill.style.width = p + '%';
      var now = performance.now(), dt = (now - lastT) / 1000;
      if (dt > 0.25){
        var inst = (doneBytes - lastB) / dt;
        speed = speed ? speed * 0.55 + inst * 0.45 : inst;
        lastT = now; lastB = doneBytes;
      }
      if (now - lastUi < 120) return;
      lastUi = now;
      var txt = '正在加密上传 ' + p + '%';
      if (speed > 0) txt += ' · ' + fmtSpeed(speed);
      txt += '（' + fmtBytes(doneBytes) + ' / ' + fmtBytes(total) + '）';
      setStatus(upStatus, txt);
    }
    function next(i){
      if (i >= files.length){
        bar.classList.remove('on');
        picked = []; renderPicked();
        var el = (performance.now() - t0) / 1000;
        var avg = (el > 0.2 && total > 0) ? (' · 均速 ' + fmtSpeed(total / el)) : '';
        setStatus(upStatus, '已加密发送 ' + sent + ' 个文件到电脑 ✓' + avg + ' · 文件只保存在电脑本机', 'ok');
        refreshList();
        return;
      }
      var f = files[i];
      apiEnc('api/e2e/ul/init', { bid: bid, idx: i, count: files.length, name: f.name, size: f.size }).then(function(init){
        var fid = init.fid, off = 0;
        function abort(e){ try { apiEnc('api/e2e/ul/abort', { fid: fid }); } catch (x){} throw e; }
        function chunk(){
          if (off >= f.size) return Promise.resolve();
          var end = Math.min(f.size, off + CHUNK);
          return f.slice(off, end).arrayBuffer().then(function(buf){
            return putChunk(fid, off, new Uint8Array(buf));
          }).then(function(){
            doneBytes += (end - off); off = end; tick();
            return chunk();
          });
        }
        return chunk().catch(abort).then(function(){
          return apiEnc('api/e2e/ul/done', { fid: fid });
        }).then(function(){
          sent++; next(i + 1);
        });
      }).catch(function(e){
        bar.classList.remove('on');
        btn.disabled = false; renderPicked();
        setStatus(upStatus, '上传失败：' + (e && e.message ? e.message : '网络中断') + '。请确认手机和电脑仍在同一 Wi-Fi、光埠快传仍在运行后重试', 'err');
      });
    }
    next(0);
  });

  /* ---- 列表 & 加密下载 ---- */
  function renderOutbox(items){
    curOutbox = items || [];
    if (!curOutbox.length){
      sentListEl.innerHTML = '<div class="empty">电脑还没发来内容：在电脑的「网页互传 / 临时专属通道」里点“选择文件”或粘贴链接发送，这里会自动出现</div>';
      return;
    }
    sentListEl.innerHTML = curOutbox.map(function(f, i){
      if (f.kind === 'link'){
        return '<div class="sitem"><span class="ic link">LINK</span>' +
          '<div class="meta"><b>' + esc(f.name || f.url) + '</b><span>' + esc(f.url) + '</span></div>' +
          '<span class="acts"><a class="go" href="' + esc(f.url) + '" target="_blank" rel="noopener">打开</a>' +
          '<button class="go plain" type="button" data-copy-link="' + i + '">复制</button></span></div>';
      }
      return '<div class="sitem"><span class="ic ' + icClass(f.name) + '">' + esc(icText(f.name)) + '</span>' +
        '<div class="meta"><b>' + esc(f.name) + '</b><span>' + fmtBytes(f.size) + ' · 电脑发来</span></div>' +
        '<button class="go" type="button" data-dl-out="' + i + '">下载</button></div>';
    }).join('');
  }
  function renderList(files){
    curFiles = files;
    if (!files.length){
      listEl.innerHTML = '<div class="empty">保存文件夹里还没有文件：先用上面的按钮发一个试试</div>';
      return;
    }
    listEl.innerHTML = files.map(function(f, i){
      return '<div class="fitem"><span class="ic ' + icClass(f.name) + '">' + esc(icText(f.name)) + '</span>' +
        '<div class="meta"><b>' + esc(f.name) + '</b><span>' + fmtBytes(f.size) + '</span></div>' +
        '<button class="go" type="button" data-dl="' + i + '">下载</button></div>';
    }).join('');
  }
  function refreshList(){
    if (!KEY) return;
    apiEnc('api/e2e/list', {}).then(function(j){
      renderList((j && j.files) || []);
      renderOutbox((j && j.outbox) || []);
    }).catch(function(e){
      if (String(e.message || '').indexOf('会话') >= 0 || String(e.message || '').indexOf('失效') >= 0){
        KEY = null; SID = ''; setEnc('', '加密会话已失效，正在重新连接…'); boot();
        return;
      }
      listEl.innerHTML = '<div class="empty">读取失败：请确认电脑上的光埠快传仍在运行</div>';
      sentListEl.innerHTML = '<div class="empty">读取失败：请确认电脑上的光埠快传仍在运行</div>';
    });
  }
  function copyText(text){
    if (navigator.clipboard && navigator.clipboard.writeText && window.isSecureContext){
      return navigator.clipboard.writeText(text);
    }
    return new Promise(function(resolve, reject){
      try {
        var ta = document.createElement('textarea');
        ta.value = text; ta.setAttribute('readonly', ''); ta.style.position = 'fixed'; ta.style.top = '-1000px'; ta.style.opacity = '0';
        document.body.appendChild(ta); ta.focus(); ta.select();
        var ok = document.execCommand('copy');
        document.body.removeChild(ta);
        if (ok) resolve(); else reject(new Error('copy failed'));
      } catch(e){ reject(e); }
    });
  }
  sentListEl.addEventListener('click', function(e){
    var cb = e.target.closest('[data-copy-link]');
    if (cb){
      var lk = curOutbox[parseInt(cb.dataset.copyLink, 10)]; if (!lk || !lk.url) return;
      copyText(lk.url).then(function(){
        setStatus(sentStatus, '已复制链接：' + lk.url, 'ok');
      }).catch(function(){
        setStatus(sentStatus, '复制失败，请长按链接手动复制', 'err');
      });
      return;
    }
    var b = e.target.closest('[data-dl-out]'); if (!b || dlBusy) return;
    var f = curOutbox[parseInt(b.dataset.dlOut, 10)]; if (!f || f.kind !== 'file') return;
    downloadFile(f, b, true);
  });
  listEl.addEventListener('click', function(e){
    var b = e.target.closest('[data-dl]'); if (!b || dlBusy) return;
    var f = curFiles[parseInt(b.dataset.dl, 10)]; if (!f) return;
    downloadFile(f, b, false);
  });

  function downloadFile(f, btnEl, fromPC){
    if (!KEY) return;
    dlBusy = true; btnEl.disabled = true;
    var parts = [], off = 0, size = f.size || 0;
    var t0 = performance.now(), lastT = t0, lastB = 0, speed = 0;
    var statusEl = fromPC ? sentStatus : dlStatus;
    var endpoint = fromPC ? 'api/e2e/outbox/dl' : 'api/e2e/dl';
    setStatus(statusEl, '正在加密下载并解密 ' + f.name + ' …');
    function step(){
      if (off >= size && !(size === 0 && off === 0)) return Promise.resolve();
      var len = Math.min(CHUNK, Math.max(0, size - off));
      var payload = fromPC ? { id: f.id, off: off, len: len } : { name: f.name, off: off, len: len };
      var env = encJSON(payload);
      return fetch(BASE + endpoint, {
        method: 'POST', cache: 'no-store',
        headers: { 'Content-Type': 'application/json', 'X-LB-Sid': SID },
        body: JSON.stringify(env)
      }).then(function(r){
        if (!r.ok){
          return r.json().then(function(j){ throw new Error((j && j.error) || ('下载失败 HTTP ' + r.status)); }, function(){ throw new Error('下载失败 HTTP ' + r.status); });
        }
        return r.arrayBuffer();
      }).then(function(buf){
        var data = new Uint8Array(buf);
        if (data.length < 24 + 16) throw new Error('分片数据不完整');
        var nonce = data.subarray(0, 24), ct = data.subarray(24);
        var pt = nacl.secretbox.open(ct, nonce, KEY);
        if (!pt) throw new Error('解密失败：数据可能被篡改');
        parts.push(pt);
        off += len;
        var now = performance.now(), dt = (now - lastT) / 1000;
        if (dt > 0.25){ var inst = (off - lastB) / dt; speed = speed ? speed * 0.55 + inst * 0.45 : inst; lastT = now; lastB = off; }
        var p = size ? Math.min(100, Math.round(off / size * 100)) : 100;
        setStatus(statusEl, '正在加密下载并解密 ' + f.name + ' ' + p + '%' + (speed > 0 ? ' · ' + fmtSpeed(speed) : '') + '（' + fmtBytes(off) + ' / ' + fmtBytes(size) + '）');
        if (size === 0) off = 1; // 空文件：一片就够
        return step();
      });
    }
    step().then(function(){
      var blob = new Blob(parts, { type: 'application/octet-stream' });
      var url = URL.createObjectURL(blob);
      var a = document.createElement('a');
      a.href = url; a.download = f.name;
      document.body.appendChild(a); a.click(); a.remove();
      setTimeout(function(){ URL.revokeObjectURL(url); }, 60000);
      var el = (performance.now() - t0) / 1000;
      setStatus(statusEl, '已下载并解密：' + f.name + ((el > 0.2 && size > 0) ? (' · 均速 ' + fmtSpeed(size / el)) : '') + ' · 已保存到手机“下载”', 'ok');
    }).catch(function(e){
      setStatus(statusEl, '下载失败：' + (e && e.message ? e.message : '网络中断'), 'err');
    }).then(function(){
      dlBusy = false; btnEl.disabled = false;
    });
  }

  /* ---- 启动：先握手建立端到端加密会话 ---- */
  function boot(){
    renderPicked();
    setEnc('wait', '正在建立端到端加密…');
    handshake().then(function(){
      setEnc('', '端到端加密已连接 · X25519 + XSalsa20');
      renderPicked();
      refreshList();
    }).catch(function(e){
      setEnc('err', '加密连接失败');
      listEl.innerHTML = '<div class="empty">' + esc((e && e.message) || '无法连接电脑，请刷新重试') + '</div>';
      sentListEl.innerHTML = '<div class="empty">' + esc((e && e.message) || '无法连接电脑，请刷新重试') + '</div>';
      setStatus(upStatus, (e && e.message) || '无法连接电脑', 'err');
      renderPicked();
    });
  }
  boot();
  setInterval(function(){ if (!dlBusy) refreshList(); }, 4000);
  document.addEventListener('visibilitychange', function(){ if (!document.hidden && !dlBusy) refreshList(); });
})();
</script>
</body>
</html>`
