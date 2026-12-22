package world

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

var (
	ErrCreatorSceneNotFound = errors.New("creator scene project not found")
	ErrCreatorSceneConflict = errors.New("creator scene revision conflict")
)

const MaxCreatorSceneDocumentBytes = 1 << 20

type CreatorSceneProject struct {
	ID              string    `json:"id"`
	OwnerUserID     string    `json:"owner_user_id"`
	Name            string    `json:"name"`
	Description     string    `json:"description"`
	CurrentRevision int64     `json:"current_revision"`
	SourceProjectID string    `json:"source_project_id,omitempty"`
	SourceRevision  int64     `json:"source_revision,omitempty"`
	CreatedAt       time.Time `json:"created_at"`
	UpdatedAt       time.Time `json:"updated_at"`
}

type CreatorSceneRevision struct {
	ProjectID    string          `json:"project_id"`
	Revision     int64           `json:"revision"`
	SchemaVersion string        `json:"schema_version"`
	Document     json.RawMessage `json:"document"`
	DocumentSHA256 string       `json:"document_sha256"`
	CreatedBy    string          `json:"created_by"`
	CreatedAt    time.Time       `json:"created_at"`
}

type CreatorSceneProjectDetail struct {
	Project  CreatorSceneProject  `json:"project"`
	Revision CreatorSceneRevision `json:"revision"`
}

type CreateCreatorSceneInput struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Document    json.RawMessage `json:"document"`
}

type SaveCreatorSceneInput struct {
	ExpectedRevision int64           `json:"expected_revision"`
	Document         json.RawMessage `json:"document"`
}

type SaveAsCreatorSceneInput struct {
	Name           string `json:"name"`
	Description    string `json:"description"`
	SourceRevision int64  `json:"source_revision"`
}

type CreatorSceneProjectStore interface {
	ListCreatorSceneProjects(ctx context.Context, ownerID string) ([]CreatorSceneProject, error)
	GetCreatorSceneProject(ctx context.Context, ownerID, projectID string) (CreatorSceneProjectDetail, error)
	CreateCreatorSceneProject(ctx context.Context, ownerID string, in CreateCreatorSceneInput) (CreatorSceneProjectDetail, error)
	SaveCreatorSceneProject(ctx context.Context, ownerID, projectID string, in SaveCreatorSceneInput) (CreatorSceneProjectDetail, error)
	SaveAsCreatorSceneProject(ctx context.Context, ownerID, projectID string, in SaveAsCreatorSceneInput) (CreatorSceneProjectDetail, error)
}

func validateCreatorSceneDocument(document json.RawMessage) (string, error) {
	if len(document) == 0 || len(document) > MaxCreatorSceneDocumentBytes {
		return "", fmt.Errorf("document must be between 1 byte and %d bytes", MaxCreatorSceneDocumentBytes)
	}
	var object map[string]json.RawMessage
	if err := json.Unmarshal(document, &object); err != nil || object == nil {
		return "", errors.New("document must be a JSON object")
	}
	var schemaVersion string
	if raw, ok := object["schema_version"]; !ok || json.Unmarshal(raw, &schemaVersion) != nil {
		return "", errors.New("document.schema_version is required and must be a string")
	}
	if schemaVersion != strings.TrimSpace(schemaVersion) {
		return "", errors.New("document.schema_version must not contain surrounding whitespace")
	}
	if schemaVersion == "" || len(schemaVersion) > 32 {
		return "", errors.New("document.schema_version must be 1 to 32 characters")
	}
	return schemaVersion, nil
}

func creatorDocumentDigest(documentText string) string {
	sum := sha256.Sum256([]byte(documentText))
	return hex.EncodeToString(sum[:])
}

type SQLCreatorSceneProjectStore struct {
	DB *sql.DB
}

const creatorProjectColumns = `id::text, owner_user_id::text, name, description,
	current_revision, COALESCE(source_project_id::text, ''), COALESCE(source_revision, 0),
	created_at, updated_at`

func scanCreatorSceneProject(row interface{ Scan(...any) error }) (CreatorSceneProject, error) {
	var item CreatorSceneProject
	err := row.Scan(&item.ID, &item.OwnerUserID, &item.Name, &item.Description,
		&item.CurrentRevision, &item.SourceProjectID, &item.SourceRevision,
		&item.CreatedAt, &item.UpdatedAt)
	return item, err
}

func scanCreatorSceneRevision(row interface{ Scan(...any) error }) (CreatorSceneRevision, error) {
	var item CreatorSceneRevision
	var documentText string
	err := row.Scan(&item.ProjectID, &item.Revision, &item.SchemaVersion, &documentText,
		&item.CreatedBy, &item.CreatedAt)
	if err != nil {
		return CreatorSceneRevision{}, err
	}
	item.Document = json.RawMessage(documentText)
	item.DocumentSHA256 = creatorDocumentDigest(documentText)
	return item, nil
}

