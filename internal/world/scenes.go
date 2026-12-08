package world

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

var sceneIDPattern = regexp.MustCompile("^[a-z0-9][a-z0-9_-]{0,95}$")
var sha256Pattern = regexp.MustCompile("^[0-9a-f]{64}$")
var dnsHostPattern = regexp.MustCompile("(?i)^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?(?:\\.[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?)*$")

type ScenePackage struct {
	ID string `json:"id"`
	WorldID string `json:"world_id"`
	SceneID string `json:"scene_id"`
	Version string `json:"version"`
	Name string `json:"name"`
	Description string `json:"description"`
	AccessPolicy string `json:"access_policy"`
	ManifestURL string `json:"-"`
	ManifestSHA256 string `json:"manifest_sha256"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

type PublishScenePackageInput struct {
	PackageID string `json:"package_id,omitempty"`
	SceneID string `json:"scene_id"`
	Version string `json:"version"`
	Name string `json:"name"`
	Description string `json:"description"`
	AccessPolicy string `json:"access_policy"`
	ManifestURL string `json:"manifest_url"`
	ManifestSHA256 string `json:"manifest_sha256"`
}

type ScenePackageStore interface {
	ListScenePackages(ctx context.Context, worldID string) ([]ScenePackage, error)
	PublishScenePackage(ctx context.Context, ownerID, worldID string, in PublishScenePackageInput) (ScenePackage, error)
}

var (
	ErrScenePackageConflict = errors.New("scene package version already exists")
	ErrScenePackageForbidden = errors.New("only world owner can publish scene packages")
)

func validateScenePackageInput(in PublishScenePackageInput) error {
	in.PackageID = strings.TrimSpace(in.PackageID)
	in.SceneID = strings.TrimSpace(in.SceneID)
	in.Version = strings.TrimSpace(in.Version)
	in.Name = strings.TrimSpace(in.Name)
	in.Description = strings.TrimSpace(in.Description)
	in.ManifestURL = strings.TrimSpace(in.ManifestURL)
	in.ManifestSHA256 = strings.TrimSpace(in.ManifestSHA256)
	if in.PackageID != "" && !uuidPattern.MatchString(in.PackageID) {
		return errors.New("package_id must be a UUID when provided")
	}
	if !sceneIDPattern.MatchString(in.SceneID) {
		return errors.New("scene_id must be lowercase letters, digits, underscore or hyphen (max 96)")
	}
	if in.Version == "" || len(in.Version) > 64 {
		return errors.New("version must be 1 to 64 characters")
	}
	if in.Name == "" || len(in.Name) > 120 {
		return errors.New("name must be 1 to 120 characters")
	}
	if in.AccessPolicy != "" && in.AccessPolicy != "world_access" && in.AccessPolicy != "entitlement" {
		return errors.New("access_policy must be world_access or entitlement")
	}
	if len(in.Description) > 1000 {
		return errors.New("description must be at most 1000 characters")
	}
	if !sha256Pattern.MatchString(in.ManifestSHA256) {
		return errors.New("manifest_sha256 must be 64 lowercase hexadecimal characters")
	}
	// manifest_url is retained only for legacy metadata compatibility. New
	// privately ingested packages leave it empty and are served by scene-origin.
	if in.ManifestURL != "" {
		u, err := url.Parse(in.ManifestURL)
		if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil ||
			u.Fragment != "" || strings.ContainsAny(in.ManifestURL, "\\ \t\r\n") {
			return errors.New("manifest_url must be empty or an absolute HTTPS URL without credentials, whitespace or fragment")
		}
		hostname := u.Hostname()
		if net.ParseIP(hostname) == nil && !dnsHostPattern.MatchString(hostname) {
			return errors.New("manifest_url must contain a valid DNS hostname or IP address")
		}
		if port := u.Port(); port != "" {
			portNumber, parseErr := strconv.Atoi(port)
			if parseErr != nil || portNumber < 1 || portNumber > 65535 {
				return errors.New("manifest_url contains an invalid port")
			}
		}
	}
	return nil
}

func (s SQLStore) ListScenePackages(ctx context.Context, worldID string) ([]ScenePackage, error) {
	query := "SELECT p.id::text, p.world_id::text, p.scene_id, p.version, p.name, " +
		"p.description, p.access_policy, p.manifest_url, p.manifest_sha256, p.created_at, p.updated_at " +
		"FROM world_scene_packages p JOIN worlds w ON w.id = p.world_id " +
		"WHERE p.world_id = $1 AND p.status = 'published' AND w.lifecycle_state = 'active' " +
		"ORDER BY p.name, p.scene_id, p.version DESC"
	rows, err := s.DB.QueryContext(ctx, query, worldID)
	if err != nil {
		return nil, fmt.Errorf("list scene packages: %w", err)
	}
	defer rows.Close()
	items := make([]ScenePackage, 0)
	for rows.Next() {
		var item ScenePackage
		if err := rows.Scan(&item.ID, &item.WorldID, &item.SceneID, &item.Version, &item.Name,
			&item.Description, &item.AccessPolicy, &item.ManifestURL, &item.ManifestSHA256, &item.CreatedAt, &item.UpdatedAt); err != nil {
			return nil, fmt.Errorf("scan scene package: %w", err)
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate scene packages: %w", err)
	}
	return items, nil
}

func (s SQLStore) PublishScenePackage(ctx context.Context, ownerID, worldID string, in PublishScenePackageInput) (ScenePackage, error) {
	if err := validateScenePackageInput(in); err != nil {
		return ScenePackage{}, err
	}
	query := "INSERT INTO world_scene_packages " +
		"(id, world_id, scene_id, version, name, description, access_policy, manifest_url, manifest_sha256, published_by) " +
		"SELECT COALESCE(NULLIF($3, '')::uuid, gen_random_uuid()), w.id, $4, $5, $6, $7, $8, $9, $10, $2 FROM worlds w " +
		"WHERE w.id = $1 AND w.owner_user_id = $2 AND w.lifecycle_state <> 'archived' " +
		"RETURNING id::text, world_id::text, scene_id, version, name, description, " +
		"access_policy, manifest_url, manifest_sha256, created_at, updated_at"
	var item ScenePackage
	err := s.DB.QueryRowContext(ctx, query, worldID, ownerID, strings.TrimSpace(in.PackageID), strings.TrimSpace(in.SceneID),
		strings.TrimSpace(in.Version), strings.TrimSpace(in.Name), strings.TrimSpace(in.Description),
		normalizeSceneAccessPolicy(in.AccessPolicy), strings.TrimSpace(in.ManifestURL), strings.TrimSpace(in.ManifestSHA256)).Scan(
		&item.ID, &item.WorldID, &item.SceneID, &item.Version, &item.Name, &item.Description,
		&item.AccessPolicy, &item.ManifestURL, &item.ManifestSHA256, &item.CreatedAt, &item.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		var exists bool
		if checkErr := s.DB.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM worlds WHERE id=$1)", worldID).Scan(&exists); checkErr != nil {
			return ScenePackage{}, checkErr
		}
		if !exists {
			return ScenePackage{}, ErrNotFound
		}
		return ScenePackage{}, ErrScenePackageForbidden
	}
	if err != nil {
		var stateErr interface{ SQLState() string }
		if errors.As(err, &stateErr) && stateErr.SQLState() == "23505" {
			return ScenePackage{}, ErrScenePackageConflict
		}
		return ScenePackage{}, fmt.Errorf("publish scene package: %w", err)
	}
	return item, nil
}

func normalizeSceneAccessPolicy(policy string) string {
	if policy == "" { return "world_access" }
	return policy
}
