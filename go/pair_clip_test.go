package main

import (
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestPairClaimOneTimeAndLockout(t *testing.T) {
	pm := newPairManager(&uiApp{})
	pm.mu.Lock()
	pm.active = true
	pm.code = "4821"
	pm.codeExpires = time.Now().Add(time.Minute)
	pm.mu.Unlock()

	// 错误配对码计入失败次数
	for i := 0; i < 3; i++ {
		if _, _, err := pm.claim("0000", "192.168.137.20", "test"); err == nil {
			t.Fatalf("期望错误配对码被拒绝")
		}
	}
	// 正确配对码只生效一次
	token, sess, err := pm.claim("4821", "192.168.137.20", "HarmonyOS")
	if err != nil || token == "" || sess == nil {
		t.Fatalf("正确配对码应成功: token=%q err=%v", token, err)
	}
	if sess.Name != "华为手机" {
		t.Fatalf("设备名识别错误: %q", sess.Name)
	}
	if _, _, err := pm.claim("4821", "192.168.137.21", "test"); err == nil {
		t.Fatalf("配对码使用一次后必须作废")
	}
	// 同一 IP 连续失败 8 次后锁定
	pm.regenerateLockedForTest("7777")
	for i := 0; i < pairMaxAttempts; i++ {
		_, _, _ = pm.claim("1111", "192.168.137.99", "test")
	}
	if _, _, err := pm.claim("7777", "192.168.137.99", "test"); err == nil || !strings.Contains(err.Error(), "尝试次数过多") {
		t.Fatalf("连续失败后应触发锁定，实际: %v", err)
	}
}

func (pm *pairManager) regenerateLockedForTest(code string) {
	pm.mu.Lock()
	defer pm.mu.Unlock()
	pm.code = code
	pm.codeExpires = time.Now().Add(time.Minute)
}

func TestPairClaimExpired(t *testing.T) {
	pm := newPairManager(&uiApp{})
	pm.mu.Lock()
	pm.active = true
	pm.code = "1234"
	pm.codeExpires = time.Now().Add(-time.Second)
	pm.mu.Unlock()
	if _, _, err := pm.claim("1234", "10.0.0.2", "test"); err == nil {
		t.Fatalf("过期配对码应被拒绝")
	}
}

func TestClipCleanText(t *testing.T) {
	if got := clipCleanText("  a\r\nb\rc  "); got != "a\nb\nc" {
		t.Fatalf("换行清理错误: %q", got)
	}
	if got := clipCleanText(" \n\t "); got != "" {
		t.Fatalf("空白应返回空: %q", got)
	}
	long := strings.Repeat("字", clipMaxRunes+10)
	got := clipCleanText(long)
	if !strings.Contains(got, "内容过长，已截断") {
		t.Fatalf("超长文本应截断")
	}
}

func TestPendingSendStoreDedupeAndAck(t *testing.T) {
	var s pendingSendStore
	items := []pendingSendItem{
		{Path: `C:\A\one.txt`, Name: "one.txt", Size: 1},
		{Path: `c:\a\ONE.txt`, Name: "one.txt", Size: 1},
		{Path: `C:\A\two.txt`, Name: "two.txt", Size: 2},
	}
	if n := s.add(items); n != 2 {
		t.Fatalf("去重后应加入 2 项，实际 %d", n)
	}
	list := s.list()
	if len(list) != 2 || list[0].ID == "" {
		t.Fatalf("待发送列表异常: %+v", list)
	}
	s.ack([]string{list[0].ID})
	left := s.list()
	if len(left) != 1 || left[0].Name != "two.txt" {
		t.Fatalf("ack 后应剩 two.txt: %+v", left)
	}
}

func TestResolveShellSendPaths(t *testing.T) {
	root := t.TempDir()
	file1 := filepath.Join(root, "a.txt")
	sub := filepath.Join(root, "sub")
	git := filepath.Join(sub, ".git")
	if err := os.MkdirAll(git, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file1, []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sub, "b.bin"), []byte("1234"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(git, "config"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	items, skipped := resolveShellSendPaths([]string{root, file1, filepath.Join(root, "missing.txt")}, 100)
	if len(items) != 2 {
		t.Fatalf("应展开 2 个文件（跳过 .git 与缺失项），实际 %d: %+v skipped=%v", len(items), items, skipped)
	}
	for _, it := range items {
		if strings.Contains(it.Path, ".git") {
			t.Fatalf(".git 目录应被跳过: %s", it.Path)
		}
	}
	if len(skipped) == 0 {
		t.Fatalf("缺失路径应出现在 skipped 中")
	}
}

func TestPairPageEscapesPCName(t *testing.T) {
	a := &uiApp{}
	a.devName = `PC "A" <x> & 'B'`
	pm := newPairManager(a)
	req := httptest.NewRequest("GET", "/pair?code=12ab", nil)
	rec := httptest.NewRecorder()
	pm.handlePage(rec, req)
	body := rec.Body.String()
	if rec.Code != 200 {
		t.Fatalf("配对页状态码 %d", rec.Code)
	}
	if !strings.Contains(body, `data-pc="PC &quot;A&quot; &lt;x&gt; &amp; &#39;B&#39;"`) {
		t.Fatalf("PC 名称未安全写入 data 属性")
	}
	if strings.Contains(body, `'{{PC_NAME}}'`) || strings.Contains(body, `{{CODE}}`) {
		t.Fatalf("配对页仍有未替换的占位符")
	}
	if !strings.Contains(body, `var PC_NAME = document.body.getAttribute('data-pc')`) {
		t.Fatalf("脚本应通过 data-pc 读取电脑名称")
	}
	if !strings.Contains(body, `data-code="12ab"`) {
		t.Fatalf("配对码应自动带入 data-code")
	}
}

func TestPairJanitorResetsWhenHotspotCloses(t *testing.T) {
	hot := &hotspotManager{on: true}
	a := &uiApp{hot: hot}
	pm := newPairManager(a)
	pm.mu.Lock()
	pm.active = true
	pm.code = "4321"
	pm.codeExpires = time.Now().Add(-time.Second) // 配对码已过期
	pm.directURL = "http://192.168.137.1:18653/pair"
	pm.hotspotStarted = true
	// 设备已断线但会话仍在 24 小时保留期内：热点还开着时不能清掉配对直连。
	pm.sessions["s1"] = &pairSession{ID: "s1", LastSeen: time.Now()}
	pm.mu.Unlock()

	pm.janitorOnce()
	pm.mu.Lock()
	if !pm.active || pm.code != "" || len(pm.sessions) != 1 {
		pm.mu.Unlock()
		t.Fatalf("热点仍开启时应保持直连开启，仅清掉过期码")
	}
	pm.mu.Unlock()

	hot.mu.Lock()
	hot.on = false
	hot.mu.Unlock()
	pm.janitorOnce()
	pm.mu.Lock()
	if pm.active || pm.hotspotStarted || pm.directURL != "" || pm.code != "" || len(pm.sessions) != 0 {
		pm.mu.Unlock()
		t.Fatalf("热点关闭且无在线设备时应退回未开启状态")
	}
	pm.mu.Unlock()

	// 热点已关闭时不允许只换一个死码，应提示重新开启。
	pm.mu.Lock()
	pm.active = true
	pm.directURL = "http://192.168.137.1:18653/pair"
	pm.code = "4321"
	pm.mu.Unlock()
	if _, err := pm.regenerate(); err == nil || !strings.Contains(err.Error(), "临时热点") {
		t.Fatalf("热点关闭时重新生成配对码应提示重新开启，实际: %v", err)
	}
}
