package scenedelivery

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/danggiatri6-spec/inrealm/internal/world"
)

const (
	maxManifestBytes = 64 << 10
	maxGLBBytes = 512 << 20
	maxCollisionBytes = 4 << 20
	maxHeightmapBytes = 16 << 20
)

var (
	uuidRE = regexp.MustCompile("(?i)^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$")
	versionRE = regexp.MustCompile("^[A-Za-z0-9][A-Za-z0-9._+-]{0,63}$")
	digestRE = regexp.MustCompile("^[0-9a-f]{64}$")
	sceneIDRE = regexp.MustCompile("^[a-z0-9][a-z0-9_-]{0,95}$")
)

type Handler struct {
	root string
	publicKey ed25519.PublicKey
	registry world.SceneDownloadGrantRegistry
	now func() time.Time
}

func NewHandler(root string, publicKey ed25519.PublicKey) (*Handler, error) {
	if len(publicKey) != ed25519.PublicKeySize {
		return nil, errors.New("scene origin requires an Ed25519 public key")
	}
	if strings.TrimSpace(root) == "" {
		return nil, errors.New("scene origin storage root is required")
	}
	abs, err := filepath.Abs(root)
	if err != nil { return nil, fmt.Errorf("resolve scene storage root: %w", err) }
	info, err := os.Lstat(abs)
	if err != nil { return nil, fmt.Errorf("stat scene storage root: %w", err) }
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return nil, errors.New("scene storage root must be a real directory, not a symlink")
	}
	return &Handler{root: abs, publicKey: append(ed25519.PublicKey(nil), publicKey...), now: time.Now}, nil
}

// NewHandlerWithRegistry configures the mandatory online grant check. The
// standalone origin must not serve private bytes with signature-only validation.
func NewHandlerWithRegistry(root string, publicKey ed25519.PublicKey, registry world.SceneDownloadGrantRegistry) (*Handler, error) {
	if registry == nil {
		return nil, world.ErrSceneGrantRegistryUnavailable
	}
	handler, err := NewHandler(root, publicKey)
	if err != nil {
		return nil, err
	}
	handler.registry = registry
	return handler, nil
}

func (h *Handler) Register(mux *http.ServeMux) {
	mux.HandleFunc("GET /v1/worlds/{worldID}/packages/{packageID}/{version}/manifest", h.manifest)
	mux.HandleFunc("GET /v1/worlds/{worldID}/packages/{packageID}/{version}/assets/{assetPath...}", h.asset)
}

func (h *Handler) claims(w http.ResponseWriter, r *http.Request) (world.SceneDownloadGrantClaims, bool) {
	const prefix = "Bearer "
	header := r.Header.Get("Authorization")
	if !strings.HasPrefix(header, prefix) || strings.TrimSpace(strings.TrimPrefix(header, prefix)) == "" ||
		strings.Contains(strings.TrimPrefix(header, prefix), " ") {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return world.SceneDownloadGrantClaims{}, false
	}
	claims, err := world.VerifySceneDownloadGrantWithRegistry(r.Context(),
		strings.TrimPrefix(header, prefix), h.publicKey, h.now().UTC(), h.registry)
	if err != nil {
		if errors.Is(err, world.ErrSceneGrantRegistryUnavailable) {
			http.Error(w, "authorization registry unavailable", http.StatusServiceUnavailable)
		} else {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
		}
		return world.SceneDownloadGrantClaims{}, false
	}
	worldID, packageID, version := r.PathValue("worldID"), r.PathValue("packageID"), r.PathValue("version")
	if !uuidRE.MatchString(worldID) || !uuidRE.MatchString(packageID) || !versionRE.MatchString(version) ||
		claims.WorldID != worldID || claims.PackageID != packageID || claims.Version != version {
		http.Error(w, "forbidden", http.StatusForbidden)
		return world.SceneDownloadGrantClaims{}, false
	}
	return claims, true
}

