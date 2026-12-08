package main

import (
	"flag"
	"fmt"
	"log"

	"github.com/danggiatri6-spec/inrealm/internal/scenedelivery"
)

func main() {
	source := flag.String("source", "", "trusted local package directory containing scene_manifest.json and declared assets")
	root := flag.String("root", "", "private scene storage root")
	worldID := flag.String("world", "", "world UUID")
	packageID := flag.String("package", "", "scene package UUID")
	version := flag.String("version", "", "immutable package version")
	flag.Parse()
	if *source == "" || *root == "" || *worldID == "" || *packageID == "" || *version == "" {
		flag.Usage()
		log.Fatal("all flags are required")
	}
	digest, err := scenedelivery.IngestPackage(*source, *root, *worldID, *packageID, *version)
	if err != nil { log.Fatalf("scene package ingestion rejected: %v", err) }
	fmt.Printf("scene package staged successfully; manifest_sha256=%s\n", digest)
}
