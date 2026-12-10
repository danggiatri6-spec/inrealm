package terrain

import "testing"

func TestValidateWaterBodyGeometryByType(t *testing.T) {
	tests:=[]struct{name string;input CreateWaterBodyInput;wantErr bool}{
		{name:"river linestring",input:CreateWaterBodyInput{Type:WaterRiver,Geometry:map[string]any{
			"type":"LineString","coordinates":[]any{[]any{0.0,0.0},[]any{10.0,5.0}},
		}}},
		{name:"lake polygon",input:CreateWaterBodyInput{Type:WaterLake,Geometry:map[string]any{
			"type":"Polygon","coordinates":[]any{[]any{[]any{0.0,0.0},[]any{10.0,0.0},[]any{10.0,10.0},[]any{0.0,0.0}}},
		}}},
		{name:"ocean multipolygon",input:CreateWaterBodyInput{Type:WaterOcean,Geometry:map[string]any{
			"type":"MultiPolygon","coordinates":[]any{
				[]any{[]any{[]any{0.0,0.0},[]any{10.0,0.0},[]any{10.0,10.0},[]any{0.0,0.0}}},
			},
		}}},
		{name:"river rejects polygon",wantErr:true,input:CreateWaterBodyInput{Type:WaterRiver,Geometry:map[string]any{
			"type":"Polygon","coordinates":[]any{[]any{[]any{0.0,0.0},[]any{10.0,0.0},[]any{10.0,10.0},[]any{0.0,0.0}}},
		}}},
		{name:"lake requires closed ring",wantErr:true,input:CreateWaterBodyInput{Type:WaterLake,Geometry:map[string]any{
			"type":"Polygon","coordinates":[]any{[]any{[]any{0.0,0.0},[]any{10.0,0.0},[]any{10.0,10.0},[]any{0.0,10.0}}},
		}}},
		{name:"reject 3D coordinates",wantErr:true,input:CreateWaterBodyInput{Type:WaterRiver,Geometry:map[string]any{
			"type":"LineString","coordinates":[]any{[]any{0.0,0.0,1.0},[]any{10.0,5.0,1.0}},
		}}},
	}
	for _,tt:=range tests{t.Run(tt.name,func(t *testing.T){err:=ValidateWaterBodyInput(tt.input);if (err!=nil)!=tt.wantErr{t.Fatalf("ValidateWaterBodyInput() error=%v wantErr=%v",err,tt.wantErr)}})}
}
