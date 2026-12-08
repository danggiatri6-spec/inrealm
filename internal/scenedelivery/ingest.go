package scenedelivery

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/danggiatri6-spec/inrealm/internal/world"
)

// IngestPackage validates a complete package directory and atomically stages an
// immutable copy at <root>/<world>/<package>/<version>. The source must be a
// trusted local directory; this function never fetches publisher URLs.
const (
	maxPackageEntries = 256
	maxPackageDepth = 16
	maxPackageBytes int64 = maxGLBBytes + maxCollisionBytes + maxHeightmapBytes + maxManifestBytes
)

func IngestPackage(sourceDir, storageRoot, worldID, packageID, version string) (string, error) {
	if !uuidRE.MatchString(worldID) || !uuidRE.MatchString(packageID) || !versionRE.MatchString(version) {
		return "", errors.New("invalid world, package or version identifier")
	}
	sourceAbs, err := filepath.Abs(sourceDir)
	if err != nil { return "", fmt.Errorf("resolve source directory: %w", err) }
	sourceInfo, err := os.Lstat(sourceAbs)
	if err != nil { return "", fmt.Errorf("stat source directory: %w", err) }
	if !sourceInfo.IsDir() || sourceInfo.Mode()&os.ModeSymlink != 0 {
		return "", errors.New("source package must be a real directory, not a symlink")
	}

	manifestPath := filepath.Join(sourceAbs, "scene_manifest.json")
	manifestInfo, err := os.Lstat(manifestPath)
	if err != nil { return "", fmt.Errorf("stat scene manifest: %w", err) }
	if !manifestInfo.Mode().IsRegular() || manifestInfo.Size() <= 0 || manifestInfo.Size() > maxManifestBytes {
		return "", errors.New("scene manifest must be a non-empty regular file no larger than 64 KiB")
	}
	manifestBytes, err := os.ReadFile(manifestPath)
	if err != nil { return "", fmt.Errorf("read scene manifest: %w", err) }
	manifestDigest := sha256.Sum256(manifestBytes)
	manifestSHA := hex.EncodeToString(manifestDigest[:])

	var manifestHeader struct { SceneID string `json:"scene_id"` }
	if err := json.Unmarshal(manifestBytes, &manifestHeader); err != nil { return "", fmt.Errorf("decode scene manifest header: %w", err) }
	claims := world.SceneDownloadGrantClaims{
		WorldID: worldID, PackageID: packageID, SceneID: manifestHeader.SceneID, Version: version,
		ManifestSHA256: manifestSHA, Scope: "scene-package:read",
	}
	manifest, err := decodeManifest(manifestBytes, claims)
	if err != nil { return "", fmt.Errorf("validate scene manifest: %w", err) }

	declared := map[string]int64{
		"scene_manifest.json": maxManifestBytes,
		manifest.SceneFile: maxGLBBytes,
	}
	if manifest.CollisionFile != "" { declared[manifest.CollisionFile] = maxCollisionBytes }
	if manifest.HeightmapFile != "" { declared[manifest.HeightmapFile] = maxHeightmapBytes }

	actual := make(map[string]struct{})
	entryCount := 0
	var totalBytes int64
	err = filepath.WalkDir(sourceAbs, func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil { return walkErr }
		if path == sourceAbs { return nil }
		rel, err := filepath.Rel(sourceAbs, path)
		if err != nil { return err }
		rel = filepath.ToSlash(rel)
		entryCount++
		if entryCount > maxPackageEntries { return fmt.Errorf("package contains more than %d filesystem entries", maxPackageEntries) }
		if err := validateRelativeAsset(rel); err != nil { return fmt.Errorf("invalid package path %q: %w", rel, err) }
		if strings.Count(rel, "/")+1 > maxPackageDepth { return fmt.Errorf("package path exceeds maximum depth of %d: %s", maxPackageDepth, rel) }
		if entry.Type()&os.ModeSymlink != 0 { return fmt.Errorf("package contains symlink: %s", rel) }
		if entry.IsDir() { return nil }
		info, err := entry.Info()
		if err != nil { return err }
		if !info.Mode().IsRegular() { return fmt.Errorf("package contains non-regular file: %s", rel) }
		limit, ok := declared[rel]
		if !ok { return fmt.Errorf("package contains undeclared file: %s", rel) }
		if info.Size() < 0 || info.Size() > limit { return fmt.Errorf("package file exceeds its size limit: %s", rel) }
		totalBytes += info.Size()
		if totalBytes > maxPackageBytes { return fmt.Errorf("package exceeds total size limit of %d bytes", maxPackageBytes) }
		actual[rel] = struct{}{}
		return nil
	})
	if err != nil { return "", fmt.Errorf("inspect package files: %w", err) }
	for name := range declared {
		if _, ok := actual[name]; !ok { return "", fmt.Errorf("declared package file is missing: %s", name) }
	}

	rootAbs, err := filepath.Abs(storageRoot)
	if err != nil { return "", fmt.Errorf("resolve storage root: %w", err) }
	if err := os.MkdirAll(rootAbs, 0o750); err != nil { return "", fmt.Errorf("create storage root: %w", err) }
	rootInfo, err := os.Lstat(rootAbs)
	if err != nil || !rootInfo.IsDir() || rootInfo.Mode()&os.ModeSymlink != 0 {
		return "", errors.New("storage root must be a real directory, not a symlink")
	}
	rootResolved, err := filepath.EvalSymlinks(rootAbs)
	if err != nil { return "", fmt.Errorf("resolve storage root symlinks: %w", err) }

	stagingRoot, err := os.MkdirTemp(rootResolved, ".scene-ingest-")
	if err != nil { return "", fmt.Errorf("create staging directory: %w", err) }
	defer os.RemoveAll(stagingRoot)
	stagedVersion := filepath.Join(stagingRoot, worldID, packageID, version)
	if err := os.MkdirAll(stagedVersion, 0o750); err != nil { return "", fmt.Errorf("create staged package: %w", err) }

	for name, limit := range declared {
		if err := copyVerifiedFile(filepath.Join(sourceAbs, filepath.FromSlash(name)), filepath.Join(stagedVersion, filepath.FromSlash(name)), limit, expectedDigest(name, manifest, manifestSHA)); err != nil {
			return "", fmt.Errorf("stage %s: %w", name, err)
		}
	}

	finalDir := filepath.Join(rootResolved, worldID, packageID, version)
	if _, err := os.Lstat(finalDir); err == nil { return "", errors.New("package version already exists; published versions are immutable") } else if !os.IsNotExist(err) { return "", fmt.Errorf("check package destination: %w", err) }
	parent := filepath.Dir(finalDir)
	if err := ensureRealDirectoryTree(rootResolved, parent); err != nil {
		return "", fmt.Errorf("prepare package parent: %w", err)
	}
	lockPath := filepath.Join(parent, "."+version+".ingest.lock")
	lock, err := os.OpenFile(lockPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		if os.IsExist(err) { return "", errors.New("another ingestion is publishing this package version") }
		return "", fmt.Errorf("acquire package publish lock: %w", err)
	}
	_ = lock.Close()
	defer os.Remove(lockPath)
	if _, err := os.Lstat(finalDir); err == nil {
		return "", errors.New("package version already exists; published versions are immutable")
	} else if !os.IsNotExist(err) {
		return "", fmt.Errorf("recheck package destination: %w", err)
	}
	if err := os.Rename(stagedVersion, finalDir); err != nil { return "", fmt.Errorf("atomically publish package directory: %w", err) }
	return manifestSHA, nil
}

