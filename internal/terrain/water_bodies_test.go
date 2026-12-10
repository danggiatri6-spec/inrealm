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


func polygonInput(rings [][][]float64) CreateWaterBodyInput {
	coords := make([]any, 0, len(rings))
	for _, ring := range rings {
		points := make([]any, 0, len(ring))
		for _, point := range ring { points = append(points, []any{point[0], point[1]}) }
		coords = append(coords, points)
	}
	return CreateWaterBodyInput{Type: WaterLake, Geometry: map[string]any{"type":"Polygon","coordinates":coords}}
}

func multiPolygonInput(polygons [][][][]float64) CreateWaterBodyInput {
	all := make([]any, 0, len(polygons))
	for _, polygon := range polygons {
		rings := make([]any, 0, len(polygon))
		for _, ring := range polygon {
			points := make([]any, 0, len(ring))
			for _, point := range ring { points = append(points, []any{point[0], point[1]}) }
			rings = append(rings, points)
		}
		all = append(all, rings)
	}
	return CreateWaterBodyInput{Type: WaterLake, Geometry: map[string]any{"type":"MultiPolygon","coordinates":all}}
}

func TestValidateWaterPolygonTopology(t *testing.T) {
	outer := [][]float64{{0,0},{20,0},{20,20},{0,20},{0,0}}
	hole := [][]float64{{5,5},{5,10},{10,10},{10,5},{5,5}}
	tests := []struct{name string; input CreateWaterBodyInput; wantErr bool}{
		{name:"valid polygon with interior ring",input:polygonInput([][][]float64{outer,hole})},
		{name:"small non-zero area polygon",input:polygonInput([][][]float64{{{0,0},{0.0000001,0},{0.0000001,0.0000001},{0,0}}})},
		{name:"self intersecting bow tie",wantErr:true,input:polygonInput([][][]float64{{{0,0},{10,10},{0,10},{10,0},{0,0}}})},
		{name:"adjacent edges reverse over one another",wantErr:true,input:polygonInput([][][]float64{{{0,0},{2,0},{1,0},{1,2},{0,0}}})},
		{name:"zero area ring",wantErr:true,input:polygonInput([][][]float64{{{0,0},{5,0},{10,0},{0,0}}})},
		{name:"interior ring outside exterior",wantErr:true,input:polygonInput([][][]float64{outer,{{30,30},{30,35},{35,35},{35,30},{30,30}}})},
		{name:"interior ring intersects exterior",wantErr:true,input:polygonInput([][][]float64{outer,{{-1,5},{5,5},{5,10},{-1,10},{-1,5}}})},
		{name:"interior rings overlap",wantErr:true,input:polygonInput([][][]float64{outer,hole,{{8,8},{8,12},{12,12},{12,8},{8,8}}})},
		{name:"valid disjoint multipolygon",input:multiPolygonInput([][][][]float64{
			{{{0,0},{5,0},{5,5},{0,0}}},
			{{{10,10},{15,10},{15,15},{10,10}}},
		})},
		{name:"overlapping multipolygon components",wantErr:true,input:multiPolygonInput([][][][]float64{
			{{{0,0},{10,0},{10,10},{0,0}}},
			{{{5,5},{15,5},{15,15},{5,5}}},
		})},
		{name:"touching multipolygon components",wantErr:true,input:multiPolygonInput([][][][]float64{
			{{{0,0},{10,0},{10,10},{0,0}}},
			{{{10,0},{20,0},{20,10},{10,0}}},
		})},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := ValidateWaterBodyInput(tt.input)
			if (err != nil) != tt.wantErr { t.Fatalf("ValidateWaterBodyInput() error=%v wantErr=%v", err, tt.wantErr) }
		})
	}
}
