// SPDX-License-Identifier: GPL-3.0-only
//
// Ported from nekodrop-huaweishare/src/files.rs (GPL-3.0-only).
package main

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"unicode"
)

type Outgoing struct {
	Path string
	Name string
	Size uint64
}

// outgoing collects the batch; two files of one name get numbers, because a
// batch may not repeat a name.
func outgoing(paths []string) ([]Outgoing, error) {
	if len(paths) == 0 || len(paths) > maxFiles {
		return nil, bad("unsupported number of files")
	}
	used := map[string]bool{}
	files := make([]Outgoing, 0, len(paths))
	for _, path := range paths {
		info, err := os.Stat(path)
		if err != nil {
			return nil, err
		}
		name := filepath.Base(path)
		if !info.Mode().IsRegular() || uint64(info.Size()) > maxDFileFileSize {
			return nil, bad("only files within the DFile size limit can be sent")
		}
		chosen := ""
		for n := 0; ; n++ {
			candidate := numbered(name, n, 255)
			key := strings.ToLower(candidate)
			if !used[key] {
				used[key] = true
				chosen = candidate
				break
			}
		}
		files = append(files, Outgoing{Path: path, Name: chosen, Size: uint64(info.Size())})
	}
	return files, nil
}

// numbered turns "a.txt" into "a (2).txt", cutting the stem so the whole fits
// in limit bytes.
func numbered(name string, n int, limit int) string {
	split := len(name)
	if dot := strings.LastIndexByte(name, '.'); dot > 0 && len(name)-dot <= 50 {
		split = dot
	}
	stem, ext := name[:split], name[split:]
	mark := ""
	if n > 0 {
		mark = fmt.Sprintf(" (%d)", n)
	}
	for len(stem)+len(mark)+len(ext) > limit {
		r := []rune(stem)
		if len(r) == 0 {
			break
		}
		stem = string(r[:len(r)-1])
	}
	return stem + mark + ext
}

// safeName is a name Windows accepts, without folders.
func safeName(raw string) string {
	leaf := raw
	if i := strings.LastIndexAny(raw, `/\`); i >= 0 {
		leaf = raw[i+1:]
	}
	hidden := func(c rune) bool {
		if c <= 0x1f || (c >= 0x7f && c <= 0x9f) {
			return true
		}
		switch c {
		case 0x200e, 0x200f, 0xfeff:
			return true
		}
		return (c >= 0x202a && c <= 0x202e) || (c >= 0x2066 && c <= 0x2069)
	}
	var b strings.Builder
	for _, c := range leaf {
		if hidden(c) {
			continue
		}
		if strings.ContainsRune(`<>:"|?*`, c) {
			b.WriteByte('_')
		} else {
			b.WriteRune(c)
		}
	}
	name := strings.TrimLeftFunc(b.String(), unicode.IsSpace)
	name = strings.TrimRight(name, ". ")
	stem := strings.SplitN(name, ".", 2)[0]
	stem = strings.TrimRightFunc(stem, unicode.IsSpace)
	stem = strings.ToUpper(stem)
	port := func(prefix string) bool {
		if !strings.HasPrefix(stem, prefix) {
			return false
		}
		rest := []rune(stem[len(prefix):])
		if len(rest) != 1 {
			return false
		}
		return strings.ContainsRune("0123456789¹²³", rest[0])
	}
	device := stem == "CON" || stem == "PRN" || stem == "AUX" || stem == "NUL" || stem == "CONIN$" || stem == "CONOUT$"
	switch {
	case name == "":
		return "file"
	case device || port("COM") || port("LPT"):
		return numbered("_"+name, 0, 240)
	default:
		return numbered(name, 0, 240)
	}
}

// stagedWriteBuffer batches tiny protocol chunks (DFile sends 1422-byte
// chunks) so each packet no longer costs a write syscall and a filesystem
// filter callback.
const stagedWriteBuffer = 1 << 20

