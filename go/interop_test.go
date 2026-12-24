package main

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func hexEncode(b []byte) string { return hex.EncodeToString(b) }

func hexDecode(t *testing.T, s string) []byte {
	t.Helper()
	b, err := hex.DecodeString(s)
	if err != nil {
		t.Fatalf("bad hex in reference output: %v", err)
	}
	return b
}

// TestInteropWithPythonReference checks hwshare-go against the independent
// Python reference probes (anDrop/NekoDrop, GPL-3.0-only) on loopback:
// identity derivation, AES-GCM with 16-byte and 12-byte nonces, DFile sealing,
// the offer/preview/control frames, and Python -> Go decryption.
func TestInteropWithPythonReference(t *testing.T) {
	py := filepath.Join("..", ".venv", "Scripts", "python.exe")
	script := filepath.Join("interop", "interop_check.py")
	if _, err := os.Stat(py); err != nil {
		t.Skip("python reference venv not found:", err)
	}

	dir := t.TempDir()
	idPath := filepath.Join(dir, "identity.pem")
	me, err := loadIdentity(idPath)
	if err != nil {
		t.Fatalf("identity: %v", err)
	}

	gcmKey := randomKey()
	gcmNonce := randomBytes(16)
	plain := []byte("go-to-python nonce-16 payload")
	chKey := randomKey()
	var chNonce [12]byte
	copy(chNonce[:], randomBytes(12))
	dfKey := randomKey()
	dfPlain := []byte("go-to-python dfile chunk")

	names := []string{"照片.jpg", "notes.txt"}
	files := []Outgoing{{Name: names[0], Size: 200000}, {Name: names[1], Size: 26}}
	lanIP := "10.20.30.39"
	lanPort := 40123

	req := map[string]any{
		"identity_path": idPath,
		"gcm16": map[string]string{
			"key": hexEncode(gcmKey[:]), "nonce": hexEncode(gcmNonce),
			"sealed": hexEncode(seal16(&gcmKey, (*[16]byte)(gcmNonce), plain)),
		},
		"ch12": map[string]string{
			"key": hexEncode(chKey[:]), "sealed": hexEncode(seal12(&chKey, chNonce, plain)),
		},
		"dfile": map[string]string{
			"key": hexEncode(dfKey[:]), "sealed": hexEncode(sealDFile(&dfKey, dfPlain)),
		},
		"offer": map[string]any{
			"names": names, "sizes": []uint64{200000, 26}, "display": "GoSender",
			"bytes": hexEncode(buildOffer(files, "GoSender")),
		},
		"preview": map[string]any{"names": names, "bytes": hexEncode(buildPreview(files))},
		"lan_ip":  lanIP, "lan_port": lanPort, "node_id": me.nodeID(), "meta_display": "Receiver",
	}
	in, err := json.Marshal(req)
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(py, script)
	cmd.Stdin = bytes.NewReader(in)
	cmd.Stderr = os.Stderr
	outBytes, err := cmd.Output()
	if err != nil {
		t.Fatalf("python reference check failed: %v", err)
	}
	var out map[string]any
	if err := json.Unmarshal(outBytes, &out); err != nil {
		t.Fatalf("bad reference output: %v", err)
	}
	str := func(key string) string {
		s, ok := out[key].(string)
		if !ok {
			t.Fatalf("missing %q in reference output", key)
		}
		return s
	}
	sub := func(key string) map[string]any {
		m, ok := out[key].(map[string]any)
		if !ok {
			t.Fatalf("missing %q in reference output", key)
		}
		return m
	}

	// 1) identity derivation
	id := sub("identity")
	dh := me.deviceHash()
	for name, want := range map[string]string{
		"udid":           me.udid(),
		"sender":         me.senderID(),
		"node":           me.nodeID(),
		"device_hash":    string(dh[:]),
		"public_der_hex": hexEncode(me.public),
	} {
		if got, _ := id[name].(string); got != want {
			t.Errorf("identity %s: go=%q python=%q", name, want, got)
		}
	}

	// 2) Python opened what Go sealed
	if got := str("gcm16_open"); got != hexEncode(plain) {
		t.Errorf("python failed to open Go's 16-byte-nonce GCM frame")
	}
	if got := str("dfile_open"); got != hexEncode(dfPlain) {
		t.Errorf("python failed to open Go's DFile frame")
	}
	if got := str("ch12_open"); got != hexEncode(plain) {
		t.Errorf("python failed to open Go's channel frame")
	}

	// 3) wire structures match the Python reference builders byte for byte
	if ok, _ := out["offer_match"].(bool); !ok {
		t.Errorf("offer bytes differ:\n go=%s\n py=%s", hexEncode(buildOffer(files, "GoSender")), str("offer_py_hex"))
	}
	if ok, _ := out["preview_match"].(bool); !ok {
		t.Errorf("preview bytes differ:\n go=%s\n py=%s", hexEncode(buildPreview(files)), str("preview_py_hex"))
	}
	if got := hexEncode(verifyLan(net.ParseIP(lanIP), lanPort)); got != str("verify_lan_py_hex") {
		t.Errorf("verify_lan differs:\n go=%s\n py=%s", got, str("verify_lan_py_hex"))
	}
	if got := hexEncode(logical(net.ParseIP(lanIP))); got != str("logical_py_hex") {
		t.Errorf("logical differs:\n go=%s\n py=%s", got, str("logical_py_hex"))
	}
	if got := hexEncode(word(1, "user_confirm")); got != str("word_confirm_py_hex") {
		t.Errorf("user_confirm differs:\n go=%s\n py=%s", got, str("word_confirm_py_hex"))
	}
	// meta JSON: Go sorts keys, Python keeps insertion order, so compare parsed objects.
	var goMeta, pyMeta any
	if err := json.Unmarshal(metaJSON("Receiver", me.nodeID()), &goMeta); err != nil {
		t.Fatal(err)
	}
	pyMetaBytes := hexDecode(t, str("meta_py_hex"))
	pyMetaBytes = bytes.TrimRight(pyMetaBytes, "\x00")
	if err := json.Unmarshal(pyMetaBytes, &pyMeta); err != nil {
		t.Fatal(err)
	}
	goMetaJSON, _ := json.Marshal(goMeta)
	pyMetaJSON, _ := json.Marshal(pyMeta)
	if !bytes.Equal(goMetaJSON, pyMetaJSON) {
		t.Errorf("meta JSON differs:\n go=%s\n py=%s", goMetaJSON, pyMetaJSON)
	}

	// 4) Go opens what Python sealed
	pg := sub("py_gcm16")
	keyBytes := hexDecode(t, pg["key"].(string))
	var pk [32]byte
	copy(pk[:], keyBytes)
	opened, err := open16(&pk, hexDecode(t, pg["nonce"].(string)), hexDecode(t, pg["sealed"].(string)))
	if err != nil || hexEncode(opened) != pg["plain"].(string) {
		t.Errorf("go failed to open Python's 16-byte-nonce GCM frame: %v", err)
	}
	pc := sub("py_ch12")
	copy(pk[:], hexDecode(t, pc["key"].(string)))
	opened, err = open12(&pk, hexDecode(t, pc["sealed"].(string)))
	if err != nil || hexEncode(opened) != pc["plain"].(string) {
		t.Errorf("go failed to open Python's channel frame: %v", err)
	}
	pd := sub("py_dfile")
	copy(pk[:], hexDecode(t, pd["key"].(string)))
	opened, err = openDFile(&pk, hexDecode(t, pd["sealed"].(string)))
	if err != nil || hexEncode(opened) != pd["plain"].(string) {
		t.Errorf("go failed to open Python's DFile frame: %v", err)
	}
}
