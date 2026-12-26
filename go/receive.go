// SPDX-License-Identifier: GPL-3.0-only
//
// Ported from nekodrop-huaweishare/src/receive.rs (GPL-3.0-only).
// One incoming transfer.
package main

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
	"net"
	"os"
	"sync"
	"time"
)

const (
	rxPortStart = 38790
	rxPortEnd   = 38820
	rxSilence   = 30 * time.Second
)

// listenTCP takes the first free port of the range the firewall opens.
func listenTCP(local string) (net.Listener, error) {
	ip := net.ParseIP(local).To4()
	var last error = bad("no free DFile port")
	for port := rxPortStart; port <= rxPortEnd; port++ {
		ln, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: ip, Port: port})
		if err == nil {
			return ln, nil
		}
		last = err
	}
	return nil, last
}

type rxKind int

const (
	rxControl rxKind = iota
	rxBytesOpen
	rxBytesMsg
	rxFileOpen
	rxFileFrame
	rxLost
)

type rxInput struct {
	kind    rxKind
	frame   *softbusFrame
	dframe  *dfileFrame
	conn    net.Conn
	header  softbusHeader
	key     [32]byte
	err     error
	channel string
}

func sendInput(tx chan<- rxInput, done <-chan struct{}, v rxInput) bool {
	select {
	case tx <- v:
		return true
	case <-done:
		return false
	}
}

type rxJob struct {
	me     *Identity
	name   string
	local  string
	phone  string
	folder string
}

func (j *rxJob) localIP() net.IP { return net.ParseIP(j.local).To4() }

// receiveOne runs one incoming transfer on an accepted control connection.
// A nil slice with a nil error means declined or cancelled.
func receiveOne(job *rxJob, conn *net.TCPConn, stop <-chan struct{}, ask func(count int, total uint64) bool, progress func(done, total uint64)) ([]string, error) {
	_ = conn.SetNoDelay(true)
	timer := time.AfterFunc(24*time.Second, func() { _ = conn.Close() })
	sess, offer, err := hsAccept(conn, job.me)
	timer.Stop()
	if err != nil {
		_ = conn.Close()
		return nil, err
	}
	_ = conn.SetDeadline(time.Time{})
	defer conn.Close()

	inputs := make(chan rxInput, 64)
	done := make(chan struct{})
	defer close(done)
	go readControlLoop(conn, inputs, done)

	var closers []io.Closer
	defer func() {
		for _, c := range closers {
			_ = c.Close()
		}
	}()

	needed := offer.total + (16 << 20)
	fits := true
	if free, ok := freeSpace(job.folder); ok && free <= needed {
		fits = false
		fmt.Fprintln(os.Stderr, "华为分享：磁盘空间不足，无法接收本次传输")
	}
	accepted := false
	if fits {
		if ask == nil {
			accepted = true
		} else {
			askCh := make(chan bool, 1)
			go func() { askCh <- ask(offer.count, offer.total) }()
		waiting:
			for {
				select {
				case yes := <-askCh:
					accepted = yes
					break waiting
				case <-stop:
					break waiting
				case in := <-inputs:
					switch in.kind {
					case rxControl:
						if in.frame.header.module == 9 {
							if body, err := sess.openMessage(in.frame.payload); err == nil && refused(body) {
								return nil, nil
							}
						}
					case rxLost:
						if in.channel == "control" {
							return nil, nil
						}
					}
				}
			}
		}
	}
	if !accepted {
		_ = writeAll(conn, sess.app(word(1, "user_reject"), 5), 10*time.Second)
		return nil, nil
	}
	if err := writeAll(conn, sess.app(word(1, "user_confirm"), 0), 10*time.Second); err != nil {
		return nil, err
	}
	tr := &rxTransfer{
		job:      job,
		session:  sess,
		conn:     conn,
		inputs:   inputs,
		offer:    offer,
		done:     done,
		closers:  &closers,
		progress: progress,
	}
	started := time.Now()
	stored, err := tr.run(stop)
	elapsed := time.Since(started)
	var got uint64
	if tr.receiver != nil {
		got = tr.receiver.received
	}
	diagTransfer(job.phone, got, offer.total, elapsed, err, tr.pctBytes, tr.pctCtl, tr.pctFailed, tr.bytesLost, tr.bytesBroken)
	if err != nil || stored == nil {
		if wErr := writeAll(conn, sess.app(word(4, "receiverCancel"), 100), 5*time.Second); wErr == nil {
			select {
			case in := <-inputs:
				if in.kind == rxControl || (in.kind == rxLost && in.channel == "control") {
				}
			case <-time.After(3 * time.Second):
			}
		}
		if tr.receiver != nil {
			tr.receiver.discard()
		}
	}
	return stored, err
}

