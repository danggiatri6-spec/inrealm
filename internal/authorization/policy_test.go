package authorization

import (
	"testing"

	"github.com/danggiatri6-spec/inrealm/internal/world"
)

func TestResidentOwnerCannotEditTerrainOrManageCommerce(t *testing.T) {
	if !Allows(world.TypeResident, RoleOwner, ScenePlaceObject) {
		t.Fatal("resident owner should be able to furnish their space")
	}
	if Allows(world.TypeResident, RoleOwner, TerrainEdit) {
		t.Fatal("resident owner must not receive terrain editing by default")
	}
	if Allows(world.TypeResident, RoleOwner, CommerceManage) {
		t.Fatal("resident owner must not receive commercial operations by default")
	}
}

func TestCommercialOwnerReceivesAuthoringCapabilities(t *testing.T) {
	for _, capability := range []Capability{TerrainEdit, EnvironmentEdit, SceneEditAnyObject, StaffManage, EventManage, CommerceManage} {
		if !Allows(world.TypeCommercial, RoleOwner, capability) {
			t.Errorf("commercial owner should receive %q", capability)
		}
	}
}

func TestRoleCapabilitiesAreScoped(t *testing.T) {
	if Allows(world.TypeCommercial, RoleVisitor, TerrainEdit) {
		t.Fatal("visitor must not edit terrain")
	}
	if Allows(world.TypeCommercial, RoleResident, StaffManage) {
		t.Fatal("resident role must not manage commercial staff")
	}
	if Allows(world.TypeCommercial, RoleEditor, OwnershipTransfer) {
		t.Fatal("editor must not transfer world ownership")
	}
	if !Allows(world.TypeCommercial, RoleEditor, TerrainEdit) {
		t.Fatal("commercial editor should receive terrain editing in baseline profile")
	}
}

func TestUnknownWorldTypeAndRoleDenyByDefault(t *testing.T) {
	if Allows(world.Type("unknown"), RoleOwner, WorldView) {
		t.Fatal("unknown world type must deny by default")
	}
	if Allows(world.TypeCommercial, Role("unknown"), WorldView) {
		t.Fatal("unknown role must deny by default")
	}
}
