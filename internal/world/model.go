package world

import "time"

type Type string

const (
	TypeResident   Type = "resident"
	TypeCommercial Type = "commercial"
)

type Visibility string

const (
	VisibilityPrivate    Visibility = "private"
	VisibilityPublic     Visibility = "public"
	VisibilityInviteOnly Visibility = "invite_only"
)

type State string

const (
	StateDraft     State = "draft"
	StateActive    State = "active"
	StateSuspended State = "suspended"
	StateArchived  State = "archived"
)

type World struct {
	ID          string     `json:"id"`
	Slug        string     `json:"slug"`
	Name        string     `json:"name"`
	Description string     `json:"description"`
	Type        Type       `json:"type"`
	Visibility  Visibility `json:"visibility"`
	State       State      `json:"state"`
	OwnerUserID string     `json:"owner_user_id"`
	TemplateKey *string    `json:"template_key,omitempty"`
	CreatedAt   time.Time  `json:"created_at"`
	UpdatedAt   time.Time  `json:"updated_at"`
}

type CreateInput struct {
	Slug        string     `json:"slug"`
	Name        string     `json:"name"`
	Description string     `json:"description"`
	Type        Type       `json:"type"`
	Visibility  Visibility `json:"visibility,omitempty"`
	TemplateKey string     `json:"template_key,omitempty"`
}

type UpdateInput struct {
	Name        *string     `json:"name"`
	Description *string     `json:"description"`
	Visibility  *Visibility `json:"visibility"`
	State       *State      `json:"state"`
}