func readControlLoop(conn net.Conn, tx chan<- rxInput, done <-chan struct{}) {
	for {
		frame, err := readFrame(conn, 0, nil)
		if err != nil {
			sendInput(tx, done, rxInput{kind: rxLost, channel: "control", err: err})
			return
		}
		if !sendInput(tx, done, rxInput{kind: rxControl, frame: frame}) {
			return
		}
	}
}

type rxTransfer struct {
	job      *rxJob
	session  *session
	conn     *net.TCPConn
	inputs   chan rxInput
	offer    *fileOffer
	done     chan struct{}
	closers  *[]io.Closer
	progress func(done, total uint64)

	bytesConn   net.Conn
	bytesKey    [32]byte
	bytesSeq    uint32
	hasBytes    bool
	bytesBroken bool // 进度回传：字节通道写失败后只走控制通道
	bytesLost   bool // 手机提前关闭了预览字节通道
	fileConn    net.Conn
	receiver    *dfileReceiver
	previewDone bool
	metaSent    bool

	// 手机端进度回传（dfileRecvPercent#）：接收热循环只登记最新百分比，
	// 实际加密/写帧由独立 goroutine 完成，绝不阻塞文件数据接收。
	ctrlMu    sync.Mutex // 串行化控制通道写入（主循环回复 + 进度帧）
	pctMu     sync.Mutex
	pctValue  float64
	pctDirty  bool
	pctForce  bool
	pctWake   chan struct{}
	lastPct   time.Time
	pctBytes  int
	pctCtl    int
	pctFailed int
	pctStop   chan struct{}
	pctDone   chan struct{}
}

// requestPercent 由接收主循环调用：只记录最新进度（非阻塞）。
func (t *rxTransfer) requestPercent(force bool) {
	if !t.previewDone || !t.hasBytes || t.bytesConn == nil {
		return
	}
	total := t.offer.total
	if total == 0 {
		total = 1
	}
	var got uint64
	if t.receiver != nil {
		got = t.receiver.received
	}
	pct := float64(got) * 100 / float64(total)
	if pct > 100 {
		pct = 100
	}
	t.pctMu.Lock()
	t.pctValue = pct
	t.pctDirty = true
	if force {
		t.pctForce = true
	}
	t.pctMu.Unlock()
	if t.pctWake != nil {
		select {
		case t.pctWake <- struct{}{}:
		default:
		}
	}
}

// startPercentLoop 在收到文件预览并回 previewOK 之后启动。
func (t *rxTransfer) startPercentLoop() {
	if t.pctStop != nil {
		return
	}
	t.pctStop = make(chan struct{})
	t.pctDone = make(chan struct{})
	t.pctWake = make(chan struct{}, 1)
	go t.percentLoop(t.pctStop, t.pctDone)
}

func (t *rxTransfer) stopPercentLoop() {
	if t.pctStop == nil {
		return
	}
	close(t.pctStop)
	<-t.pctDone
	t.pctStop = nil
}

func (t *rxTransfer) percentLoop(stop <-chan struct{}, done chan<- struct{}) {
	defer close(done)
	tick := time.NewTicker(250 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-stop:
			t.flushPercent(true) // 完成/结束时补发最终进度
			return
		case <-t.pctWake:
			t.flushPercent(false)
		case <-tick.C:
			t.flushPercent(false)
		}
	}
}

