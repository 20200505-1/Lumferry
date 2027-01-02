package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestMiHCExtractEmbeddedPackage(t *testing.T) {
	dir := t.TempDir()
	exe, err := mihcEnsureAt(dir)
	if err != nil {
		t.Fatalf("释放内置组件失败: %v", err)
	}
	if exe != filepath.Join(dir, "mi-hyperconnect.exe") {
		t.Fatalf("可执行文件路径不符: %s", exe)
	}
	st, err := os.Stat(exe)
	if err != nil || st.Size() != mihcEngineExeSize {
		t.Fatalf("可执行文件不是当前裁剪引擎: size=%v want=%d err=%v", st, mihcEngineExeSize, err)
	}
	if got, err := os.ReadFile(mihcEngineMarkerPath(dir)); err != nil || strings.TrimSpace(string(got)) != mihcEngineBuild {
		t.Fatalf("缺少当前引擎版本标记: %q err=%v", string(got), err)
	}
	for _, name := range []string{"LICENSE", "THIRD_PARTY_NOTICES.md"} {
		if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
			t.Fatalf("缺少组件附带文件 %s: %v", name, err)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "发送文件.bat")); !os.IsNotExist(err) {
		t.Fatalf("精简包不应再释放上游批处理脚本: err=%v", err)
	}
	// 已释放时直接复用，不重复解压。
	exe2, err := mihcEnsureAt(dir)
	if err != nil || exe2 != exe {
		t.Fatalf("再次调用应复用: exe=%s err=%v", exe2, err)
	}
}

func TestMiHCStatusPayload(t *testing.T) {
	st := mihcStatusInfo()
	if st["available"] != true || st["version"] != mihcVersion || st["license"] != "MIT" {
		t.Fatalf("组件状态异常: %+v", st)
	}
	if _, ok := st["extracted"].(bool); !ok {
		t.Fatalf("缺少 extracted 字段: %+v", st)
	}
	if st["source"] != mihcSource {
		t.Fatalf("来源地址异常: %v", st["source"])
	}
}

func TestMiHCExtractReplacesStaleUpstreamEngine(t *testing.T) {
	dir := t.TempDir()
	stale := filepath.Join(dir, "mi-hyperconnect.exe")
	oldBytes := make([]byte, 16<<20)
	if err := os.WriteFile(stale, oldBytes, 0o755); err != nil {
		t.Fatal(err)
	}
	if mihcExtractedAt(dir) {
		t.Fatal("没有版本标记的旧版引擎不应视为当前已释放版本")
	}
	if !mihcStaleExtractedAt(dir) {
		t.Fatal("旧版引擎文件应被识别为待清理/待替换")
	}
	exe, err := mihcEnsureAt(dir)
	if err != nil {
		t.Fatalf("替换旧版引擎失败: %v", err)
	}
	st, err := os.Stat(exe)
	if err != nil || st.Size() != mihcEngineExeSize {
		t.Fatalf("替换后引擎大小不符: st=%v err=%v", st, err)
	}
	if mihcStaleExtractedAt(dir) {
		t.Fatal("替换完成后不应再被判定为旧版残留")
	}
}
