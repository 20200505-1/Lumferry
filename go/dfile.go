// SPDX-License-Identifier: GPL-3.0-only
//
// Ported from nekodrop-huaweishare/src/dfile.rs (GPL-3.0-only).
// DFile over TCP: the encrypted file channel.
package main

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"io"
	"net"
	"os"
	"sort"
	"time"
)

const (
	chunkSize      = 1422
	maxDFileFiles  = 65535
	idleDFileWait  = 60 * time.Second
	dfileHeadLimit = 14720
)

const (
	dfileHeaders    byte = 1
	dfileRequest    byte = 2
	dfileRequestAgn byte = 3
	dfileData       byte = 4
	dfileAck        byte = 5
	dfileDone       byte = 6
	dfileDoneAck    byte = 7
	dfileSettingsK  byte = 8
	dfileReset      byte = 9
	dfileHeartbeat  byte = 11
)

var dfileStart = time.Now()

type dfileFrame struct {
	kind        byte
	flags       byte
	session     uint16
	transaction uint16
	payload     []byte
}

func newDFileFrame(kind byte, transaction uint16, payload []byte) *dfileFrame {
	return &dfileFrame{kind: kind, transaction: transaction, payload: payload}
}

func (f *dfileFrame) pack() []byte {
	out := make([]byte, 8, 8+len(f.payload))
	out[0] = f.kind
	out[1] = f.flags
	binary.BigEndian.PutUint16(out[2:], f.session)
	binary.BigEndian.PutUint16(out[4:], f.transaction)
	binary.BigEndian.PutUint16(out[6:], uint16(len(f.payload)))
	return append(out, f.payload...)
}

// seal encrypts the whole frame behind a timestamp.
func (f *dfileFrame) seal(key *[32]byte) []byte {
	now := uint64(time.Since(dfileStart).Microseconds())
	plain := make([]byte, 8, 8+8+len(f.payload))
	binary.BigEndian.PutUint64(plain, now)
	plain = append(plain, f.pack()...)
	sealed := *f
	sealed.payload = sealDFile(key, plain)
	return sealed.pack()
}

func (f *dfileFrame) open(key *[32]byte) ([]byte, error) {
	plain, err := openDFile(key, f.payload)
	if err != nil {
		return nil, err
	}
	if len(plain) < 16 {
		return nil, bad("DFile header mismatch")
	}
	body := plain[16:]
	same := *f
	same.payload = body
	if !bytes.Equal(plain[8:16], same.pack()[:8]) {
		return nil, bad("DFile header mismatch")
	}
	return body, nil
}

func readDFileFrame(r io.Reader) (*dfileFrame, error) {
	var head [8]byte
	if _, err := io.ReadFull(r, head[:]); err != nil {
		return nil, err
	}
	kind := head[0]
	size := int(binary.BigEndian.Uint16(head[6:]))
	if kind < 1 || kind > 14 || size > dfileHeadLimit {
		return nil, bad("invalid DFile frame")
	}
	payload := make([]byte, size)
	if _, err := io.ReadFull(r, payload); err != nil {
		return nil, err
	}
	return &dfileFrame{
		kind:        kind,
		flags:       head[1],
		session:     binary.BigEndian.Uint16(head[2:]),
		transaction: binary.BigEndian.Uint16(head[4:]),
		payload:     payload,
	}, nil
}

// dfileSettingsBytes describes WLAN, AES-GCM, encrypted headers.
func dfileSettingsBytes() []byte {
	payload := make([]byte, 0, 100)
	payload = binary.BigEndian.AppendUint16(payload, 1472)
	payload = binary.BigEndian.AppendUint16(payload, 2)
	for _, word := range []uint32{1, 0, 0, 1472, 0x100} {
		payload = binary.BigEndian.AppendUint32(payload, word)
	}
	for len(payload) < 91 {
		payload = append(payload, 0)
	}
	payload = append(payload, 1)
	payload = append(payload, 0, 0, 0, 0, 0, 0, 0, 1)
	return newDFileFrame(dfileSettingsK, 0, payload).pack()
}

