// SPDX-License-Identifier: GPL-3.0-only
//
// Ported from nekodrop-huaweishare/src/send.rs (GPL-3.0-only).
// One outgoing transfer.
package main

import (
	"bufio"
	"bytes"
	"encoding/base64"
	"fmt"
	"net"
	"os"
	"time"
)

type Sent int

const (
	SentDelivered Sent = iota
	SentDeclined
	SentCancelled
)

func (s Sent) String() string {
	switch s {
	case SentDelivered:
		return "已送达"
	case SentDeclined:
		return "已被对方拒绝"
	default:
		return "已取消"
	}
}

type sendJob struct {
	me     *Identity
	name   string
	local  net.IP
	toIP   net.IP
	toPort int
	files  []Outgoing
	report func(uint64)
}

func (j *sendJob) phone() string { return j.toIP.String() }

func (j *sendJob) dial(port int) (net.Conn, error) {
	d := net.Dialer{LocalAddr: &net.TCPAddr{IP: j.local}, Timeout: 3 * time.Second}
	conn, err := d.Dial("tcp4", net.JoinHostPort(j.phone(), itoa(port)))
	if err != nil {
		return nil, bad("无法连接端口 %d: %v", port, err)
	}
	if tc, ok := conn.(*net.TCPConn); ok {
		_ = tc.SetNoDelay(true)
	}
	return conn, nil
}

func randomU64() uint64 {
	b := randomBytes(8)
	return uint64(b[0])<<56 | uint64(b[1])<<48 | uint64(b[2])<<40 | uint64(b[3])<<32 |
		uint64(b[4])<<24 | uint64(b[5])<<16 | uint64(b[6])<<8 | uint64(b[7])
}

type sbResult struct {
	frame *softbusFrame
	err   error
}

type sendProgress struct {
	accepted bool
	step     string
}

func sendOnce(job *sendJob, stop <-chan struct{}, report func(uint64)) (Sent, error) {
	job.report = report
	conn, err := job.dial(job.toPort)
	if err != nil {
		return SentCancelled, err
	}
	tc, _ := conn.(*net.TCPConn)
	defer conn.Close()
	br := bufio.NewReaderSize(conn, 256<<10)

	type hsRes struct {
		sess *session
		err  error
	}
	hsCh := make(chan hsRes, 1)
	go func() {
		s, err := hsConnect(conn, job.me)
		hsCh <- hsRes{s, err}
	}()
	var sess *session
	select {
	case r := <-hsCh:
		if r.err != nil {
			return SentCancelled, r.err
		}
		sess = r.sess
	case <-stop:
		_ = conn.Close()
		return SentCancelled, nil
	}

	offer := sess.app(buildOffer(job.files, job.name), 5)
	if err := writeAll(conn, offer, 30*time.Second); err != nil {
		return SentCancelled, err
	}
	prog := &sendProgress{step: "offer sent"}
	done := make(chan struct{})
	defer close(done)
	go func() {
		select {
		case <-stop:
			_ = conn.Close()
		case <-done:
		}
	}()
	sent, err := exchange(job, tc, br, sess, prog, stop)
	select {
	case <-stop:
		return SentCancelled, nil
	default:
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "华为分享发送停在这一步: %s (%v)\n", prog.step, err)
	}
	if (err != nil || sent != SentDelivered) && prog.accepted {
		cancel := sess.app(word(2, "senderCancel"), 100)
		_ = writeAll(conn, cancel, 5*time.Second)
	}
	return sent, err
}

