// SPDX-License-Identifier: GPL-3.0-only
//
// appsend.go: 电脑端向「已配对手机 App」发送文件。
// 手机正在协同（/ws/app 会话在线）时直接复用加密会话推送；手机不在线时先登记发送任务，
// 再通过 UDP 53321 发出 purpose=files 的邀请包，手机凭已保存令牌回连 /ws/transfer
// （不录屏、不建立投屏会话），电脑端在端到端加密通道里把文件发过去，手机保存到「下载/Lumferry」。
package main

import (
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

type appFileJobFile struct {
	Path string
	Name string
	Size int64
}

type appFileJob struct {
	ID       string
	DeviceID string
	Files    []appFileJobFile
	Done     chan struct{}
	// Started 在手机点「接收」并回连 /ws/transfer 认证通过后关闭：
	// 电脑端只用它限制“等待手机确认”的时长，真正开始传输后不再按确认超时打断大文件。
	Started   chan struct{}
	startOnce sync.Once

	mu       sync.Mutex
	Sent     int
	Error    string
	Canceled bool
	finished bool
}

func (j *appFileJob) markStarted() {
	j.startOnce.Do(func() { close(j.Started) })
}

func (j *appFileJob) complete(sent int, errMsg string) {
	j.mu.Lock()
	if j.finished {
		j.mu.Unlock()
		return
	}
	j.finished = true
	j.Sent = sent
	j.Error = errMsg
	j.mu.Unlock()
	close(j.Done)
}

func (j *appFileJob) canceled() bool {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.Canceled
}

// registerAppFileJob 登记一个只对应单台设备的发送任务；同一设备已有待处理任务时返回 nil。
func (m *mirrorManager) registerAppFileJob(deviceID string, files []appFileJobFile) *appFileJob {
	job := &appFileJob{
		ID:       fmt.Sprintf("j%d", time.Now().UnixNano()),
		DeviceID: deviceID,
		Files:    files,
		Done:     make(chan struct{}),
		Started:  make(chan struct{}),
	}
	m.fileJobsMu.Lock()
	defer m.fileJobsMu.Unlock()
	if m.fileJobs == nil {
		m.fileJobs = map[string]*appFileJob{}
	}
	for _, j := range m.fileJobs {
		if j != nil && j.DeviceID == deviceID {
			return nil
		}
	}
	m.fileJobs[job.ID] = job
	return job
}

func (m *mirrorManager) removeAppFileJob(id string) {
	m.fileJobsMu.Lock()
	defer m.fileJobsMu.Unlock()
	if j := m.fileJobs[id]; j != nil {
		j.mu.Lock()
		if !j.finished {
			j.Canceled = true
		}
		j.mu.Unlock()
		delete(m.fileJobs, id)
	}
}

func (m *mirrorManager) takeAppFileJob(deviceID string) *appFileJob {
	m.fileJobsMu.Lock()
	defer m.fileJobsMu.Unlock()
	for id, j := range m.fileJobs {
		if j != nil && j.DeviceID == deviceID {
			delete(m.fileJobs, id)
			return j
		}
	}
	return nil
}

// dispatchAppFileJob 在手机回连 /ws/transfer 并认证通过后调用：把待发文件经 E2EE 通道送出。
func (m *mirrorManager) dispatchAppFileJob(deviceID string, ac *appCollabConn) {
	if m == nil || ac == nil || strings.TrimSpace(deviceID) == "" {
		return
	}
	job := m.takeAppFileJob(deviceID)
	if job == nil {
		return
	}
	job.markStarted()
	go func() {
		sent := 0
		errMsg := ""
		for _, it := range job.Files {
			if job.canceled() {
				errMsg = "电脑端已取消发送"
				break
			}
			f, err := os.Open(it.Path)
			if err != nil {
				errMsg = fmt.Sprintf("打开文件失败：%v", err)
				break
			}
			_, serr := ac.sendFile(it.Name, it.Size, f)
			_ = f.Close()
			if serr != nil {
				errMsg = serr.Error()
				break
			}
			sent++
		}
		job.complete(sent, errMsg)
		if errMsg == "" {
			_ = ac.sendJSON(map[string]any{"t": "files-done", "count": sent})
		} else {
			_ = ac.sendJSON(map[string]any{"t": "files-error", "error": errMsg})
		}
	}()
}

// handleAppSend 处理从首页「拖文件到圆球」或右侧发送台向已配对手机发文件的请求。
// 请求：{"id":"<手机 deviceId>","files":["C:\\path\\a.apk", ...]}
func (m *mirrorManager) handleAppSend(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		ID    string   `json:"id"`
		Files []string `json:"files"`
	}
	if err := readJSON(r, &req); err != nil {
		writeAPIError(w, err)
		return
	}
	id := strings.TrimSpace(req.ID)
	if m == nil || m.pairs == nil || id == "" {
		writeAPIError(w, errors.New("缺少已配对设备 ID"))
		return
	}
	dev, ok := m.pairs.getDevice(id)
	if !ok {
		writeAPIError(w, errors.New("设备未配对或已解除配对"))
		return
	}
	seen := map[string]bool{}
	files := make([]appFileJobFile, 0, len(req.Files))
	var totalBytes int64
	for _, raw := range req.Files {
		p := strings.TrimSpace(raw)
		if p == "" || seen[p] {
			continue
		}
		st, err := os.Stat(p)
		if err != nil || st.IsDir() {
			writeAPIError(w, fmt.Errorf("找不到要发送的文件：%s", filepath.Base(p)))
			return
		}
		seen[p] = true
		totalBytes += st.Size()
		files = append(files, appFileJobFile{Path: p, Name: filepath.Base(p), Size: st.Size()})
	}
	if len(files) == 0 {
		writeAPIError(w, errors.New("请选择要发送的文件"))
		return
	}
	if len(files) > 64 {
		writeAPIError(w, errors.New("一次最多发送 64 个文件"))
		return
	}

	name := dev.Name
	if strings.TrimSpace(name) == "" {
		name = "手机"
	}

	// 1) 手机正在协同：直接通过现有 /ws/app 端到端加密会话发送。
	if s := m.current(); s != nil && s.app != nil && s.app.deviceID == id {
		for _, it := range files {
			f, err := os.Open(it.Path)
			if err != nil {
				writeAPIError(w, fmt.Errorf("打开文件失败：%v", err))
				return
			}
			_, serr := s.app.sendFile(it.Name, it.Size, f)
			_ = f.Close()
			if serr != nil {
				writeAPIError(w, errors.New("发送到手机失败："+serr.Error()))
				return
			}
		}
		writeAPIOK(w, map[string]any{"count": len(files), "name": name, "via": "collab"})
		return
	}

	// 2) 手机不在协同：登记任务并发送文件邀请，等待手机回连 /ws/transfer。
	if m.appCollab == nil {
		writeAPIError(w, errors.New("应用协同服务未启动"))
		return
	}
	job := m.registerAppFileJob(id, files)
	if job == nil {
		writeAPIError(w, errors.New("正在向这台手机发送文件，请稍候"))
		return
	}
	sent := m.appCollab.sendInviteExtra(dev, "/ws/transfer", map[string]any{
		"purpose": "files", "job": job.ID, "count": len(files), "bytes": totalBytes,
	})
	// 等待手机确认接收（最多 120 秒）；手机点「接收」回连 /ws/transfer 后 Started 关闭，
	// 此后只等传输完成，不再按确认超时打断大文件；手机点「忽略」会调用 /api/app/decline 立即结束等待。
	acceptTimer := time.NewTimer(120 * time.Second)
	defer acceptTimer.Stop()
	select {
	case <-job.Started:
	case <-job.Done:
		// 任务在开始前就结束（例如手机忽略或任务被移除），走下面统一返回。
	case <-acceptTimer.C:
		m.removeAppFileJob(job.ID)
		writeAPIError(w, errors.New("手机未确认接收文件：请在手机光埠快传弹窗中点「接收」，并确认手机端已升级到最新版且与电脑在同一 Wi-Fi"))
		return
	case <-r.Context().Done():
		m.removeAppFileJob(job.ID)
		return
	}
	select {
	case <-job.Done:
		job.mu.Lock()
		n, errMsg := job.Sent, job.Error
		job.mu.Unlock()
		if errMsg != "" {
			if errMsg == "手机已忽略本次接收" {
				writeAPIError(w, errors.New(errMsg))
				return
			}
			writeAPIError(w, errors.New("发送到手机失败："+errMsg))
			return
		}
		writeAPIOK(w, map[string]any{"count": n, "name": name, "via": "invite", "invited": sent, "bytes": totalBytes})
	case <-r.Context().Done():
		m.removeAppFileJob(job.ID)
	}
}

// handleAppDecline 处理手机端在接收弹窗点「忽略」：按邀请里的 job 找到待发任务并立即结束等待，
// 电脑端发送请求马上返回“手机已忽略本次接收”，不用干等确认超时。
func (m *mirrorManager) handleAppDecline(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		Job string `json:"job"`
	}
	if err := readJSON(r, &req); err != nil {
		writeAPIError(w, err)
		return
	}
	jobID := strings.TrimSpace(req.Job)
	if jobID == "" || m == nil {
		writeAPIError(w, errors.New("缺少发送任务标识"))
		return
	}
	m.fileJobsMu.Lock()
	j := m.fileJobs[jobID]
	if j != nil {
		delete(m.fileJobs, jobID)
	}
	m.fileJobsMu.Unlock()
	if j == nil {
		writeAPIOK(w, map[string]any{"ignored": true})
		return
	}
	j.complete(0, "手机已忽略本次接收")
	writeAPIOK(w, map[string]any{"ignored": true})
}