func checkDFileSettings(frame *dfileFrame) error {
	p := frame.payload
	good := frame.kind == dfileSettingsK && len(p) >= 100 &&
		p[2] == 0 && p[3] == 2 &&
		p[22]&1 != 0 && p[91] == 1 && p[99]&1 != 0
	if good {
		return nil
	}
	return bad("unsupported DFile settings")
}

func dfileIDs(payload []byte, count int) ([]uint16, error) {
	if len(payload) == 0 || len(payload)%2 != 0 {
		return nil, bad("unknown or repeated file ID")
	}
	list := make([]uint16, 0, len(payload)/2)
	seen := map[uint16]bool{}
	for i := 0; i < len(payload); i += 2 {
		id := binary.BigEndian.Uint16(payload[i:])
		if id < 1 || int(id) > count || seen[id] {
			return nil, bad("unknown or repeated file ID")
		}
		seen[id] = true
		list = append(list, id)
	}
	return list, nil
}

func packIDs(ids []uint16) []byte {
	out := make([]byte, 0, 2*len(ids))
	for _, id := range ids {
		out = binary.BigEndian.AppendUint16(out, id)
	}
	return out
}

func sealChunk(key *[32]byte, file uint16, sequence uint32, transaction uint16, flags byte, data []byte) []byte {
	plain := make([]byte, 0, 2+4+2+len(data))
	plain = binary.BigEndian.AppendUint16(plain, file)
	plain = binary.BigEndian.AppendUint32(plain, sequence)
	payload := make([]byte, 0, len(plain)+2+12+16+len(data))
	payload = append(payload, plain...)
	plain = binary.BigEndian.AppendUint16(plain, transaction)
	plain = append(plain, data...)
	payload = append(payload, sealDFile(key, plain)...)
	frame := newDFileFrame(dfileData, transaction, payload)
	frame.flags = flags
	return frame.pack()
}

func openChunk(key *[32]byte, frame *dfileFrame, sequence uint32) ([]byte, error) {
	if len(frame.payload) < 6 {
		return nil, bad("unexpected DFile chunk")
	}
	plain, err := openDFile(key, frame.payload[6:])
	if err != nil {
		return nil, err
	}
	if len(plain) < 8 {
		return nil, bad("unexpected DFile chunk")
	}
	data := plain[8:]
	expected := make([]byte, 0, 8)
	expected = append(expected, frame.payload[0], frame.payload[1])
	expected = binary.BigEndian.AppendUint32(expected, sequence)
	expected = binary.BigEndian.AppendUint16(expected, frame.transaction)
	if !bytes.Equal(plain[:8], expected) || !bytes.Equal(frame.payload[:6], expected[:6]) {
		return nil, bad("unexpected DFile chunk")
	}
	return data, nil
}

// chunkFlags: 3 is the last chunk of a file, 0 the first, 1 any other.
func chunkFlags(first, last bool) byte {
	switch {
	case last:
		return 3
	case first:
		return 0
	default:
		return 1
	}
}

// ---- sending ----

type dfileResult struct {
	frame *dfileFrame
	err   error
}

type dfileSender struct {
	conn     net.Conn
	out      *bufio.Writer
	controls chan dfileResult
	done     chan struct{}
	key      [32]byte
}

