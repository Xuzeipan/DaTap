// Command bridge packages and signs MyGo 1.0.0 release artifacts with DaTap
// 0.3.x's legacy Tauri minisign key (including the version-bound trusted
// comment required by 0.3.x's requireSignedVersion), and outputs a Tauri v2
// compatible latest.json manifest for smooth 0.3.x -> 1.0.0 migration.
package main

import (
	"archive/tar"
	"compress/gzip"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/crypto/blake2b"
	"golang.org/x/crypto/scrypt"
)

type parsedSecretKey struct {
	keyID [8]byte
	sk    ed25519.PrivateKey
}

func parseMinisignSecretKey(raw []byte, password string) (*parsedSecretKey, error) {
	text := strings.TrimSpace(string(raw))
	if !strings.HasPrefix(text, "untrusted comment:") {
		decoded, err := base64.StdEncoding.DecodeString(text)
		if err != nil {
			return nil, fmt.Errorf("decode base64 secret key: %w", err)
		}
		text = strings.TrimSpace(string(decoded))
	}
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	if len(lines) < 2 {
		return nil, errors.New("invalid minisign secret key: fewer than 2 lines")
	}
	bin, err := base64.StdEncoding.DecodeString(strings.TrimSpace(lines[1]))
	if err != nil {
		return nil, fmt.Errorf("decode minisign key body: %w", err)
	}
	// Layout: sigAlg(2) + kdfAlg(2) + cksumAlg(2) + salt(32) + opslimit(8) + memlimit(8) + payload(8+64+32=104) = 158 bytes
	if len(bin) != 158 {
		return nil, fmt.Errorf("unexpected minisign key length %d (want 158)", len(bin))
	}
	if string(bin[0:2]) != "Ed" {
		return nil, fmt.Errorf("unsupported sig alg %q", bin[0:2])
	}
	kdfAlg := string(bin[2:4])
	cksumAlg := string(bin[4:6])
	if cksumAlg != "B2" {
		return nil, fmt.Errorf("unsupported checksum alg %q", cksumAlg)
	}
	salt := bin[6:38]
	opsLimit := binary.LittleEndian.Uint64(bin[38:46])
	memLimit := binary.LittleEndian.Uint64(bin[46:54])
	payload := make([]byte, 104)
	copy(payload, bin[54:158])

	if kdfAlg == "Sc" {
		// Derive 104-byte XOR stream using scrypt (N = memLimit / (128 * r), r=8, p=1; or opsLimit/32).
		r := 8
		p := 1
		n := int(memLimit / uint64(128*r))
		if n < 2 {
			n = int(opsLimit / 32)
		}
		if n < 2 {
			n = 32768
		}
		stream, err := scrypt.Key([]byte(password), salt, n, r, p, len(payload))
		if err != nil {
			return nil, fmt.Errorf("scrypt key derivation: %w", err)
		}
		for i := range payload {
			payload[i] ^= stream[i]
		}
	} else if kdfAlg != "\x00\x00" {
		return nil, fmt.Errorf("unsupported kdf alg %q", kdfAlg)
	}

	keyID := payload[0:8]
	skBytes := payload[8:72]
	wantCksum := payload[72:104]

	h, err := blake2b.New256(nil)
	if err != nil {
		return nil, err
	}
	h.Write(bin[0:2])
	h.Write(keyID)
	h.Write(skBytes)
	gotCksum := h.Sum(nil)
	for i := range wantCksum {
		if gotCksum[i] != wantCksum[i] {
			return nil, errors.New("minisign secret key checksum mismatch (wrong password?)")
		}
	}

	var out parsedSecretKey
	copy(out.keyID[:], keyID)
	out.sk = ed25519.PrivateKey(skBytes)
	return &out, nil
}

// signArtifact produces the standard-base64-encoded minisign signature string
// expected by Tauri 2 updater + scripts/verifier (with version:<ver> in trusted comment).
func signArtifact(key *parsedSecretKey, data []byte, filename, version string, ts int64) string {
	digest := blake2b.Sum512(data)
	sig := ed25519.Sign(key.sk, digest[:])

	sigBin := make([]byte, 2+8+64)
	sigBin[0], sigBin[1] = 'E', 'D' // prehashed Ed25519
	copy(sigBin[2:10], key.keyID[:])
	copy(sigBin[10:74], sig)

	trustedBody := fmt.Sprintf("timestamp:%d\tfile:%s\tversion:%s", ts, filename, version)
	globalInput := append(append([]byte{}, sig...), []byte(trustedBody)...)
	globalSig := ed25519.Sign(key.sk, globalInput)

	minisignText := fmt.Sprintf(
		"untrusted comment: signature from DaTap bridge key\n%s\ntrusted comment: %s\n%s\n",
		base64.StdEncoding.EncodeToString(sigBin),
		trustedBody,
		base64.StdEncoding.EncodeToString(globalSig),
	)
	return base64.StdEncoding.EncodeToString([]byte(minisignText))
}

// tarGzApp packages a macOS .app bundle into a .app.tar.gz archive preserving permissions & symlinks.
func tarGzApp(appDir, outPath string) error {
	outFile, err := os.Create(outPath)
	if err != nil {
		return err
	}
	defer outFile.Close()

	gz := gzip.NewWriter(outFile)
	defer gz.Close()

	tw := tar.NewWriter(gz)
	defer tw.Close()

	baseParent := filepath.Dir(filepath.Clean(appDir))
	return filepath.WalkDir(appDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(baseParent, path)
		if err != nil {
			return err
		}
		var link string
		if info.Mode()&os.ModeSymlink != 0 {
			link, err = os.Readlink(path)
			if err != nil {
				return err
			}
		}
		hdr, err := tar.FileInfoHeader(info, link)
		if err != nil {
			return err
		}
		hdr.Name = filepath.ToSlash(rel)
		if err := tw.WriteHeader(hdr); err != nil {
			return err
		}
		if info.Mode().IsRegular() {
			f, err := os.Open(path)
			if err != nil {
				return err
			}
			_, copyErr := io.Copy(tw, f)
			_ = f.Close()
			if copyErr != nil {
				return copyErr
			}
		}
		return nil
	})
}