func exchange(job *sendJob, conn *net.TCPConn, br *bufio.Reader, sess *session, prog *sendProgress, stop <-chan struct{}) (Sent, error) {
	deadline := time.Now().Add(60 * time.Second)
	local := job.local.String()
	phone := job.phone()
	last := uint64(5)
	next := func() uint64 { last++; return last }
	channelHeader := func(module uint32) softbusHeader {
		return softbusHeader{magic: channelMagic, module: module, sequence: randomU64()}
	}
	frameCh := make(chan sbResult, 16)
	go func() {
		for {
			frame, err := readFrame(br, 60*time.Second, conn.SetReadDeadline)
			if err != nil {
				frameCh <- sbResult{err: err}
				return
			}
			frameCh <- sbResult{frame: frame}
		}
	}()

	networkAsked, lanSent, portAsked, metaSent := false, false, false, false
	haveBytes := false
	var bytesConn net.Conn
	var bytesKey [32]byte
	fileKey := randomKey()
	mine := metaJSON(job.name, job.me.nodeID())

	var quiet *time.Timer
	var quietC <-chan time.Time
	stopQuiet := func() {
		if quiet != nil {
			if !quiet.Stop() {
				select {
				case <-quiet.C:
				default:
				}
			}
			quiet = nil
			quietC = nil
		}
	}
	defer stopQuiet()
	defer func() {
		if bytesConn != nil {
			_ = bytesConn.Close()
		}
	}()

	for {
		// A phone introduces itself first; speaking before it is not what its own
		// software does. Another PC may wait for the sender, so help it along.
		if lanSent && !metaSent && quiet == nil {
			quiet = time.NewTimer(3 * time.Second)
			quietC = quiet.C
		}
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return SentCancelled, bad("timeout")
		}
		overall := time.NewTimer(remaining)
		var res sbResult
		select {
		case <-stop:
			overall.Stop()
			return SentCancelled, nil
		case <-quietC:
			overall.Stop()
			quiet = nil
			quietC = nil
			if lanSent && !metaSent {
				metaSent = true
				info := softbusHeader{magic: metaInfoMagic, module: 5, sequence: 0}
				if err := writeAll(conn, sess.channel(info, mine, next()), 30*time.Second); err != nil {
					return SentCancelled, err
				}
			}
			continue
		case res = <-frameCh:
			overall.Stop()
			stopQuiet()
		}
		if res.err != nil {
			return SentCancelled, res.err
		}
		frame := res.frame

		if frame.header.module == 9 {
			body, err := sess.openMessage(frame.payload)
			if err != nil {
				return SentCancelled, err
			}
			if word := refusalWord(body); word != "" {
				fmt.Fprintf(os.Stderr, "对方回应: %s\n", word)
				if prog.accepted {
					return SentCancelled, nil
				}
				return SentDeclined, nil
			}
			if bytes.Equal(body, word(1, "user_confirm")) && !networkAsked {
				networkAsked = true
				prog.accepted = true
				prog.step = "accepted"
				var ask []byte
				ask = append(ask, tlv(1, nil)...)
				ask = append(ask, tlv(2, nil)...)
				ask = append(ask, tlv(3, nil)...)
				ask = append(ask, tlv(4, []byte(local))...)
				if err := writeAll(conn, sess.app(tlv(4, ask), next()), 30*time.Second); err != nil {
					return SentCancelled, err
				}
			}
			fields, err := tlvs(body)
			if err != nil {
				return SentCancelled, err
			}
			for _, f := range fields {
				if f.tag == 5 && !lanSent {
					lanSent = true
					prog.step = "network answer"
					if err := writeAll(conn, sess.app(logical(job.local), next()), 30*time.Second); err != nil {
						return SentCancelled, err
					}
				}
				if f.tag == 10 {
					sub, err := tlvs(f.value)
					if err != nil {
						return SentCancelled, err
					}
					if !bytes.Equal(fieldOf(sub, 1), []byte(phone)) {
						return SentCancelled, bad("the phone moved to another address")
					}
				}
			}
			continue
		}
		if frame.header.module != 21 {
			return SentCancelled, bad("unexpected frame")
		}
		header, plain, err := sess.openInner(frame.payload)
		if err != nil {
			return SentCancelled, err
		}
		switch {
		case header.magic == metaInfoMagic:
			prog.step = "device information"
			if _, err := parseJSONObject(plain); err != nil {
				return SentCancelled, err
			}
			if !metaSent {
				metaSent = true
				if err := writeAll(conn, sess.channel(header, mine, next()), 30*time.Second); err != nil {
					return SentCancelled, err
				}
			}
		case header.magic == metaAckMagic && string(plain) == metaAckText:
			prog.step = "channel request"
			if err := writeAll(conn, sess.channel(header, []byte(metaAckText), next()), 30*time.Second); err != nil {
				return SentCancelled, err
			}
			if !portAsked {
				portAsked = true
				// Huawei's sender also names a port it has just released.
				ln, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: job.local, Port: 0})
				if err != nil {
					return SentCancelled, err
				}
				freePort := ln.Addr().(*net.TCPAddr).Port
				_ = ln.Close()
				ask := verifyLan(job.local, freePort)
				if err := writeAll(conn, sess.channel(channelHeader(16), ask, next()), 30*time.Second); err != nil {
					return SentCancelled, err
				}
			}
		case header.magic == channelMagic && header.module == 16 && header.flags == 1:
			value, err := parseJSONObject(plain)
			if err != nil {
				return SentCancelled, err
			}
			code, _ := jsonInt(value["CODE"])
			ip, _ := jsonStr(value["P2P_IP"])
			if code != 3 || ip != phone {
				return SentCancelled, bad("unexpected channel endpoint")
			}
			p, err := portFromValue(value)
			if err != nil {
				return SentCancelled, err
			}
			bytesConn, bytesKey, err = byteChannel(job, sess, int(p))
			if err != nil {
				return SentCancelled, err
			}
			haveBytes = true
			prog.step = "byte channel"
			ask := object(map[string]any{
				"MY_CHANNEL_ID": 1, "MY_IP": local, "DEVICE_ID": job.me.senderID(),
				"CODE": 1538, "API_VERSION": 2, "BUSINESS_TYPE": 3, "STREAM_TYPE": 255,
				"CHANNEL_TYPE": 1, "UDP_CONN_TYPE": 1, "BUS_NAME": "IShareReceiverFileSession",
				"CLIENT_BUS_NAME": "IShareSenderFileSession", "PKG_NAME": pkgName,
				"TRANS_CAPABILITY": 0, "SESSION_KEY": base64.StdEncoding.EncodeToString(fileKey[:]),
			})
			if err := writeAll(conn, sess.channel(channelHeader(17), ask, next()), 30*time.Second); err != nil {
				return SentCancelled, err
			}
		case header.magic == channelMagic && header.module == 17 && header.flags == 1:
			value, err := parseJSONObject(plain)
			if err != nil {
				return SentCancelled, err
			}
			code, _ := jsonInt(value["CODE"])
			ip, _ := jsonStr(value["MY_IP"])
			if code != 1538 || ip != phone {
				return SentCancelled, bad("unexpected file endpoint")
			}
			if !haveBytes {
				return SentCancelled, bad("no byte channel")
			}
			p, err := portFromValue(value)
			if err != nil {
				return SentCancelled, err
			}
			fileConn, err := job.dial(int(p))
			if err != nil {
				return SentCancelled, err
			}
			defer fileConn.Close()
			fs, err := openDFileSender(fileConn, fileKey)
			if err != nil {
				return SentCancelled, err
			}
			defer fs.close()
			prog.step = "file channel"
			// Only now: the preview ends the phone's readiness for new channels.
			if err := showPreview(bytesConn, &bytesKey, sess, job.files); err != nil {
				return SentCancelled, err
			}
			prog.step = "file data"
			return sendFilesWithCancel(job, fs, fileConn, sess, frameCh, stop)
		default:
			return SentCancelled, bad("unexpected channel message")
		}
	}
}