func openDFileSender(conn net.Conn, key [32]byte) (*dfileSender, error) {
	if tc, ok := conn.(*net.TCPConn); ok {
		_ = tc.SetNoDelay(true)
	}
	s := &dfileSender{
		conn:     conn,
		out:      bufio.NewWriterSize(conn, 256<<10),
		controls: make(chan dfileResult, 1024),
		done:     make(chan struct{}),
		key:      key,
	}
	if err := s.rawWrite(dfileSettingsBytes()); err != nil {
		return nil, err
	}
	if err := s.flush(); err != nil {
		return nil, err
	}
	_ = conn.SetReadDeadline(time.Now().Add(4 * time.Second))
	answer, err := readDFileFrame(conn)
	if err != nil {
		return nil, err
	}
	if err := checkDFileSettings(answer); err != nil {
		return nil, err
	}
	_ = conn.SetReadDeadline(time.Time{})
	// Read all the time: a phone that cannot write its ACKs stops reading.
	go func() {
		for {
			frame, err := readDFileFrame(conn)
			if err != nil {
				select {
				case s.controls <- dfileResult{err: err}:
				case <-s.done:
				}
				return
			}
			if frame.kind == dfileAck || frame.kind == dfileHeartbeat {
				continue
			}
			select {
			case s.controls <- dfileResult{frame: frame}:
			case <-s.done:
				return
			}
		}
	}()
	return s, nil
}

func (s *dfileSender) close() {
	close(s.done)
}

func (s *dfileSender) rawWrite(data []byte) error {
	_ = s.conn.SetWriteDeadline(time.Now().Add(idleDFileWait))
	if _, err := s.out.Write(data); err != nil {
		if ne, ok := err.(net.Error); ok && ne.Timeout() {
			return bad("timeout")
		}
		return err
	}
	return nil
}

func (s *dfileSender) flush() error {
	_ = s.conn.SetWriteDeadline(time.Now().Add(idleDFileWait))
	if err := s.out.Flush(); err != nil {
		if ne, ok := err.(net.Error); ok && ne.Timeout() {
			return bad("timeout")
		}
		return err
	}
	return nil
}

func (s *dfileSender) control() (byte, []byte, error) {
	var frame *dfileFrame
	select {
	case res := <-s.controls:
		if res.err != nil {
			return 0, nil, res.err
		}
		frame = res.frame
	case <-time.After(idleDFileWait):
		return 0, nil, bad("timeout")
	}
	sane := frame.session == 0 && frame.transaction == 1 && frame.flags == 0
	if !sane || (frame.kind != dfileRequest && frame.kind != dfileRequestAgn && frame.kind != dfileDone && frame.kind != dfileReset) {
		return 0, nil, bad("unexpected DFile control frame")
	}
	if frame.kind == dfileReset {
		return 0, nil, bad("DFile reset")
	}
	// An unencrypted empty confirmation comes before the real one.
	if frame.kind == dfileRequest && len(frame.payload) == 0 {
		return frame.kind, nil, nil
	}
	payload, err := frame.open(&s.key)
	if err != nil {
		return 0, nil, err
	}
	return frame.kind, payload, nil
}

func (s *dfileSender) send(files []Outgoing, progress func(uint64)) error {
	for _, payload := range headersPackets(files) {
		packet := newDFileFrame(dfileHeaders, 1, payload).seal(&s.key)
		if err := s.rawWrite(packet); err != nil {
			return err
		}
	}
	if err := s.flush(); err != nil {
		return err
	}
	sent := map[uint16]bool{}
	done := map[uint16]bool{}
	bytesSent := uint64(0)
	for len(done) < len(files) {
		kind, payload, err := s.control()
		if err != nil {
			return err
		}
		if len(payload) == 0 && kind == dfileRequest {
			continue
		}
		list, err := dfileIDs(payload, len(files))
		if err != nil {
			return err
		}
		for _, id := range list {
			if kind == dfileDone {
				if !sent[id] {
					return bad("DFile completion before the data")
				}
				done[id] = true
			} else if !sent[id] {
				sent[id] = true
				file := files[int(id)-1]
				if err := s.file(id, &file, &bytesSent, progress); err != nil {
					return err
				}
			}
		}
	}
	packet := newDFileFrame(dfileDoneAck, 1, nil).seal(&s.key)
	if err := s.rawWrite(packet); err != nil {
		return err
	}
	return s.flush()
}