type manifestV1 struct {
	SchemaVersion int `json:"schema_version"`
	SceneID string `json:"scene_id"`
	SceneVersion string `json:"scene_version"`
	SceneFile string `json:"scene_file"`
	SceneSHA256 string `json:"scene_sha256"`
	CoordinateSystem string `json:"coordinate_system"`
	CollisionFile string `json:"collision_file"`
	CollisionSHA256 string `json:"collision_sha256"`
	HeightmapFile string `json:"heightmap_file"`
	HeightmapSHA256 string `json:"heightmap_sha256"`
	SpawnX float64 `json:"spawn_x"`
	SpawnY float64 `json:"spawn_y"`
	SpawnZ float64 `json:"spawn_z"`
	SpawnYaw float64 `json:"spawn_yaw"`
	GroundZ float64 `json:"ground_z"`
	License string `json:"license"`
	Source string `json:"source"`
}

func decodeManifest(data []byte, claims world.SceneDownloadGrantClaims) (manifestV1, error) {
	var m manifestV1
	decoder := json.NewDecoder(strings.NewReader(string(data)))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&m); err != nil { return m, fmt.Errorf("decode scene manifest: %w", err) }
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF { return m, errors.New("scene manifest contains trailing JSON") }
	if m.SchemaVersion != 1 || !sceneIDRE.MatchString(m.SceneID) || m.SceneID != claims.SceneID || m.SceneVersion != claims.Version ||
		!strings.HasSuffix(m.SceneFile, ".glb") || !digestRE.MatchString(m.SceneSHA256) ||
		(m.CoordinateSystem != "gltf_y_up" && m.CoordinateSystem != "sl_z_up") ||
		strings.TrimSpace(m.License) == "" || strings.TrimSpace(m.Source) == "" {
		return m, errors.New("scene manifest does not match the signed package claims or v1 schema")
	}
	if err := validateRelativeAsset(m.SceneFile); err != nil { return m, err }
	if m.CollisionFile != "" {
		if err := validateRelativeAsset(m.CollisionFile); err != nil { return m, err }
		if !strings.HasSuffix(m.CollisionFile, ".csv") || m.CollisionFile == m.SceneFile { return m, errors.New("collision file must be a distinct CSV asset") }
		if !digestRE.MatchString(m.CollisionSHA256) { return m, errors.New("collision asset digest is missing or invalid") }
	} else if m.CollisionSHA256 != "" { return m, errors.New("collision digest provided without collision file") }
	if m.HeightmapFile != "" {
		if err := validateRelativeAsset(m.HeightmapFile); err != nil { return m, err }
		if !strings.HasSuffix(m.HeightmapFile, ".csv") || m.HeightmapFile == m.SceneFile || m.HeightmapFile == m.CollisionFile { return m, errors.New("heightmap file must be a distinct CSV asset") }
		if !digestRE.MatchString(m.HeightmapSHA256) { return m, errors.New("heightmap asset digest is missing or invalid") }
	} else if m.HeightmapSHA256 != "" { return m, errors.New("heightmap digest provided without heightmap file") }
	return m, nil
}

func validateRelativeAsset(name string) error {
	if name == "" || strings.ContainsAny(name, "\\\x00") || strings.HasPrefix(name, "/") ||
		path.Clean(name) != name || name == "." || strings.HasPrefix(name, "../") ||
		strings.Contains(name, ":") || strings.HasPrefix(name, "//") {
		return errors.New("asset path must be a normalized package-relative path")
	}
	for _, part := range strings.Split(name, "/") {
		if part == "" || part == "." || part == ".." { return errors.New("asset path contains an invalid segment") }
	}
	return nil
}

func (h *Handler) packageDir(claims world.SceneDownloadGrantClaims) string {
	return filepath.Join(h.root, claims.WorldID, claims.PackageID, claims.Version)
}