type tauriPlatform struct {
	Signature string `json:"signature"`
	URL       string `json:"url"`
}

type tauriManifest struct {
	Version   string                   `json:"version"`
	Notes     string                   `json:"notes"`
	PubDate   string                   `json:"pub_date"`
	Platforms map[string]tauriPlatform `json:"platforms"`
}

func main() {
	version := flag.String("version", "1.0.0", "release version (must match trusted comment)")
	keyPath := flag.String("key", ".private/updater.key", "path to legacy Tauri minisign secret key")
	macApp := flag.String("mac-app", "build/darwin-universal/DaTap.app", "path to universal DaTap.app")
	winSetup := flag.String("win-setup", "build/windows-amd64/datap-setup-1.0.0-amd64.exe", "path to Windows NSIS installer")
	notes := flag.String("notes", "DaTap 1.0.0：底层升级为纯 Go + MyGo 原生界面，内存更低，自定义宠物完整保留。", "release notes")
	baseURL := flag.String("base-url", "https://datap-updates.cn-nb2.rains3.com/releases", "S3 base URL for legacy releases")
	outDir := flag.String("out", "build/bridge", "output directory for bridge artifacts and latest.json")
	flag.Parse()

	keyBytes, err := os.ReadFile(*keyPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "read key %s: %v\n", *keyPath, err)
		os.Exit(1)
	}
	sk, err := parseMinisignSecretKey(keyBytes, os.Getenv("TAURI_SIGNING_PRIVATE_KEY_PASSWORD"))
	if err != nil {
		fmt.Fprintf(os.Stderr, "parse minisign key: %v\n", err)
		os.Exit(1)
	}

	if err := os.MkdirAll(*outDir, 0o755); err != nil {
		fmt.Fprintf(os.Stderr, "mkdir %s: %v\n", *outDir, err)
		os.Exit(1)
	}

	now := time.Now().UTC()
	ts := now.Unix()
	manifest := tauriManifest{
		Version:   *version,
		Notes:     *notes,
		PubDate:   now.Format(time.RFC3339),
		Platforms: make(map[string]tauriPlatform),
	}

	// 1) Package & sign macOS universal DaTap.app -> DaTap.app.tar.gz (shared by darwin-aarch64 & darwin-x86_64)
	if _, err := os.Stat(*macApp); err == nil {
		tarPath := filepath.Join(*outDir, "DaTap.app.tar.gz")
		if err := tarGzApp(*macApp, tarPath); err != nil {
			fmt.Fprintf(os.Stderr, "tar.gz mac app: %v\n", err)
			os.Exit(1)
		}
		data, err := os.ReadFile(tarPath)
		if err != nil {
			fmt.Fprintf(os.Stderr, "read %s: %v\n", tarPath, err)
			os.Exit(1)
		}
		sig := signArtifact(sk, data, "DaTap.app.tar.gz", *version, ts)
		if err := os.WriteFile(tarPath+".sig", []byte(sig), 0o644); err != nil {
			fmt.Fprintf(os.Stderr, "write mac sig: %v\n", err)
			os.Exit(1)
		}
		for _, plat := range []string{"darwin-aarch64", "darwin-x86_64"} {
			manifest.Platforms[plat] = tauriPlatform{
				Signature: sig,
				URL:       fmt.Sprintf("%s/%s/%s/DaTap.app.tar.gz", strings.TrimRight(*baseURL, "/"), *version, plat),
			}
		}
		fmt.Printf("signed %s (%d bytes)\n", tarPath, len(data))
	}

	// 2) Copy & sign Windows NSIS setup
	if data, err := os.ReadFile(*winSetup); err == nil {
		winOut := filepath.Join(*outDir, "DaTap-setup.exe")
		if err := os.WriteFile(winOut, data, 0o644); err != nil {
			fmt.Fprintf(os.Stderr, "write %s: %v\n", winOut, err)
			os.Exit(1)
		}
		sig := signArtifact(sk, data, "DaTap-setup.exe", *version, ts)
		if err := os.WriteFile(winOut+".sig", []byte(sig), 0o644); err != nil {
			fmt.Fprintf(os.Stderr, "write win sig: %v\n", err)
			os.Exit(1)
		}
		manifest.Platforms["windows-x86_64"] = tauriPlatform{
			Signature: sig,
			URL:       fmt.Sprintf("%s/%s/windows-x86_64/DaTap-setup.exe", strings.TrimRight(*baseURL, "/"), *version),
		}
		fmt.Printf("signed %s (%d bytes)\n", winOut, len(data))
	}

	rawManifest, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		fmt.Fprintf(os.Stderr, "marshal latest.json: %v\n", err)
		os.Exit(1)
	}
	manifestPath := filepath.Join(*outDir, "latest.json")
	if err := os.WriteFile(manifestPath, rawManifest, 0o644); err != nil {
		fmt.Fprintf(os.Stderr, "write latest.json: %v\n", err)
		os.Exit(1)
	}
	fmt.Printf("wrote %s\n", manifestPath)
}
