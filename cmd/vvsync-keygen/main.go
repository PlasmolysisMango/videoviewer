// Command vvsync-keygen creates an X25519 key pair for the sync service.
// The private key stays on the server; only the public key is embedded in the
// app (pkg/synccrypto/embedded_pubkey.json). The command never prints secrets.
package main

import (
	"flag"
	"fmt"
	"log"
	"os"
	"path/filepath"

	"videoviewer/pkg/synccrypto"
)

func main() {
	out := flag.String("out", "", "directory for <kid>.json private key")
	pub := flag.String("pub", "", "public key output file (default <out>/<kid>.pub.json)")
	flag.Parse()
	if *out == "" {
		log.Fatal("-out is required")
	}
	kid, priv, publicKey, err := synccrypto.NewKeyPair()
	if err != nil {
		log.Fatalf("generate key: %v", err)
	}
	privPath, err := synccrypto.WritePrivateKey(*out, kid, priv)
	if err != nil {
		log.Fatalf("write private key: %v", err)
	}
	pubPath := *pub
	if pubPath == "" {
		pubPath = filepath.Join(*out, kid+".pub.json")
	}
	if dir := filepath.Dir(pubPath); dir != "." && dir != "" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			log.Fatalf("create public key dir: %v", err)
		}
	}
	if err := synccrypto.WritePublicFile(pubPath, kid, publicKey); err != nil {
		log.Fatalf("write public key: %v", err)
	}
	fmt.Printf("kid=%s\nprivate=%s\npublic=%s\n", kid, privPath, pubPath)
}