// flushPercent 最多约每 800ms 发一次（force 立即发），同时走字节通道与
// 控制通道 module 9：不同鸿蒙版本的发送端可能只监听其中一条。
func (t *rxTransfer) flushPercent(force bool) {
	now := time.Now()
	t.pctMu.Lock()
	if !t.pctDirty {
		t.pctMu.Unlock()
		return
	}
	if !force && !t.pctForce && !t.lastPct.IsZero() && now.Sub(t.lastPct) < 800*time.Millisecond {
		t.pctMu.Unlock()
		return
	}
	pct := t.pctValue
	t.pctDirty = false
	t.pctForce = false
	t.lastPct = now
	t.pctMu.Unlock()

	text := fmt.Sprintf("dfileRecvPercent#%.6f", pct)
	body := tlv(1, tlv(9, []byte(text)))

	if !t.bytesBroken && t.bytesConn != nil {
		if t.bytesSeq == 0 {
			t.bytesSeq = 1
		}
		frame := bytesFrameSeq(&t.bytesKey, t.bytesSeq, t.session.message(body))
		t.bytesSeq++
		if err := writeAll(t.bytesConn, frame, 800*time.Millisecond); err != nil {
			// 预览字节通道可能被手机提前关闭；进度失败不影响文件接收。
			t.bytesBroken = true
		} else {
			t.pctBytes++
		}
	}
	// 控制通道：module 9 加密信封，手机接收端回传给电脑也用这条路径。
	if err := t.writeControl(t.session.app(body, 0), 900*time.Millisecond); err != nil {
		t.pctFailed++
	} else {
		t.pctCtl++
	}
}

// writeControl 串行写入控制连接，避免进度帧和主循环回复互相穿插。
func (t *rxTransfer) writeControl(frame []byte, timeout time.Duration) error {
	t.ctrlMu.Lock()
	defer t.ctrlMu.Unlock()
	return writeAll(t.conn, frame, timeout)
}

func (t *rxTransfer) run(stop <-chan struct{}) ([]string, error) {
	silence := time.NewTimer(rxSilence)
	defer silence.Stop()
	defer t.stopPercentLoop()
	lastBeat := time.Now()
	for {
		select {
		case <-stop:
			return nil, nil
		case <-silence.C:
			return nil, bad("the phone went silent")
		case in := <-t.inputs:
			// A large DFile stream delivers thousands of frames: stop/reset a
			// timer for each one is pure overhead, refresh at most twice a second.
			if in.kind != rxFileFrame || time.Since(lastBeat) >= 500*time.Millisecond {
				if !silence.Stop() {
					select {
					case <-silence.C:
					default:
					}
				}
				silence.Reset(rxSilence)
				lastBeat = time.Now()
			}
			switch in.kind {
			case rxControl:
				if in.frame.header.module == 9 {
					body, err := t.session.openMessage(in.frame.payload)
					if err != nil {
						return nil, err
					}
					if refused(body) {
						return nil, nil
					}
					if err := t.command(body); err != nil {
						return nil, err
					}
				} else if err := t.channel(in.frame); err != nil {
					return nil, err
				}
			case rxBytesOpen:
				reply := object(map[string]any{
					"CODE": 1, "API_VERSION": 2, "MTU_SIZE": previewMTU,
					"DEVICE_ID": t.job.me.nodeID(), "PKG_NAME": pkgName,
					"TRANS_CAPABILITY": 0, "AUTH_STATE": "",
				})
				header := in.header
				header.flags |= 1
				if err := writeAll(in.conn, t.session.inner(header, reply), 10*time.Second); err != nil {
					return nil, err
				}
				t.bytesConn, t.bytesKey, t.hasBytes = in.conn, in.key, true
			case rxBytesMsg:
				body, err := t.session.openMessage(in.frame.payload)
				if err != nil {
					return nil, err
				}
				if refused(body) {
					return nil, nil
				}
				// Names and thumbnails are only advice: DFile names the files.
				fields, err := tlvs(body)
				if err != nil {
					return nil, err
				}
				if fieldPresent(fields, 8) && !t.previewDone {
					t.previewDone = true
					reply := t.session.message(word(8, "previewOK"))
					if t.hasBytes {
						if err := writeAll(t.bytesConn, bytesFrame(&t.bytesKey, reply), 10*time.Second); err != nil {
							return nil, err
						}
					}
					t.startPercentLoop()
					t.requestPercent(true)
				}
			case rxFileOpen:
				t.fileConn = in.conn
			case rxFileFrame:
				if t.receiver == nil {
					putDFileFrame(in.dframe)
					return nil, bad("no file key")
				}
				before := t.receiver.received
				var out []byte
				stored, finished, err := t.receiver.handle(in.dframe, t.previewDone, t.job.folder, &out)
				putDFileFrame(in.dframe)
				if err != nil {
					return nil, err
				}
				if t.receiver.received != before && t.progress != nil {
					t.progress(t.receiver.received, t.offer.total)
				}
				t.requestPercent(false)
				if len(out) > 0 && t.fileConn != nil {
					if err := writeAll(t.fileConn, out, 30*time.Second); err != nil {
						return nil, err
					}
				}
				if finished {
					t.requestPercent(true)
					return stored, nil
				}
			case rxLost:
				// Pictures close their preview channel before the files are through.
				if in.channel == "bytes" && t.previewDone {
					t.bytesLost = true
					continue
				}
				if in.err != nil {
					return nil, bad("%s channel: %v", in.channel, in.err)
				}
				return nil, bad("%s channel closed", in.channel)
			}
		}
	}
}

