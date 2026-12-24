package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"strings"
	"testing"

	"golang.org/x/crypto/blake2b"
)

func TestSignArtifactFormatAndVerification(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	key := &parsedSecretKey{
		keyID: [8]byte{1, 2, 3, 4, 5, 6, 7, 8},
		sk:    priv,
	}

	payload := []byte("hello DaTap 1.0.0 bridge artifact")
	b64Sig := signArtifact(key, payload, "DaTap.app.tar.gz", "1.0.0", 1800000000)

	rawText, err := base64.StdEncoding.DecodeString(b64Sig)
	if err != nil {
		t.Fatalf("decode outer base64: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(string(rawText)), "\n")
	if len(lines) != 4 {
		t.Fatalf("expected 4 minisign lines, got %d: %q", len(lines), string(rawText))
	}

	sigBin, err := base64.StdEncoding.DecodeString(lines[1])
	if err != nil || len(sigBin) != 74 || string(sigBin[:2]) != "ED" {
		t.Fatalf("invalid sig line: len=%d err=%v", len(sigBin), err)
	}
	digest := blake2b.Sum512(payload)
	if !ed25519.Verify(pub, digest[:], sigBin[10:74]) {
		t.Fatal("primary prehashed Ed25519 signature failed verification")
	}

	trustedPrefix := "trusted comment: "
	if !strings.HasPrefix(lines[2], trustedPrefix) {
		t.Fatalf("missing trusted comment prefix: %q", lines[2])
	}
	trustedBody := strings.TrimPrefix(lines[2], trustedPrefix)
	if !strings.Contains(trustedBody, "\tversion:1.0.0") {
		t.Fatalf("trusted comment missing version field: %q", trustedBody)
	}

	globalSig, err := base64.StdEncoding.DecodeString(lines[3])
	if err != nil {
		t.Fatalf("decode global sig: %v", err)
	}
	globalInput := append(append([]byte{}, sigBin[10:74]...), []byte(trustedBody)...)
	if !ed25519.Verify(pub, globalInput, globalSig) {
		t.Fatal("global trusted-comment signature failed verification")
	}
}