const creatorRevisionColumns = `project_id::text, revision, schema_version, document::text, created_by::text, created_at`

func (s SQLCreatorSceneProjectStore) ListCreatorSceneProjects(ctx context.Context, ownerID string) ([]CreatorSceneProject, error) {
	rows, err := s.DB.QueryContext(ctx, `
		SELECT `+creatorProjectColumns+`
		FROM creator_scene_projects
		WHERE owner_user_id = $1 AND status = 'draft'
		ORDER BY updated_at DESC, id
	`, ownerID)
	if err != nil {
		return nil, fmt.Errorf("list creator scene projects: %w", err)
	}
	defer rows.Close()
	items := make([]CreatorSceneProject, 0)
	for rows.Next() {
		item, scanErr := scanCreatorSceneProject(rows)
		if scanErr != nil {
			return nil, fmt.Errorf("scan creator scene project: %w", scanErr)
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate creator scene projects: %w", err)
	}
	return items, nil
}

func (s SQLCreatorSceneProjectStore) GetCreatorSceneProject(ctx context.Context, ownerID, projectID string) (CreatorSceneProjectDetail, error) {
	project, err := scanCreatorSceneProject(s.DB.QueryRowContext(ctx, `
		SELECT `+creatorProjectColumns+`
		FROM creator_scene_projects
		WHERE id = $1 AND owner_user_id = $2 AND status = 'draft'
	`, projectID, ownerID))
	if errors.Is(err, sql.ErrNoRows) {
		return CreatorSceneProjectDetail{}, ErrCreatorSceneNotFound
	}
	if err != nil {
		return CreatorSceneProjectDetail{}, fmt.Errorf("get creator scene project: %w", err)
	}
	revision, err := scanCreatorSceneRevision(s.DB.QueryRowContext(ctx, `
		SELECT `+creatorRevisionColumns+`
		FROM creator_scene_project_revisions
		WHERE project_id = $1 AND revision = $2
	`, project.ID, project.CurrentRevision))
	if err != nil {
		return CreatorSceneProjectDetail{}, fmt.Errorf("get current creator scene revision: %w", err)
	}
	return CreatorSceneProjectDetail{Project: project, Revision: revision}, nil
}

func (s SQLCreatorSceneProjectStore) CreateCreatorSceneProject(ctx context.Context, ownerID string, in CreateCreatorSceneInput) (CreatorSceneProjectDetail, error) {
	schemaVersion, err := validateCreatorSceneDocument(in.Document)
	if err != nil {
		return CreatorSceneProjectDetail{}, err
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return CreatorSceneProjectDetail{}, fmt.Errorf("begin creator scene creation: %w", err)
	}
	defer tx.Rollback()

	project, err := scanCreatorSceneProject(tx.QueryRowContext(ctx, `
		INSERT INTO creator_scene_projects (owner_user_id, name, description, current_revision)
		VALUES ($1, $2, $3, 1)
		RETURNING `+creatorProjectColumns, ownerID, strings.TrimSpace(in.Name), strings.TrimSpace(in.Description)))
	if err != nil {
		return CreatorSceneProjectDetail{}, fmt.Errorf("insert creator scene project: %w", err)
	}
	revision, err := scanCreatorSceneRevision(tx.QueryRowContext(ctx, `
		INSERT INTO creator_scene_project_revisions
			(project_id, revision, schema_version, document, created_by)
		VALUES ($1, 1, $2, $3::jsonb, $4)
		RETURNING `+creatorRevisionColumns, project.ID, schemaVersion, string(in.Document), ownerID))
	if err != nil {
		return CreatorSceneProjectDetail{}, fmt.Errorf("insert initial creator scene revision: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return CreatorSceneProjectDetail{}, fmt.Errorf("commit creator scene creation: %w", err)
	}
	return CreatorSceneProjectDetail{Project: project, Revision: revision}, nil
}

func (s SQLCreatorSceneProjectStore) SaveCreatorSceneProject(ctx context.Context, ownerID, projectID string, in SaveCreatorSceneInput) (CreatorSceneProjectDetail, error) {
	schemaVersion, err := validateCreatorSceneDocument(in.Document)
	if err != nil {
		return CreatorSceneProjectDetail{}, err
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return CreatorSceneProjectDetail{}, fmt.Errorf("begin creator scene save: %w", err)
	}
	defer tx.Rollback()

	project, err := scanCreatorSceneProject(tx.QueryRowContext(ctx, `
		SELECT `+creatorProjectColumns+`
		FROM creator_scene_projects
		WHERE id = $1 AND owner_user_id = $2 AND status = 'draft'
		FOR UPDATE
	`, projectID, ownerID))
	if errors.Is(err, sql.ErrNoRows) {
		return CreatorSceneProjectDetail{}, ErrCreatorSceneNotFound
	}
	if err != nil {
		return CreatorSceneProjectDetail{}, fmt.Errorf("lock creator scene project: %w", err)
	}
	if project.CurrentRevision != in.ExpectedRevision {
		return CreatorSceneProjectDetail{}, ErrCreatorSceneConflict
	}
	nextRevision := project.CurrentRevision + 1
	revision, err := scanCreatorSceneRevision(tx.QueryRowContext(ctx, `
		INSERT INTO creator_scene_project_revisions
			(project_id, revision, schema_version, document, created_by)
		VALUES ($1, $2, $3, $4::jsonb, $5)
		RETURNING `+creatorRevisionColumns, project.ID, nextRevision, schemaVersion, string(in.Document), ownerID))
	if err != nil {
		return CreatorSceneProjectDetail{}, fmt.Errorf("insert creator scene revision: %w", err)
	}
	project, err = scanCreatorSceneProject(tx.QueryRowContext(ctx, `
		UPDATE creator_scene_projects
		SET current_revision = $3, updated_at = now()
		WHERE id = $1 AND owner_user_id = $2
		RETURNING `+creatorProjectColumns, projectID, ownerID, nextRevision))
	if err != nil {
		return CreatorSceneProjectDetail{}, fmt.Errorf("advance creator scene revision: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return CreatorSceneProjectDetail{}, fmt.Errorf("commit creator scene save: %w", err)
	}
	return CreatorSceneProjectDetail{Project: project, Revision: revision}, nil
}

func (s SQLCreatorSceneProjectStore) SaveAsCreatorSceneProject(ctx context.Context, ownerID, projectID string, in SaveAsCreatorSceneInput) (CreatorSceneProjectDetail, error) {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return CreatorSceneProjectDetail{}, fmt.Errorf("begin creator scene save-as: %w", err)
	}
	defer tx.Rollback()

	source, err := scanCreatorSceneProject(tx.QueryRowContext(ctx, `
		SELECT `+creatorProjectColumns+`
		FROM creator_scene_projects
		WHERE id = $1 AND owner_user_id = $2 AND status = 'draft'
	`, projectID, ownerID))
	if errors.Is(err, sql.ErrNoRows) {
		return CreatorSceneProjectDetail{}, ErrCreatorSceneNotFound
	}
	if err != nil {
		return CreatorSceneProjectDetail{}, fmt.Errorf("load source creator scene: %w", err)
	}
	if in.SourceRevision < 1 || in.SourceRevision > source.CurrentRevision {
		return CreatorSceneProjectDetail{}, ErrCreatorSceneConflict
	}
	sourceRevision, err := scanCreatorSceneRevision(tx.QueryRowContext(ctx, `
		SELECT `+creatorRevisionColumns+`
		FROM creator_scene_project_revisions
		WHERE project_id = $1 AND revision = $2
	`, projectID, in.SourceRevision))
	if errors.Is(err, sql.ErrNoRows) {
		return CreatorSceneProjectDetail{}, ErrCreatorSceneConflict
	}
	if err != nil {
		return CreatorSceneProjectDetail{}, fmt.Errorf("load source creator scene revision: %w", err)
	}
	newProject, err := scanCreatorSceneProject(tx.QueryRowContext(ctx, `
		INSERT INTO creator_scene_projects
			(owner_user_id, name, description, current_revision, source_project_id, source_revision)
		VALUES ($1, $2, $3, 1, $4, $5)
		RETURNING `+creatorProjectColumns, ownerID, strings.TrimSpace(in.Name), strings.TrimSpace(in.Description), projectID, in.SourceRevision))
	if err != nil {
		return CreatorSceneProjectDetail{}, fmt.Errorf("create Save As project: %w", err)
	}
	newRevision, err := scanCreatorSceneRevision(tx.QueryRowContext(ctx, `
		INSERT INTO creator_scene_project_revisions
			(project_id, revision, schema_version, document, created_by)
		VALUES ($1, 1, $2, $3::jsonb, $4)
		RETURNING `+creatorRevisionColumns, newProject.ID, sourceRevision.SchemaVersion, string(sourceRevision.Document), ownerID))
	if err != nil {
		return CreatorSceneProjectDetail{}, fmt.Errorf("copy source revision into Save As project: %w", err)
	}
	// A Save As snapshot must retain the exact immutable asset versions pinned
	// by its source revision. Copying only the JSON document would leave asset
	// references unresolved and could silently change the scene's content.
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO creator_scene_revision_assets
			(project_id, owner_user_id, revision, asset_id, asset_version, logical_path, asset_role)
		SELECT $1, owner_user_id, 1, asset_id, asset_version, logical_path, asset_role
		FROM creator_scene_revision_assets
		WHERE project_id = $2 AND revision = $3 AND owner_user_id = $4
	`, newProject.ID, projectID, in.SourceRevision, ownerID); err != nil {
		return CreatorSceneProjectDetail{}, fmt.Errorf("copy source revision asset pins into Save As project: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return CreatorSceneProjectDetail{}, fmt.Errorf("commit creator scene Save As: %w", err)
	}
	return CreatorSceneProjectDetail{Project: newProject, Revision: newRevision}, nil
}
