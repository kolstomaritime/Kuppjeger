//go:build ignore

// Builds a signed Kuppjeger update file.
// go run tools/sign/main.go -key keys/kuppjeger-signing.key -exe Kuppjeger.exe -version 1.1.0 -notes "..." -out Kuppjeger-1.1.0.kjup
package main

import (
	"archive/zip"
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"strings"
	"time"
)

func main() {
	key := flag.String("key", "", "signing key file")
	exe := flag.String("exe", "", "Kuppjeger.exe to package")
	ver := flag.String("version", "", "version, e.g. 1.1.0")
	notes := flag.String("notes", "", "what's new")
	out := flag.String("out", "", "output .kjup")
	flag.Parse()
	kb, err := os.ReadFile(*key)
	check(err)
	lines := strings.Split(strings.TrimSpace(string(kb)), "\n")
	seed, err := base64.StdEncoding.DecodeString(strings.TrimSpace(lines[len(lines)-1]))
	check(err)
	exeB, err := os.ReadFile(*exe)
	check(err)
	sum := sha256.Sum256(exeB)
	m := map[string]string{"app": "Kuppjeger", "version": *ver, "notes": *notes, "exeSha256": hex.EncodeToString(sum[:]), "released": time.Now().Format("2006-01-02")}
	mb, _ := json.MarshalIndent(m, "", "  ")
	sig := ed25519.Sign(ed25519.NewKeyFromSeed(seed), mb)
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, f := range []struct {
		n string
		b []byte
	}{{"manifest.json", mb}, {"manifest.sig", []byte(base64.StdEncoding.EncodeToString(sig))}, {"Kuppjeger.exe", exeB}} {
		w, _ := zw.Create(f.n)
		w.Write(f.b)
	}
	check(zw.Close())
	check(os.WriteFile(*out, buf.Bytes(), 0o644))
	fmt.Println("wrote", *out, "public key", base64.StdEncoding.EncodeToString(ed25519.NewKeyFromSeed(seed).Public().(ed25519.PublicKey)))
}

func check(err error) {
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
