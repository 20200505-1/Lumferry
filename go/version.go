// SPDX-License-Identifier: GPL-3.0-only
//
// version.go: 单一版本与发布渠道常量。修改版本时只改这里，并同步
// notes/tools/verinfo/main.go 里的 PE 文件版本号（0.1.11.0）。

package main

const (
	appDisplayName = "光埠快传"
	appEnglishName = "Lumferry"
	appVersion     = "0.1.11"
	appVersionCode = 1011
	appLicenseSPDX = "GPL-3.0-only"

	appGithubOwner = "20200505-1"
	appGithubRepo  = "Lumferry"
	appGithubURL   = "https://github.com/20200505-1/Lumferry"
	appReleasesURL = "https://github.com/20200505-1/Lumferry/releases"
	appIssuesURL   = "https://github.com/20200505-1/Lumferry/issues"
	appPagesURL    = "https://20200505-1.github.io/Lumferry/"
	// Gitee 镜像仓库：关于页展示入口，更新检查把它作为国内兜底清单源。
	appGiteeURL = "https://gitee.com/MrZhaoik/Lumferry"
)

// updateManifestURLs 按顺序尝试更新清单；任一成功即停止。
// 全部为公开静态文件，不经过任何中转服务，也不携带设备或用户信息。
func updateManifestURLs() []string {
	if custom := updateURLOverride(); custom != "" {
		return []string{custom}
	}
	urls := []string{
		"https://raw.githubusercontent.com/" + appGithubOwner + "/" + appGithubRepo + "/main/latest.json",
		appPagesURL + "latest.json",
	}
	if appGiteeURL != "" {
		urls = append(urls, appGiteeURL+"/raw/main/latest.json")
	}
	return urls
}