func (h *Handler) openPackageFile(claims world.SceneDownloadGrantClaims, relative string, max int64) (*os.File, int64, error) {
	if err := validateRelativeAsset(relative); err != nil { return nil, 0, err }
	rootResolved, err := filepath.EvalSymlinks(h.root)
	if err != nil { return nil, 0, err }
	baseResolved, err := filepath.EvalSymlinks(h.packageDir(claims))
	if err != nil { return nil, 0, err }
	baseFromRoot, err := filepath.Rel(rootResolved, baseResolved)
	if err != nil || baseFromRoot == "." || baseFromRoot == ".." || strings.HasPrefix(baseFromRoot, ".."+string(filepath.Separator)) {
		return nil, 0, errors.New("package directory resolves outside the configured storage root")
	}
	target := filepath.Join(baseResolved, filepath.FromSlash(relative))
	resolved, err := filepath.EvalSymlinks(target)
	if err != nil { return nil, 0, err }
	rel, err := filepath.Rel(baseResolved, resolved)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return nil, 0, errors.New("asset resolves outside the package directory")
	}
	file, err := os.Open(resolved)
	if err != nil { return nil, 0, err }
	info, err := file.Stat()
	if err != nil { file.Close(); return nil, 0, err }
	if !info.Mode().IsRegular() || info.Size() < 0 || info.Size() > max {
		file.Close()
		return nil, 0, errors.New("asset is not a regular file or exceeds its size limit")
	}
	return file, info.Size(), nil
}

func hashAndRewind(file *os.File, size int64, expected string) error {
	hash := sha256.New()
	n, err := io.Copy(hash, io.LimitReader(file, size+1))
	if err != nil { return err }
	if n != size { return errors.New("asset size changed while reading") }
	if hex.EncodeToString(hash.Sum(nil)) != expected { return errors.New("asset digest mismatch") }
	_, err = file.Seek(0, io.SeekStart)
	return err
}

func (h *Handler) readManifest(claims world.SceneDownloadGrantClaims) ([]byte, manifestV1, error) {
	file, size, err := h.openPackageFile(claims, "scene_manifest.json", maxManifestBytes)
	if err != nil { return nil, manifestV1{}, err }
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, maxManifestBytes+1))
	if err != nil { return nil, manifestV1{}, err }
	if int64(len(data)) != size || len(data) > maxManifestBytes { return nil, manifestV1{}, errors.New("manifest size changed or exceeds limit") }
	sum := sha256.Sum256(data)
	if hex.EncodeToString(sum[:]) != claims.ManifestSHA256 { return nil, manifestV1{}, errors.New("manifest digest mismatch") }
	m, err := decodeManifest(data, claims)
	if err != nil { return nil, manifestV1{}, err }
	return data, m, nil
}

func requireGET(w http.ResponseWriter, r *http.Request) bool {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return false
	}
	return true
}

func (h *Handler) manifest(w http.ResponseWriter, r *http.Request) {
	if !requireGET(w, r) { return }
	claims, ok := h.claims(w, r); if !ok { return }
	data, _, err := h.readManifest(claims)
	if err != nil { http.Error(w, "scene manifest unavailable or invalid", http.StatusNotFound); return }
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Length", fmt.Sprintf("%d", len(data)))
	w.Header().Set("Cache-Control", "private, no-store")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}

func (h *Handler) asset(w http.ResponseWriter, r *http.Request) {
	if !requireGET(w, r) { return }
	claims, ok := h.claims(w, r); if !ok { return }
	assetPath := r.PathValue("assetPath")
	if err := validateRelativeAsset(assetPath); err != nil { http.Error(w, "invalid asset path", http.StatusBadRequest); return }
	_, m, err := h.readManifest(claims)
	if err != nil { http.Error(w, "scene manifest unavailable or invalid", http.StatusNotFound); return }
	var expected string
	var limit int64
	switch assetPath {
	case m.SceneFile:
		expected, limit = m.SceneSHA256, maxGLBBytes
	case m.CollisionFile:
		if m.CollisionFile != "" { expected, limit = m.CollisionSHA256, maxCollisionBytes }
	case m.HeightmapFile:
		if m.HeightmapFile != "" { expected, limit = m.HeightmapSHA256, maxHeightmapBytes }
	}
	if expected == "" { http.Error(w, "asset is not declared by the signed package manifest", http.StatusNotFound); return }
	file, size, err := h.openPackageFile(claims, assetPath, limit)
	if err != nil { http.Error(w, "asset not found or invalid", http.StatusNotFound); return }
	defer file.Close()
	if err := hashAndRewind(file, size, expected); err != nil { http.Error(w, "asset integrity check failed", http.StatusUnprocessableEntity); return }
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Length", fmt.Sprintf("%d", size))
	w.Header().Set("Cache-Control", "private, no-store")
	w.WriteHeader(http.StatusOK)
	_, _ = io.CopyN(w, file, size)
}