func (s *dfileSender) file(id uint16, file *Outgoing, bytesSent *uint64, progress func(uint64)) error {
	source, err := os.Open(file.Path)
	if err != nil {
		return err
	}
	defer source.Close()
	reader := bufio.NewReaderSize(source, 256<<10)
	body := make([]byte, chunkSize)
	left := file.Size
	for sequence := uint32(0); left > 0; sequence++ {
		size := int(min(left, uint64(chunkSize)))
		if _, err := io.ReadFull(reader, body[:size]); err != nil {
			return err
		}
		left -= uint64(size)
		flags := chunkFlags(sequence == 0, left == 0)
		packet := sealChunk(&s.key, id, sequence, 1, flags, body[:size])
		if err := s.rawWrite(packet); err != nil {
			return err
		}
		*bytesSent += uint64(size)
		if progress != nil {
			progress(*bytesSent)
		}
	}
	// The file must not have grown while it was being sent.
	if _, err := reader.ReadByte(); err == nil {
		return bad("a file grew while it was being sent")
	} else if err != io.EOF {
		return err
	}
	return s.flush()
}

func headersPackets(files []Outgoing) [][]byte {
	count := binary.BigEndian.AppendUint16(nil, uint16(len(files)))
	var out [][]byte
	out = append(out, count)
	for i, file := range files {
		unit := binary.BigEndian.AppendUint16(nil, uint16(i+1))
		unit = binary.BigEndian.AppendUint64(unit, file.Size)
		unit = binary.BigEndian.AppendUint16(unit, uint16(len(file.Name)))
		unit = append(unit, file.Name...)
		last := out[len(out)-1]
		if len(last) > 2 && len(last)+len(unit) > 1400 {
			out = append(out, append([]byte(nil), count...))
		}
		out[len(out)-1] = append(out[len(out)-1], unit...)
	}
	return out
}

// ---- receiving ----

type dfileIncoming struct {
	file     *staged
	size     uint64
	have     uint64
	sequence uint32
}

// dfileReceiver is fed with one frame at a time.
type dfileReceiver struct {
	key            [32]byte
	count          int
	total          uint64
	agreed         bool
	hasTransaction bool
	transaction    uint16
	files          map[uint16]*dfileIncoming
	open           int
	received       uint64
	stored         []string
	hasStored      bool
}

func newDFileReceiver(key [32]byte, count int, total uint64) *dfileReceiver {
	return &dfileReceiver{key: key, count: count, total: total, files: map[uint16]*dfileIncoming{}}
}

// discard drops all staged files (after a failed or cancelled transfer).
func (r *dfileReceiver) discard() {
	for _, f := range r.files {
		f.file.discard()
	}
}

// handle answers into out; it returns the stored paths once the sender has
// confirmed the end.
func (r *dfileReceiver) handle(frame *dfileFrame, previewDone bool, folder string, out *[]byte) ([]string, bool, error) {
	ours := r.hasTransaction && r.transaction == frame.transaction && frame.session == 0
	switch frame.kind {
	case dfileHeartbeat:
		return nil, false, nil
	case dfileSettingsK:
		if !r.agreed {
			if err := checkDFileSettings(frame); err != nil {
				return nil, false, err
			}
			r.agreed = true
			*out = append(*out, dfileSettingsBytes()...)
			return nil, false, nil
		}
	case dfileHeaders:
		if r.agreed && previewDone && !r.hasStored {
			first := !r.hasTransaction && frame.session == 0
			if !(ours || first) || frame.flags != 0 {
				return nil, false, bad("DFile transaction mismatch")
			}
			r.hasTransaction = true
			r.transaction = frame.transaction
			body, err := frame.open(&r.key)
			if err != nil {
				return nil, false, err
			}
			part, err := r.headers(body, folder)
			if err != nil {
				return nil, false, err
			}
			*out = append(*out, newDFileFrame(dfileRequest, frame.transaction, packIDs(part)).seal(&r.key)...)
			goto after
		}
	case dfileData:
		if ours && !r.hasStored {
			if err := r.data(frame); err != nil {
				return nil, false, err
			}
			goto after
		}
	case dfileDoneAck:
		if ours && frame.flags == 0 && r.hasStored {
			body, err := frame.open(&r.key)
			if err != nil {
				return nil, false, err
			}
			if len(body) != 0 {
				return nil, false, bad("invalid DFile completion")
			}
			stored := r.stored
			r.stored = nil
			r.hasStored = false
			return stored, true, nil
		}
	case dfileReset:
		return nil, false, bad("DFile reset")
	}
	return nil, false, bad("unexpected DFile frame %d", frame.kind)
after:
	if len(r.files) == r.count && r.open == 0 && !r.hasStored {
		ids := make([]uint16, 0, len(r.files))
		for id := range r.files {
			ids = append(ids, id)
		}
		sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
		list := make([]*staged, 0, len(ids))
		for _, id := range ids {
			list = append(list, r.files[id].file)
		}
		r.files = map[uint16]*dfileIncoming{}
		stored, err := publishStaged(list, folder)
		if err != nil {
			return nil, false, err
		}
		r.stored = stored
		r.hasStored = true
		for start := 0; start < len(ids); start += 7000 {
			end := min(start+7000, len(ids))
			*out = append(*out, newDFileFrame(dfileDone, frame.transaction, packIDs(ids[start:end])).seal(&r.key)...)
		}
	}
	return nil, false, nil
}

