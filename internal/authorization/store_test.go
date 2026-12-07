package authorization

import "testing"

func TestExplicitGrantCannotExpandProductProfile(t *testing.T) {
	if supportsCapability(WorldTypeResident, TerrainEdit) {
		t.Fatal("resident product must not support terrain editing even through an explicit grant")
	}
	if !supportsCapability(WorldTypeCommercial, TerrainEdit) {
		t.Fatal("commercial product should support terrain editing")
	}
}

func TestOwnershipTransferIsNotGrantable(t *testing.T) {
	if supportsCapability(WorldTypeResident, OwnershipTransfer) {
		t.Fatal("ownership transfer is a role-bound operation, not a generic grant")
	}
	if supportsCapability(WorldTypeCommercial, OwnershipTransfer) {
		t.Fatal("ownership transfer is a role-bound operation, not a generic grant")
	}
}
