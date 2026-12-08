// Command scene-grant-keygen creates an Ed25519 key pair for scene delivery grants.
// Store the private key only in the InRealm secret manager; give the public key
// to the private scene-delivery origin.
package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"log"
)

func main() {
	publicKey, privateKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		log.Fatal(err)
	}
	fmt.Printf("INREALM_SCENE_GRANT_SIGNING_KEY=%s\n", base64.StdEncoding.EncodeToString(privateKey))
	fmt.Printf("SCENE_GRANT_VERIFY_PUBLIC_KEY=%s\n", base64.StdEncoding.EncodeToString(publicKey))
	fmt.Println("Keep the private key secret. The delivery origin receives only the public key.")
}
