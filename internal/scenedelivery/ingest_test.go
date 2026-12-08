package scenedelivery

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
)

func makeIngestSource(t *testing.T, root string) ([]byte, []byte) {
	t.Helper()
	scene := []byte("ingest-glb")
	if err := os.MkdirAll(filepath.Join(root, "scene"), 0o750); err != nil { t.Fatal(err) }
	if err := os.WriteFile(filepath.Join(root, "scene", "main.glb"), scene, 0o640); err != nil { t.Fatal(err) }
	manifest := map[string]any{
		"schema_version": 1, "scene_id": "forest", "scene_version": "1.0.0",
		"scene_file": "scene/main.glb", "scene_sha256": digest(scene),
		"coordinate_system": "gltf_y_up", "spawn_x": 0.0, "spawn_y": 0.0,
		"spawn_z": 0.0, "spawn_yaw": 0.0, "ground_z": 0.0,
		"license": "CC0-1.0", "source": "test fixture",
	}
	data, err := json.Marshal(manifest)
	if err != nil { t.Fatal(err) }
	if err := os.WriteFile(filepath.Join(root, "scene_manifest.json"), data, 0o640); err != nil { t.Fatal(err) }
	return data, scene
}

func TestIngestPackageValidatesAndAtomicallyStages(t *testing.T) {
	source := t.TempDir()
	manifest, scene := makeIngestSource(t, source)
	storage := t.TempDir()
	got, err := IngestPackage(source, storage, testWorldID, testPackageID, "1.0.0")
	if err != nil { t.Fatal(err) }
	if got != digest(manifest) { t.Fatalf("manifest digest = %s, want %s", got, digest(manifest)) }
	final := filepath.Join(storage, testWorldID, testPackageID, "1.0.0")
	stagedManifest, err := os.ReadFile(filepath.Join(final, "scene_manifest.json"))
	if err != nil { t.Fatal(err) }
	stagedScene, err := os.ReadFile(filepath.Join(final, "scene", "main.glb"))
	if err != nil { t.Fatal(err) }
	if string(stagedManifest) != string(manifest) || string(stagedScene) != string(scene) { t.Fatal("staged package bytes differ from validated source") }
	if _, err := IngestPackage(source, storage, testWorldID, testPackageID, "1.0.0"); err == nil { t.Fatal("immutable package version was overwritten") }
}

func TestIngestPackageRejectsDigestMismatchWithoutPublishing(t *testing.T) {
	source := t.TempDir()
	makeIngestSource(t, source)
	if err := os.WriteFile(filepath.Join(source, "scene", "main.glb"), []byte("tampered"), 0o640); err != nil { t.Fatal(err) }
	storage := t.TempDir()
	if _, err := IngestPackage(source, storage, testWorldID, testPackageID, "1.0.0"); err == nil { t.Fatal("digest mismatch unexpectedly accepted") }
	if _, err := os.Stat(filepath.Join(storage, testWorldID, testPackageID, "1.0.0")); !os.IsNotExist(err) { t.Fatal("invalid package was published") }
}

func TestIngestPackageRejectsUndeclaredFiles(t *testing.T) {
	source := t.TempDir()
	makeIngestSource(t, source)
	if err := os.WriteFile(filepath.Join(source, "unlisted.txt"), []byte("unexpected"), 0o640); err != nil { t.Fatal(err) }
	if _, err := IngestPackage(source, t.TempDir(), testWorldID, testPackageID, "1.0.0"); err == nil { t.Fatal("undeclared file unexpectedly accepted") }
}

func TestIngestPackageRejectsSymlinks(t *testing.T) {
	if os.PathSeparator == '\\' { t.Skip("symlink behavior differs on Windows") }
	source := t.TempDir()
	makeIngestSource(t, source)
	outside := filepath.Join(t.TempDir(), "outside")
	if err := os.WriteFile(outside, []byte("outside"), 0o640); err != nil { t.Fatal(err) }
	if err := os.Symlink(outside, filepath.Join(source, "linked.glb")); err != nil { t.Skipf("symlink unavailable: %v", err) }
	if _, err := IngestPackage(source, t.TempDir(), testWorldID, testPackageID, "1.0.0"); err == nil { t.Fatal("symlink unexpectedly accepted") }
}


func TestIngestPackageRejectsSymlinkedStorageParent(t *testing.T) {
	if os.PathSeparator == '\\' { t.Skip("symlink behavior differs on Windows") }
	source := t.TempDir()
	makeIngestSource(t, source)
	storage := t.TempDir()
	inside := filepath.Join(storage, "alternate")
	if err := os.Mkdir(inside, 0o750); err != nil { t.Fatal(err) }
	if err := os.Symlink(inside, filepath.Join(storage, testWorldID)); err != nil { t.Skipf("symlink unavailable: %v", err) }
	if _, err := IngestPackage(source, storage, testWorldID, testPackageID, "1.0.0"); err == nil {
		t.Fatal("symlinked storage parent unexpectedly accepted")
	}
}


func TestConcurrentIngestPublishesOnlyOneImmutableVersion(t *testing.T) {
	source := t.TempDir()
	makeIngestSource(t, source)
	storage := t.TempDir()
	var wg sync.WaitGroup
	errs := make(chan error, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := IngestPackage(source, storage, testWorldID, testPackageID, "1.0.0")
			errs <- err
		}()
	}
	wg.Wait()
	close(errs)
	successes, failures := 0, 0
	for err := range errs {
		if err == nil { successes++ } else { failures++ }
	}
	if successes != 1 || failures != 1 {
		t.Fatalf("concurrent ingestion results: successes=%d failures=%d", successes, failures)
	}
	if _, err := os.Stat(filepath.Join(storage, testWorldID, testPackageID, "1.0.0", "scene_manifest.json")); err != nil {
		t.Fatalf("published manifest missing: %v", err)
	}
}


func TestIngestPackageRejectsExcessiveFilesystemEntries(t *testing.T) {
	source := t.TempDir()
	makeIngestSource(t, source)
	for i := 0; i < maxPackageEntries; i++ {
		name := filepath.Join(source, "extra", fmt.Sprintf("entry-%03d", i))
		if err := os.MkdirAll(filepath.Dir(name), 0o750); err != nil { t.Fatal(err) }
		if err := os.WriteFile(name, []byte("x"), 0o640); err != nil { t.Fatal(err) }
	}
	if _, err := IngestPackage(source, t.TempDir(), testWorldID, testPackageID, "1.0.0"); err == nil {
		t.Fatal("package with excessive filesystem entries unexpectedly accepted")
	}
}

func TestIngestPackageRejectsExcessivePathDepth(t *testing.T) {
	source := t.TempDir()
	makeIngestSource(t, source)
	deep := source
	for i := 0; i < maxPackageDepth; i++ {
		deep = filepath.Join(deep, fmt.Sprintf("d%d", i))
	}
	if err := os.MkdirAll(deep, 0o750); err != nil { t.Fatal(err) }
	if err := os.WriteFile(filepath.Join(deep, "unexpected.bin"), []byte("x"), 0o640); err != nil { t.Fatal(err) }
	if _, err := IngestPackage(source, t.TempDir(), testWorldID, testPackageID, "1.0.0"); err == nil {
		t.Fatal("package with excessive path depth unexpectedly accepted")
	}
}