func (t *rxTransfer) command(body []byte) error {
	phone := t.job.phone
	local := t.job.local
	fields, err := tlvs(body)
	if err != nil {
		return err
	}
	for _, f := range fields {
		var reply []byte
		switch f.tag {
		case 4:
			sub, err := tlvs(f.value)
			if err != nil {
				return err
			}
			address := fieldOf(sub, 4)
			if len(address) > 0 && string(address) != phone {
				return bad("the phone asks for another network")
			}
			var inner []byte
			inner = append(inner, tlv(1, nil)...)
			inner = append(inner, tlv(2, nil)...)
			inner = append(inner, tlv(3, []byte("true"))...)
			inner = append(inner, tlv(4, []byte(local))...)
			reply = tlv(5, inner)
		case 10:
			sub, err := tlvs(f.value)
			if err != nil {
				return err
			}
			if !bytes.Equal(fieldOf(sub, 1), []byte(phone)) {
				return bad("the phone moved to another address")
			}
			reply = logical(t.job.localIP())
		default:
			continue
		}
		if err := t.writeControl(t.session.app(reply, 0), 10*time.Second); err != nil {
			return err
		}
		if f.tag == 10 && t.offer.desktopSender {
			if err := t.sendMeta(); err != nil {
				return err
			}
		}
	}
	return nil
}

func (t *rxTransfer) reply(header softbusHeader, plain []byte) error {
	return t.writeControl(t.session.channel(header, plain, 0), 10*time.Second)
}

func (t *rxTransfer) sendMeta() error {
	if t.metaSent {
		return nil
	}
	info := softbusHeader{magic: metaInfoMagic, module: 5, sequence: 0}
	mine := metaJSON(t.job.name, t.job.me.nodeID())
	if err := t.reply(info, mine); err != nil {
		return err
	}
	t.metaSent = true
	return nil
}

func (t *rxTransfer) channel(frame *softbusFrame) error {
	header, plain, err := t.session.openInner(frame.payload)
	if err != nil {
		return err
	}
	answer := header
	answer.flags = 1
	phone := t.job.phone
	local := t.job.local
	switch {
	case header.magic == metaInfoMagic:
		// HarmonyOS phones send metadata first. Do not send ours twice.
		if _, err := parseJSONObject(plain); err != nil {
			return err
		}
		ack := softbusHeader{magic: metaAckMagic, module: 5, sequence: header.sequence}
		if err := t.sendMeta(); err != nil {
			return err
		}
		return t.reply(ack, []byte(metaAckText))
	case header.magic == metaAckMagic && string(plain) == metaAckText:
		return nil
	case header.magic == channelMagic && header.module == 16 && header.flags == 0:
		value, err := parseJSONObject(plain)
		if err != nil {
			return err
		}
		code, _ := jsonInt(value["CODE"])
		ip, _ := jsonStr(value["P2P_IP"])
		if code != 3 || ip != phone || t.hasBytes {
			return bad("unexpected byte channel request")
		}
		ln, err := listenTCP(local)
		if err != nil {
			return err
		}
		*t.closers = append(*t.closers, ln)
		port := ln.Addr().(*net.TCPAddr).Port
		sess := t.session
		go func() {
			if err := readByteChannel(ln, phone, sess, t.inputs, t.done); err != nil {
				sendInput(t.inputs, t.done, rxInput{kind: rxLost, channel: "bytes", err: err})
			}
		}()
		return t.reply(answer, verifyLan(t.job.localIP(), port))
	case header.magic == channelMagic && header.module == 17 && header.flags == 0:
		value, err := parseJSONObject(plain)
		if err != nil {
			return err
		}
		code, _ := jsonInt(value["CODE"])
		ip, _ := jsonStr(value["MY_IP"])
		bus, _ := jsonStr(value["BUS_NAME"])
		bt, _ := jsonInt(value["BUSINESS_TYPE"])
		if code != 1538 || ip != phone || bus != "IShareReceiverFileSession" || bt != 3 || t.receiver != nil {
			return bad("unexpected file channel request")
		}
		key, err := channelKeyFromValue(value)
		if err != nil {
			return err
		}
		t.receiver = newDFileReceiver(key, t.offer.count, t.offer.total)
		ln, err := listenTCP(local)
		if err != nil {
			return err
		}
		*t.closers = append(*t.closers, ln)
		port := ln.Addr().(*net.TCPAddr).Port
		go func() {
			if err := readFileChannel(ln, phone, t.inputs, t.done); err != nil {
				sendInput(t.inputs, t.done, rxInput{kind: rxLost, channel: "file", err: err})
			}
		}()
		reply := object(map[string]any{
			"MY_CHANNEL_ID": 1, "P2P_PORT": port, "MY_IP": local,
			"CODE": 1538, "STREAM_TYPE": 255, "PKG_NAME": pkgName, "BUSINESS_TYPE": 3,
			"API_VERSION": 0, "TRANS_CAPABILITY": 0, "UDP_CHANNEL_CAPABILITY": 0,
		})
		return t.reply(answer, reply)
	default:
		return bad("unexpected channel message")
	}
}