// copyBuffered batches destination writes for stream copies whose source
// delivers small pieces (HTTP bodies, SMB chunks, local copies).
func copyBuffered(dst io.Writer, src io.Reader) (int64, error) {
	bw := bufio.NewWriterSize(dst, 1<<20)
	n, err := io.Copy(bw, src)
	if err != nil {
		return n, err
	}
	if err := bw.Flush(); err != nil {
		return n, err
	}
	return n, nil
}

// staged is a received file under a temporary name, removed unless published.
type staged struct {
	raw       string
	folder    string
	file      *os.File
	buf       *bufio.Writer
	tmp       string
	closed    bool
	published bool
}

func newStaged(name, folder string) *staged {
	return &staged{raw: name, folder: folder}
}

func (s *staged) isNamed(name string) bool {
	return s.raw == name
}

// write stores a piece; the file exists from its first byte on and its handle
// closes with the last.
func (s *staged) write(data []byte, last bool) error {
	if s.file == nil && !s.closed {
		f, err := os.CreateTemp(s.folder, ".nekodrop-*.part")
		if err != nil {
			return err
		}
		s.file = f
		s.buf = bufio.NewWriterSize(f, stagedWriteBuffer)
		s.tmp = f.Name()
	}
	if s.file != nil && len(data) > 0 {
		if _, err := s.buf.Write(data); err != nil {
			return err
		}
	}
	if last {
		if s.file != nil {
			if err := s.buf.Flush(); err != nil {
				return err
			}
			if err := s.file.Close(); err != nil {
				return err
			}
			s.file = nil
			s.buf = nil
		}
		s.closed = true
	}
	return nil
}

// discard removes the staged file; it is safe to call after publish.
func (s *staged) discard() {
	if s.published {
		return
	}
	if s.file != nil {
		_ = s.file.Close()
		s.file = nil
		s.buf = nil
	}
	if s.tmp != "" {
		_ = os.Remove(s.tmp)
		s.tmp = ""
	}
}

// publishStaged gives all files their names, or removes them again.
func publishStaged(files []*staged, folder string) ([]string, error) {
	var stored []string
	for _, file := range files {
		path, err := file.place(folder)
		if err != nil {
			for _, p := range stored {
				_ = os.Remove(p)
			}
			return nil, err
		}
		stored = append(stored, path)
	}
	return stored, nil
}

func (s *staged) place(folder string) (string, error) {
	if !s.closed {
		if err := s.write(nil, true); err != nil {
			return "", err
		}
	}
	tmp := s.tmp
	if tmp == "" {
		return "", bad("the file is not complete")
	}
	// Mark of the Web: SmartScreen and Protected View apply.
	_ = os.WriteFile(tmp+":Zone.Identifier", []byte("[ZoneTransfer]\r\nZoneId=3\r\n"), 0o644)
	name := safeName(s.raw)
	for n := 0; n < 10000; n++ {
		target := filepath.Join(folder, numbered(name, n, 250))
		err := placeNoClobber(tmp, target)
		if err == nil {
			s.tmp = ""
			s.published = true
			return target, nil
		}
		if errors.Is(err, fs.ErrExist) {
			continue
		}
		return "", err
	}
	return "", bad("too many files of this name")
}

// placeNoClobber moves src to dst, failing with fs.ErrExist instead of overwriting.
func placeNoClobber(src, dst string) error {
	linkErr := os.Link(src, dst)
	if linkErr == nil {
		_ = os.Remove(src)
		return nil
	}
	if _, err := os.Lstat(dst); err == nil {
		return fs.ErrExist
	}
	// Fallback for filesystems without hard links.
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		if _, statErr := os.Lstat(dst); statErr == nil {
			return fs.ErrExist
		}
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		_ = os.Remove(dst)
		return err
	}
	if err := out.Close(); err != nil {
		_ = os.Remove(dst)
		return err
	}
	_ = os.Remove(src)
	return nil
}