func (r *dfileReceiver) headers(data []byte, folder string) ([]uint16, error) {
	short := func() error { return bad("truncated DFile header") }
	if len(data) < 2 {
		return nil, short()
	}
	count := int(binary.BigEndian.Uint16(data[:2]))
	data = data[2:]
	if count != r.count {
		return nil, bad("the file count differs from the offer")
	}
	var part []uint16
	inPart := map[uint16]bool{}
	for len(data) > 0 {
		if len(data) < 12 {
			return nil, short()
		}
		head := data[:12]
		data = data[12:]
		id := binary.BigEndian.Uint16(head[0:2])
		size := binary.BigEndian.Uint64(head[2:10])
		length := int(binary.BigEndian.Uint16(head[10:12]))
		if length > len(data) {
			return nil, short()
		}
		name := string(data[:length])
		data = data[length:]
		if id < 1 || int(id) > r.count || size > maxDFileFileSize || inPart[id] {
			return nil, bad("invalid DFile header")
		}
		part = append(part, id)
		inPart[id] = true
		if known, ok := r.files[id]; ok {
			if known.size != size || !known.file.isNamed(name) {
				return nil, bad("a DFile header changed")
			}
			continue
		}
		if size > 0 {
			r.open++
		}
		r.files[id] = &dfileIncoming{file: newStaged(name, folder), size: size}
	}
	var total uint64
	for _, f := range r.files {
		if f.size > ^uint64(0)-total {
			return nil, bad("the total size differs from the offer")
		}
		total += f.size
	}
	full := len(r.files) == r.count
	if total > r.total || (full && total != r.total) || len(part) == 0 {
		return nil, bad("the total size differs from the offer")
	}
	return part, nil
}

func (r *dfileReceiver) data(frame *dfileFrame) error {
	if len(frame.payload) < 2 {
		return bad("data for an unknown or complete file")
	}
	id := binary.BigEndian.Uint16(frame.payload[:2])
	file, ok := r.files[id]
	if !ok || file.have >= file.size {
		return bad("data for an unknown or complete file")
	}
	chunk, err := openChunk(&r.key, frame, file.sequence)
	if err != nil {
		return err
	}
	size := uint64(len(chunk))
	last := file.have+size == file.size
	if size == 0 || size > file.size-file.have || frame.flags != chunkFlags(file.sequence == 0, last) {
		return bad("unexpected DFile data size")
	}
	if err := file.file.write(chunk, last); err != nil {
		return err
	}
	file.have += size
	file.sequence++
	r.received += size
	if last {
		r.open--
	}
	return nil
}