func expectedDigest(name string, m manifestV1, manifestSHA string) string {
	switch name {
	case "scene_manifest.json": return manifestSHA
	case m.SceneFile: return m.SceneSHA256
	case m.CollisionFile: return m.CollisionSHA256
	case m.HeightmapFile: return m.HeightmapSHA256
	default: return ""
	}
}

func copyVerifiedFile(source, destination string, max int64, expected string) error {
	if expected == "" { return errors.New("expected SHA-256 digest is missing") }
	in, err := os.Open(source)
	if err != nil { return err }
	defer in.Close()
	info, err := in.Stat()
	if err != nil { return err }
	if !info.Mode().IsRegular() || info.Size() < 0 || info.Size() > max {
		return errors.New("source file is not regular or exceeds its size limit")
	}
	if err := os.MkdirAll(filepath.Dir(destination), 0o750); err != nil { return err }
	out, err := os.OpenFile(destination, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o640)
	if err != nil { return err }
	hash := sha256.New()
	written, copyErr := io.Copy(io.MultiWriter(out, hash), io.LimitReader(in, max+1))
	if copyErr != nil {
		_ = out.Close()
		return copyErr
	}
	if syncErr := out.Sync(); syncErr != nil {
		_ = out.Close()
		return syncErr
	}
	if closeErr := out.Close(); closeErr != nil { return closeErr }
	if written != info.Size() || written > max { return errors.New("file size changed during staging or exceeded its limit") }
	if hex.EncodeToString(hash.Sum(nil)) != expected { return errors.New("SHA-256 digest mismatch") }
	return nil
}


// ensureRealDirectoryTree creates each component individually and refuses
// symlinks, including symlinks that happen to resolve somewhere inside root.
func ensureRealDirectoryTree(root, target string) error {
	rel, err := filepath.Rel(root, target)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return errors.New("target directory is outside storage root")
	}
	current := root
	for _, component := range strings.Split(rel, string(filepath.Separator)) {
		current = filepath.Join(current, component)
		if err := os.Mkdir(current, 0o750); err != nil && !os.IsExist(err) { return err }
		info, err := os.Lstat(current)
		if err != nil { return err }
		if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("storage path component is not a real directory: %s", component)
		}
	}
	return nil
}