// sendFilesWithCancel runs the DFile send while watching for the phone's
// cancel button. Its control connection may also just close; then only the
// file channel decides.
func sendFilesWithCancel(job *sendJob, fs *dfileSender, fileConn net.Conn, sess *session, frameCh <-chan sbResult, stop <-chan struct{}) (Sent, error) {
	cancelCh := make(chan struct{})
	doneWatch := make(chan struct{})
	defer close(doneWatch)
	go func() {
		for {
			select {
			case res := <-frameCh:
				if res.err != nil {
					<-doneWatch
					return
				}
				if res.frame.header.module == 9 {
					if body, err := sess.openMessage(res.frame.payload); err == nil && refused(body) {
						close(cancelCh)
						return
					}
				}
			case <-doneWatch:
				return
			}
		}
	}()
	resultCh := make(chan error, 1)
	go func() {
		resultCh <- fs.send(job.files, func(done uint64) {
			if job.report != nil {
				job.report(done)
			}
		})
	}()
	select {
	case err := <-resultCh:
		if err != nil {
			return SentCancelled, err
		}
		// Lets the last DFile frame and the phone's own words drain.
		select {
		case <-frameCh:
		case <-time.After(2 * time.Second):
		}
		return SentDelivered, nil
	case <-cancelCh:
		_ = fileConn.Close()
		return SentCancelled, nil
	case <-stop:
		_ = fileConn.Close()
		return SentCancelled, nil
	}
}

