// SPDX-License-Identifier: GPL-3.0-only
//
// Ported from nekodrop-huaweishare/src/selftest.rs (GPL-3.0-only).
package main

import (
	"bytes"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"time"
)

// selftestRun exercises both roles on loopback without advertising, using
// disposable identities: one accepted transfer and one declined one.
func selftestRun() error {
	temp, err := os.MkdirTemp("", "hwshare-selftest-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(temp)
	src := filepath.Join(temp, "src")
	dst := filepath.Join(temp, "dst")
	if err := os.MkdirAll(src, 0o755); err != nil {
		return err
	}
	if err := os.MkdirAll(dst, 0o755); err != nil {
		return err
	}
	paths := []string{filepath.Join(src, "照片.jpg"), filepath.Join(src, "test.bin")}
	payload := make([]byte, 100_000)
	for i := range payload {
		payload[i] = byte(i % 251)
	}
	if err := os.WriteFile(paths[0], payload, 0o644); err != nil {
		return err
	}
	if err := os.WriteFile(paths[1], []byte("second"), 0o644); err != nil {
		return err
	}
	items, err := outgoing(paths)
	if err != nil {
		return err
	}
	a, err := generateIdentity()
	if err != nil {
		return err
	}
	b, err := generateIdentity()
	if err != nil {
		return err
	}
	local := net.IPv4(127, 0, 0, 1)

	for _, accept := range []bool{false, true} {
		ln, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			return err
		}
		port := ln.Addr().(*net.TCPAddr).Port
		tx := &sendJob{me: a, name: "Sender", local: local, toIP: local, toPort: port, files: items}
		rx := &rxJob{me: b, name: "Receiver", local: "127.0.0.1", phone: "127.0.0.1", folder: dst}
		type rxOut struct {
			paths []string
			err   error
		}
		type sendOut struct {
			sent Sent
			err  error
		}
		rxCh := make(chan rxOut, 1)
		txCh := make(chan sendOut, 1)
		offerErr := make(chan error, 1)
		go func() {
			conn, err := ln.Accept()
			if err != nil {
				rxCh <- rxOut{err: err}
				return
			}
			stored, err := receiveOne(rx, conn.(*net.TCPConn), nil, func(count int, total uint64) bool {
				if count != 2 || total != 100006 {
					select {
					case offerErr <- fmt.Errorf("offer was %d files / %d bytes", count, total):
					default:
					}
				}
				return accept
			}, func(uint64, uint64) {})
			rxCh <- rxOut{stored, err}
		}()
		go func() {
			s, err := sendOnce(tx, nil, func(uint64) {})
			txCh <- sendOut{s, err}
		}()

		var so sendOut
		var ro rxOut
		timeout := time.After(45 * time.Second)
		for i := 0; i < 2; i++ {
			select {
			case so = <-txCh:
			case ro = <-rxCh:
			case <-timeout:
				_ = ln.Close()
				return bad("Huawei loopback timed out")
			}
		}
		_ = ln.Close()
		select {
		case err := <-offerErr:
			return err
		default:
		}
		if so.err != nil {
			return fmt.Errorf("send: %w", so.err)
		}
		if ro.err != nil {
			return fmt.Errorf("receive: %w", ro.err)
		}
		if accept {
			if so.sent != SentDelivered {
				return fmt.Errorf("send result was %v", so.sent)
			}
			if len(ro.paths) != 2 {
				return fmt.Errorf("expected 2 stored files, got %d", len(ro.paths))
			}
			for _, p := range paths {
				want, err := os.ReadFile(p)
				if err != nil {
					return err
				}
				got, err := os.ReadFile(filepath.Join(dst, filepath.Base(p)))
				if err != nil {
					return err
				}
				if !bytes.Equal(want, got) {
					return fmt.Errorf("content differs: %s", filepath.Base(p))
				}
			}
		} else {
			if so.sent != SentDeclined {
				return fmt.Errorf("send result was %v", so.sent)
			}
			if ro.paths != nil {
				return fmt.Errorf("declined transfer stored files")
			}
			entries, _ := os.ReadDir(dst)
			if len(entries) != 0 {
				return fmt.Errorf("declined transfer left %d files", len(entries))
			}
		}
	}
	return nil
}
