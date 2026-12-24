// SPDX-License-Identifier: GPL-3.0-only
//
// settings_migration_test.go: 验证数据目录从 hwshare 迁移到 Lumferry。

package main

import (
	"os"
	"path/filepath"
	"testing"
)

func writeTestFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestMigrateLegacyDataDir(t *testing.T) {
	base := t.TempDir()
	oldDir := filepath.Join(base, legacyDataDirName)
	newDir := filepath.Join(base, dataDirName)
	writeTestFile(t, filepath.Join(oldDir, "config.json"), `{"accent":"#0ad6ff"}`)
	writeTestFile(t, filepath.Join(oldDir, "background.jpg"), "jpg")
	writeTestFile(t, filepath.Join(oldDir, "huawei", "identity.pem"), "identity")
	writeTestFile(t, filepath.Join(oldDir, "localsend", "cert.pem"), "cert")
	writeTestFile(t, filepath.Join(oldDir, "tools", "helper.bin"), "tool")
	// 以下运行态与缓存文件不应被复制。
	writeTestFile(t, filepath.Join(oldDir, "run", "service.json"), "{}")
	writeTestFile(t, filepath.Join(oldDir, "logs", "incoming.log"), "log")
	writeTestFile(t, filepath.Join(oldDir, "webview2", "cache.bin"), "cache")
	writeTestFile(t, filepath.Join(oldDir, "update", "staged.json"), "{}")

	migrateLegacyDataDir(base)

	for _, rel := range []string{
		"config.json",
		"background.jpg",
		filepath.Join("huawei", "identity.pem"),
		filepath.Join("localsend", "cert.pem"),
		filepath.Join("tools", "helper.bin"),
	} {
		if _, err := os.Stat(filepath.Join(newDir, rel)); err != nil {
			t.Fatalf("应迁移 %s: %v", rel, err)
		}
	}
	for _, rel := range []string{
		filepath.Join("run", "service.json"),
		filepath.Join("logs", "incoming.log"),
		filepath.Join("webview2", "cache.bin"),
		filepath.Join("update", "staged.json"),
	} {
		if _, err := os.Stat(filepath.Join(newDir, rel)); !os.IsNotExist(err) {
			t.Fatalf("不应迁移运行态文件 %s (err=%v)", rel, err)
		}
	}
	if _, err := os.Stat(filepath.Join(oldDir, "config.json")); err != nil {
		t.Fatalf("旧目录应保留不删除: %v", err)
	}

	// 新目录已有同名文件时不得覆盖用户的新设置。
	writeTestFile(t, filepath.Join(newDir, "config.json"), `{"accent":"#ff6600"}`)
	migrateLegacyDataDir(base)
	got, err := os.ReadFile(filepath.Join(newDir, "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != `{"accent":"#ff6600"}` {
		t.Fatalf("不应覆盖新目录已有文件，得到 %q", got)
	}
}

func TestHwshareDataDirUsesLumferry(t *testing.T) {
	base := t.TempDir()
	t.Setenv("LOCALAPPDATA", base)
	got := hwshareDataDir()
	want := filepath.Join(base, dataDirName)
	if got != want {
		t.Fatalf("hwshareDataDir() = %q, want %q", got, want)
	}
}