func byteChannel(job *sendJob, sess *session, port int) (net.Conn, [32]byte, error) {
	key := randomKey()
	conn, err := job.dial(port)
	if err != nil {
		return nil, key, err
	}
	header := softbusHeader{magic: softbusMagic, module: 6, sequence: randomU64(), flags: 0x94}
	ask := object(map[string]any{
		"CODE": 1, "API_VERSION": 2, "BUS_NAME": "IShareReceiverBytesSession",
		"CLIENT_BUS_NAME": "IShareSenderBytesSession", "PKG_NAME": pkgName,
		"MTU_SIZE": 4194304, "TRANS_CAPABILITY": 0, "ROUTE_TYPE": 2,
		"DEVICE_ID": job.me.senderID(), "BUSINESS_TYPE": 1, "TRANS_FLAGS": 2,
		"SESSION_KEY": base64.StdEncoding.EncodeToString(key[:]),
	})
	if err := writeAll(conn, sess.inner(header, ask), 10*time.Second); err != nil {
		_ = conn.Close()
		return nil, key, err
	}
	answer, err := readFrame(conn, 5*time.Second, conn.SetReadDeadline)
	if err != nil {
		_ = conn.Close()
		return nil, key, err
	}
	plain, err := open12(&sess.key, answer.payload)
	if err != nil {
		_ = conn.Close()
		return nil, key, err
	}
	value, err := parseJSONObject(plain)
	if err != nil {
		_ = conn.Close()
		return nil, key, err
	}
	good := answer.header.module == 6 && answer.header.flags == 0x95
	code, _ := jsonInt(value["CODE"])
	errVal, errPresent := value["ERR_CODE"]
	if !good || code != 1 || !jsonIsNull(errVal, errPresent) {
		_ = conn.Close()
		return nil, key, bad("the phone refused the byte channel")
	}
	_ = conn.SetReadDeadline(time.Time{})
	return conn, key, nil
}

// showPreview names the files. The phone may send its picture before it confirms.
func showPreview(conn net.Conn, key *[32]byte, sess *session, files []Outgoing) error {
	names := sess.message(buildPreview(files))
	if err := writeAll(conn, bytesFrame(key, names), 10*time.Second); err != nil {
		return err
	}
	for i := 0; i < 4; i++ {
		answer, err := readBytesFrame(conn, key, conn.SetReadDeadline, 8*time.Second)
		if err != nil {
			return err
		}
		body, err := sess.openMessage(answer)
		if err != nil {
			return err
		}
		if bytes.Equal(body, word(8, "previewOK")) {
			return nil
		}
	}
	return bad("the phone did not confirm the file names")
}
