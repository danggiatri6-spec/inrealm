package authorization

import (
	"sort"

)

const ProfileVersion = "2026-12-v1"

const (
	WorldTypeResident = "resident"
	WorldTypeCommercial = "commercial"
)

type Role string

const (
	RoleOwner    Role = "owner"
	RoleAdmin    Role = "admin"
	RoleEditor   Role = "editor"
	RoleResident Role = "resident"
	RoleVisitor  Role = "visitor"
)

type Capability string

const (
	WorldView          Capability = "world.view"
	WorldInvite        Capability = "world.invite"
	WorldManageMembers Capability = "world.manage_members"
	ScenePlaceObject   Capability = "scene.place_object"
	SceneEditOwnObject Capability = "scene.edit_own_object"
	SceneEditAnyObject Capability = "scene.edit_any_object"
	TerrainView        Capability = "terrain.view"
	TerrainEdit        Capability = "terrain.edit"
	EnvironmentEdit    Capability = "environment.edit"
	VisitorManage      Capability = "visitor.manage"
	StaffManage        Capability = "staff.manage"
	EventManage        Capability = "event.manage"
	AssetUpload        Capability = "asset.upload"
	AssetPublish       Capability = "asset.publish"
	CommerceManage     Capability = "commerce.manage"
	OwnershipTransfer  Capability = "ownership.transfer"
)

var residentProfile = set(
	WorldView, WorldInvite, WorldManageMembers,
	ScenePlaceObject, SceneEditOwnObject,
	VisitorManage, AssetUpload,
)

var commercialProfile = set(
	WorldView, WorldInvite, WorldManageMembers,
	ScenePlaceObject, SceneEditOwnObject, SceneEditAnyObject,
	TerrainView, TerrainEdit, EnvironmentEdit,
	VisitorManage, StaffManage, EventManage,
	AssetUpload, AssetPublish, CommerceManage,
)

func set(values ...Capability) map[Capability]struct{} {
	result := make(map[Capability]struct{}, len(values))
	for _, value := range values {
		result[value] = struct{}{}
	}
	return result
}

// CapabilitiesFor returns a sorted, versioned baseline role profile.
// Explicit database grants are evaluated separately by the authorization service.
func CapabilitiesFor(worldType string, role Role) []Capability {
	profile := profileFor(worldType)
	if profile == nil {
		return nil
	}

	var allowed map[Capability]struct{}
	switch role {
	case RoleOwner:
		allowed = clone(profile)
		allowed[OwnershipTransfer] = struct{}{}
	case RoleAdmin:
		allowed = clone(profile)
	case RoleEditor:
		allowed = intersect(profile, set(
			WorldView, ScenePlaceObject, SceneEditOwnObject,
			SceneEditAnyObject, TerrainView, TerrainEdit, EnvironmentEdit,
			AssetUpload, AssetPublish, EventManage,
		))
	case RoleResident:
		allowed = intersect(profile, set(WorldView, ScenePlaceObject, SceneEditOwnObject))
	case RoleVisitor:
		allowed = intersect(profile, set(WorldView))
	default:
		return nil
	}

	result := make([]Capability, 0, len(allowed))
	for capability := range allowed {
		result = append(result, capability)
	}
	sort.Slice(result, func(i, j int) bool { return result[i] < result[j] })
	return result
}

func Allows(worldType string, role Role, capability Capability) bool {
	for _, candidate := range CapabilitiesFor(worldType, role) {
		if candidate == capability {
			return true
		}
	}
	return false
}

func profileFor(worldType string) map[Capability]struct{} {
	switch worldType {
	case WorldTypeResident:
		return residentProfile
	case WorldTypeCommercial:
		return commercialProfile
	default:
		return nil
	}
}

func clone(source map[Capability]struct{}) map[Capability]struct{} {
	result := make(map[Capability]struct{}, len(source))
	for key := range source {
		result[key] = struct{}{}
	}
	return result
}

func intersect(source, requested map[Capability]struct{}) map[Capability]struct{} {
	result := make(map[Capability]struct{})
	for key := range requested {
		if _, ok := source[key]; ok {
			result[key] = struct{}{}
		}
	}
	return result
}