// acceptFrom waits for the phone of this transfer to connect; others are dropped.
func acceptFrom(listener net.Listener, phone string) (net.Conn, error) {
	for {
		conn, err := listener.Accept()
		if err != nil {
			return nil, err
		}
		if tc, ok := conn.(*net.TCPConn); ok {
			_ = tc.SetNoDelay(true)
		}
		host, _, splitErr := net.SplitHostPort(conn.RemoteAddr().String())
		if splitErr == nil && host == phone {
			return conn, nil
		}
		_ = conn.Close()
	}
}

// watchClose closes conn when the transfer ends, so blocked reads return.
func watchClose(conn net.Conn, done <-chan struct{}) func() {
	stop := make(chan struct{})
	go func() {
		select {
		case <-done:
			_ = conn.Close()
		case <-stop:
		}
	}()
	return func() { close(stop) }
}

func readByteChannel(listener net.Listener, phone string, sess *session, tx chan<- rxInput, done <-chan struct{}) error {
	conn, err := acceptFrom(listener, phone)
	if err != nil {
		return err
	}
	defer conn.Close()
	unwatch := watchClose(conn, done)
	defer unwatch()

	frame, err := readFrame(conn, 4*time.Second, conn.SetReadDeadline)
	if err != nil {
		return err
	}
	plain, err := open12(&sess.key, frame.payload)
	if err != nil {
		return err
	}
	value, err := parseJSONObject(plain)
	if err != nil {
		return err
	}
	header := frame.header
	asks := header.magic == softbusMagic && header.module == 6 && (header.flags == 0x90 || header.flags == 0x94)
	code, _ := jsonInt(value["CODE"])
	bus, _ := jsonStr(value["BUS_NAME"])
	if !asks || code != 1 || bus != "IShareReceiverBytesSession" {
		return bad("unsupported request")
	}
	key, err := channelKeyFromValue(value)
	if err != nil {
		return err
	}
	if !sendInput(tx, done, rxInput{kind: rxBytesOpen, conn: conn, header: header, key: key}) {
		return nil
	}
	for {
		message, err := readBytesFrame(conn, &key, nil, 0)
		if err != nil {
			return err
		}
		if !sendInput(tx, done, rxInput{kind: rxBytesMsg, frame: &softbusFrame{payload: message}}) {
			return nil
		}
	}
}

func readFileChannel(listener net.Listener, phone string, tx chan<- rxInput, done <-chan struct{}) error {
	conn, err := acceptFrom(listener, phone)
	if err != nil {
		return err
	}
	defer conn.Close()
	unwatch := watchClose(conn, done)
	defer unwatch()

	if !sendInput(tx, done, rxInput{kind: rxFileOpen, conn: conn}) {
		return nil
	}
	if tc, ok := conn.(*net.TCPConn); ok {
		_ = tc.SetNoDelay(true)
		_ = tc.SetReadBuffer(4 << 20)
	}
	reader := bufio.NewReaderSize(conn, 256<<10)
	for {
		frame, err := readDFileFramePooled(reader)
		if err != nil {
			return err
		}
		if !sendInput(tx, done, rxInput{kind: rxFileFrame, dframe: frame}) {
			putDFileFrame(frame)
			return nil
		}
	}
}
