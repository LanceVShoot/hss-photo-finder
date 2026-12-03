// sign: release signing for Photo Finder updates.
//
//	go run ./tools/sign keygen <private-key-file>   create a key (prints the public key for pubkey.go)
//	go run ./tools/sign sign <private-key-file> <file>   print the base64 signature of <file>
//	go run ./tools/sign verify <public-key-b64> <file> <sig-file>
package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"os"
	"strings"
)

func main() {
	if len(os.Args) < 3 {
		fmt.Fprintln(os.Stderr, "usage: sign keygen KEYFILE | sign sign KEYFILE FILE | sign verify PUBKEY FILE SIGFILE")
		os.Exit(2)
	}
	switch os.Args[1] {
	case "keygen":
		if _, err := os.Stat(os.Args[2]); err == nil {
			die("refusing to overwrite existing key " + os.Args[2])
		}
		pub, priv, err := ed25519.GenerateKey(rand.Reader)
		check(err)
		check(os.WriteFile(os.Args[2], []byte(base64.StdEncoding.EncodeToString(priv.Seed())+"\n"), 0o600))
		fmt.Println(base64.StdEncoding.EncodeToString(pub))
	case "sign":
		seed := readB64(os.Args[2])
		msg, err := os.ReadFile(os.Args[3])
		check(err)
		fmt.Println(base64.StdEncoding.EncodeToString(ed25519.Sign(ed25519.NewKeyFromSeed(seed), msg)))
	case "verify":
		pub, err := base64.StdEncoding.DecodeString(os.Args[2])
		check(err)
		msg, err := os.ReadFile(os.Args[3])
		check(err)
		sig := readB64(os.Args[4])
		if !ed25519.Verify(pub, msg, sig) {
			die("signature INVALID")
		}
		fmt.Println("signature OK")
	default:
		die("unknown command " + os.Args[1])
	}
}

func readB64(p string) []byte {
	b, err := os.ReadFile(p)
	check(err)
	out, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(b)))
	check(err)
	return out
}

func check(err error) {
	if err != nil {
		die(err.Error())
	}
}

func die(msg string) { fmt.Fprintln(os.Stderr, msg); os.Exit(1) }
