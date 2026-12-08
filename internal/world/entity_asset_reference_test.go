package world

import "testing"

const (
	testAssetWorldID = "11111111-1111-4111-8111-111111111111"
	testAssetPackageID = "22222222-2222-4222-8222-222222222222"
)

func TestValidateScenePackageAssetURI(t *testing.T) {
	valid := "inrealm://worlds/" + testAssetWorldID + "/packages/" +
		testAssetPackageID + "/v1/assets/furniture/chair.glb"
	tests := []struct {
		name string
		uri string
		worldID string
		wantErr bool
	}{
		{name:"valid nested package asset", uri:valid, worldID:testAssetWorldID},
		{name:"foreign world", uri:"inrealm://worlds/33333333-3333-4333-8333-333333333333/packages/"+testAssetPackageID+"/v1/assets/chair.glb", worldID:testAssetWorldID, wantErr:true},
		{name:"external HTTPS", uri:"https://assets.example/chair.glb", worldID:testAssetWorldID, wantErr:true},
		{name:"path traversal", uri:"inrealm://worlds/"+testAssetWorldID+"/packages/"+testAssetPackageID+"/v1/assets/../secret.glb", worldID:testAssetWorldID, wantErr:true},
		{name:"encoded path", uri:"inrealm://worlds/"+testAssetWorldID+"/packages/"+testAssetPackageID+"/v1/assets/%2e%2e/secret.glb", worldID:testAssetWorldID, wantErr:true},
		{name:"query string", uri:valid+"?download=1", worldID:testAssetWorldID, wantErr:true},
		{name:"wrong authority", uri:"inrealm://publisher/"+testAssetWorldID+"/packages/"+testAssetPackageID+"/v1/assets/chair.glb", worldID:testAssetWorldID, wantErr:true},
		{name:"missing asset path", uri:"inrealm://worlds/"+testAssetWorldID+"/packages/"+testAssetPackageID+"/v1/assets", worldID:testAssetWorldID, wantErr:true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := validateScenePackageAssetURI(tt.uri, tt.worldID)
			if (err != nil) != tt.wantErr {
				t.Fatalf("validateScenePackageAssetURI() error = %v, wantErr %v", err, tt.wantErr)
			}
		})
	}
}

func TestValidateEntityComponents(t *testing.T) {
	tests := []struct {
		name string
		entityType string
		components string
		wantErr bool
	}{
		{name:"primitive defaults to box", entityType:"primitive", components:`{}`},
		{name:"primitive supported shape", entityType:"primitive", components:`{"primitive_shape":"torus"}`},
		{name:"legacy cube shape", entityType:"primitive", components:`{"shape":"cube"}`},
		{name:"primitive unsupported shape", entityType:"primitive", components:`{"primitive_shape":"mesh"}`, wantErr:true},
		{name:"gltf package asset", entityType:"gltf_instance", components:`{"asset_uri":"inrealm://worlds/11111111-1111-4111-8111-111111111111/packages/22222222-2222-4222-8222-222222222222/v1/assets/chair.glb"}`},
		{name:"gltf missing asset", entityType:"gltf_instance", components:`{}`, wantErr:true},
		{name:"gltf external URL", entityType:"gltf_instance", components:`{"asset_uri":"https://assets.example/chair.glb"}`, wantErr:true},
		{name:"unknown entity type", entityType:"script", components:`{}`, wantErr:true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := validateEntityComponents(tt.entityType, testAssetWorldID, []byte(tt.components))
			if (err != nil) != tt.wantErr {
				t.Fatalf("validateEntityComponents() error = %v, wantErr %v", err, tt.wantErr)
			}
		})
	}
}
