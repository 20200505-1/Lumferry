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
	stored, err := tr.run(stop)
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
	hasBytes    bool
	fileConn    net.Conn
	receiver    *dfileReceiver
	previewDone bool
	metaSent    bool
}

func (t *rxTransfer) run(stop <-chan struct{}) ([]string, error) {
	silence := time.NewTimer(rxSilence)
	defer silence.Stop()
	for {
		select {
		case <-stop:
			return nil, nil
		case <-silence.C:
			return nil, bad("the phone went silent")
		case in := <-t.inputs:
			if !silence.Stop() {
				select {
				case <-silence.C:
				default:
				}
			}
			silence.Reset(rxSilence)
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
				}
			case rxFileOpen:
				t.fileConn = in.conn
			case rxFileFrame:
				if t.receiver == nil {
					return nil, bad("no file key")
				}
				before := t.receiver.received
				var out []byte
				stored, finished, err := t.receiver.handle(in.dframe, t.previewDone, t.job.folder, &out)
				if err != nil {
					return nil, err
				}
				if t.receiver.received != before && t.progress != nil {
					t.progress(t.receiver.received, t.offer.total)
				}
				if len(out) > 0 && t.fileConn != nil {
					if err := writeAll(t.fileConn, out, 30*time.Second); err != nil {
						return nil, err
					}
				}
				if finished {
					return stored, nil
				}
			case rxLost:
				// Pictures close their preview channel before the files are through.
				if in.channel == "bytes" && t.previewDone {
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
		if err := writeAll(t.conn, t.session.app(reply, 0), 10*time.Second); err != nil {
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
	return writeAll(t.conn, t.session.channel(header, plain, 0), 10*time.Second)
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
	reader := bufio.NewReaderSize(conn, 64<<10)
	for {
		frame, err := readDFileFrame(reader)
		if err != nil {
			return err
		}
		if !sendInput(tx, done, rxInput{kind: rxFileFrame, dframe: frame}) {
			return nil
		}
	}
}
