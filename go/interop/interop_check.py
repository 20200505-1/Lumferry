#!/usr/bin/env python3
"""Cross-implementation check: hwshare-go against the Python reference probes.

Reads one JSON object on stdin, writes one JSON object on stdout.
The probes live in hwshare/windows/androp/scripts (anDrop, GPL-3.0-only).
"""
import importlib.util
import json
import secrets
import sys
from pathlib import Path

HERE = Path(__file__).resolve().parent
SCRIPTS = HERE.parent.parent / "windows" / "androp" / "scripts"


def load(name, filename):
    spec = importlib.util.spec_from_file_location(name, SCRIPTS / filename)
    mod = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(mod)
    return mod


auth = load("huawei_auth_probe", "huawei-auth-probe.py")
probe = load("huawei_transfer_probe", "huawei-transfer-probe.py")

from cryptography.hazmat.primitives.ciphers.aead import AESGCM  # noqa: E402
from cryptography.hazmat.primitives.serialization import (  # noqa: E402
    Encoding, PublicFormat, load_pem_private_key)


def ntlmv2_mode(req):
    """Pure-stdlib NTLMv2 reference (MS-NLMP 3.3.2) for cross-checking Go ntlm.go.

    Python's hashlib has no MD4 on OpenSSL 3, so the caller supplies nt_hash
    (MD4 of the UTF-16LE password); MD4 itself is pinned by RFC 1320 vectors
    in smb_test.go. Everything NTLMv2-specific is computed here independently.
    """
    import hashlib
    import hmac

    def hm(key, data):
        return hmac.new(key, data, hashlib.md5).digest()

    nt_hash = bytes.fromhex(req["nt_hash"])
    key = hm(nt_hash, (req["user"].upper() + req["domain"]).encode("utf-16le"))
    cc = bytes.fromhex(req["client_challenge"])
    sc = bytes.fromhex(req["server_challenge"])
    ti = bytes.fromhex(req["target_info"])
    blob = (b"\x01\x01" + b"\x00" * 6 + int(req["time"]).to_bytes(8, "little")
            + cc + b"\x00" * 4 + ti)
    proof = hm(key, sc + blob)
    lm = hm(key, sc + cc)
    sk = hm(key, proof)
    return {
        "response_key_nt": key.hex(),
        "nt_proof_str": proof.hex(),
        "blob": blob.hex(),
        "nt_resp": (proof + blob).hex(),
        "lm_resp": (lm + cc).hex(),
        "session_base_key": sk.hex(),
    }


def main():
    req = json.load(sys.stdin)
    if len(sys.argv) > 1 and sys.argv[1] == "ntlmv2":
        json.dump(ntlmv2_mode(req), sys.stdout)
        return
    out = {}

    # 1) identity derivation from the same PEM file
    pem = Path(req["identity_path"]).read_bytes()
    priv = load_pem_private_key(pem, password=None)
    der = priv.public_key().public_bytes(Encoding.DER, PublicFormat.SubjectPublicKeyInfo)
    kh = auth.key_hash(der)
    pairs = kh[:6]
    sender = "".join(f"{pairs[i + 1]:02X}{pairs[i]:02X}" for i in (0, 2, 4))
    out["identity"] = {
        "udid": auth.protocol_v2_identity(der),
        "sender": sender,
        "node": auth.meta_node_id(der),
        "device_hash": kh[:8].hex().upper(),
        "public_der_hex": der.hex(),
    }

    # 2) Python opens what Go sealed
    g = req["gcm16"]
    key, nonce = bytes.fromhex(g["key"]), bytes.fromhex(g["nonce"])
    out["gcm16_open"] = AESGCM(key).decrypt(nonce, bytes.fromhex(g["sealed"]), None).hex()

    d = req["dfile"]
    key, sealed = bytes.fromhex(d["key"]), bytes.fromhex(d["sealed"])
    out["dfile_open"] = AESGCM(key[:16]).decrypt(sealed[-12:], sealed[:-12], b"A" * 64).hex()

    c = req["ch12"]
    key, sealed = bytes.fromhex(c["key"]), bytes.fromhex(c["sealed"])
    out["ch12_open"] = AESGCM(key).decrypt(sealed[:12], sealed[12:], None).hex()

    # 3) wire structures: Go bytes vs the Python reference builders
    o = req["offer"]
    names, sizes = o["names"], o["sizes"]
    go_offer = bytes.fromhex(o["bytes"])
    py_offer = probe.offer(names[0], sum(sizes), len(names), o["display"], filenames=names)
    out["offer_match"] = go_offer == py_offer
    out["offer_py_hex"] = py_offer.hex()

    p = req["preview"]
    go_prev = bytes.fromhex(p["bytes"])
    py_prev = probe.file_preview(p["names"])
    out["preview_match"] = go_prev == py_prev
    out["preview_py_hex"] = py_prev.hex()

    out["verify_lan_py_hex"] = probe.verify_lan(req["lan_ip"], req["lan_port"]).hex()
    out["logical_py_hex"] = probe.logical_connection(req["lan_ip"]).hex()
    out["meta_py_hex"] = probe.meta_reply(
        (probe.META_INFO, 0, 0, 0, 0),
        json.dumps({"DEVICE_NAME": "x", "DEVICE_TYPE_ID": 12, "META_NODE_ID": "y", "FLAG": 100}).encode(),
        req["node_id"], req["meta_display"]).hex()
    out["word_confirm_py_hex"] = auth.tlv(1, auth.tlv(1, b"user_confirm")).hex()

    # 4) Python seals, Go will open
    k2, n2 = secrets.token_bytes(32), secrets.token_bytes(16)
    data = b"python-to-go nonce-16 payload"
    out["py_gcm16"] = {"key": k2.hex(), "nonce": n2.hex(),
                       "sealed": AESGCM(k2).encrypt(n2, data, None).hex(), "plain": data.hex()}
    k3, n3 = secrets.token_bytes(32), secrets.token_bytes(12)
    data3 = b"python-to-go channel frame"
    out["py_ch12"] = {"key": k3.hex(),
                      "sealed": (n3 + AESGCM(k3).encrypt(n3, data3, None)).hex(), "plain": data3.hex()}
    k4, n4 = secrets.token_bytes(32), secrets.token_bytes(12)
    data4 = b"python-to-go dfile chunk"
    out["py_dfile"] = {"key": k4.hex(),
                       "sealed": (AESGCM(k4[:16]).encrypt(n4, data4, b"A" * 64) + n4).hex(),
                       "plain": data4.hex()}

    json.dump(out, sys.stdout)


if __name__ == "__main__":
    main()