package terrain

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
)

type CreateWaterBodyInput struct {
	Type WaterType `json:"water_type"`
	Name string `json:"name"`
	Geometry map[string]any `json:"geometry"`
}

type UpdateWaterBodyInput struct {
	ExpectedVersion uint64 `json:"expected_version"`
	Type WaterType `json:"water_type"`
	Name string `json:"name"`
	Geometry map[string]any `json:"geometry"`
}

const maxWaterBodiesPerLayer = 10000

var ErrWaterBodyLimit = errors.New("terrain layer has reached its water body limit")

type WaterBodyStore interface {
	ListWaterBodies(ctx context.Context,userID,worldID,layerID,afterID string,limit int)([]WaterBody,string,error)
	CreateWaterBody(ctx context.Context,userID,worldID,layerID string,input CreateWaterBodyInput)(WaterBody,error)
	UpdateWaterBody(ctx context.Context,userID,worldID,layerID,bodyID string,input UpdateWaterBodyInput)(WaterBody,error)
	DeleteWaterBody(ctx context.Context,userID,worldID,layerID,bodyID string,expectedVersion uint64) error
}

func ValidateWaterBodyInput(input CreateWaterBodyInput) error {
	if err:=ValidateWaterType(input.Type);err!=nil{return err}
	if len(input.Name)>120{return errors.New("name must be at most 120 characters")}
	if input.Geometry==nil{return errors.New("geometry is required")}
	encoded,err:=json.Marshal(input.Geometry);if err!=nil{return errors.New("geometry must be valid JSON")}
	if len(encoded)>1<<20{return errors.New("geometry exceeds 1 MiB")}
	var geometry struct{
		Type string `json:"type"`
		Coordinates json.RawMessage `json:"coordinates"`
	}
	if err:=json.Unmarshal(encoded,&geometry);err!=nil{return errors.New("geometry must be a GeoJSON geometry object")}
	if len(geometry.Coordinates)==0{return errors.New("geometry coordinates are required")}
	switch input.Type {
	case WaterRiver:
		if geometry.Type!="LineString"&&geometry.Type!="MultiLineString"{return errors.New("river geometry must be LineString or MultiLineString")}
	case WaterLake,WaterOcean:
		if geometry.Type!="Polygon"&&geometry.Type!="MultiPolygon"{return errors.New("lake and ocean geometry must be Polygon or MultiPolygon")}
	}
	vertices:=0
	checkPoint:=func(point []float64)error{
		if len(point)!=2{return errors.New("water geometry coordinates must be 2D Scene-local XY pairs")}
		if !finite(point[0])||!finite(point[1])||math.Abs(point[0])>1000000||math.Abs(point[1])>1000000{return errors.New("water geometry coordinates must be finite and within +/-1000000 metres")}
		vertices++;if vertices>100000{return errors.New("water geometry exceeds 100000 vertices")}
		return nil
	}
	checkLine:=func(line [][]float64)error{
		if len(line)<2{return errors.New("water line must contain at least two points")}
		for _,p:=range line{if err:=checkPoint(p);err!=nil{return err}}
		return nil
	}
	checkRing:=func(ring [][]float64)error{
		if len(ring)<4{return errors.New("polygon ring must contain at least four points")}
		if vertices+len(ring)>2048{return errors.New("polygonal water geometry exceeds 2048 vertices; split it into smaller water bodies")}
		for _,p:=range ring{if err:=checkPoint(p);err!=nil{return err}}
		first,last:=ring[0],ring[len(ring)-1]
		if len(first)!=2||len(last)!=2||first[0]!=last[0]||first[1]!=last[1]{return errors.New("polygon rings must be closed")}
		return nil
	}
	switch geometry.Type {
	case "LineString":
		var line [][]float64;if err:=json.Unmarshal(geometry.Coordinates,&line);err!=nil{return errors.New("invalid LineString coordinates")};if err:=checkLine(line);err!=nil{return err}
	case "MultiLineString":
		var lines [][][]float64;if err:=json.Unmarshal(geometry.Coordinates,&lines);err!=nil{return errors.New("invalid MultiLineString coordinates")};if len(lines)==0{return errors.New("MultiLineString must contain at least one line")};for _,line:=range lines{if err:=checkLine(line);err!=nil{return err}}
	case "Polygon":
		var rings [][][]float64
		if err := json.Unmarshal(geometry.Coordinates, &rings); err != nil { return errors.New("invalid Polygon coordinates") }
		if len(rings) == 0 { return errors.New("Polygon must contain an outer ring") }
		for _, ring := range rings { if err := checkRing(ring); err != nil { return err } }
		if err := validatePolygonTopology(rings); err != nil { return err }
	case "MultiPolygon":
		var polygons [][][][]float64
		if err := json.Unmarshal(geometry.Coordinates, &polygons); err != nil { return errors.New("invalid MultiPolygon coordinates") }
		if len(polygons) == 0 { return errors.New("MultiPolygon must contain at least one polygon") }
		for _, poly := range polygons {
			if len(poly) == 0 { return errors.New("each polygon must contain an outer ring") }
			for _, ring := range poly { if err := checkRing(ring); err != nil { return err } }
			if err := validatePolygonTopology(poly); err != nil { return err }
		}
		if err := validateMultiPolygonTopology(polygons); err != nil { return err }
	default:return fmt.Errorf("unsupported water geometry type %q",geometry.Type)
	}
	return nil
}


func ringArea(ring [][]float64) float64 {
	// Translate to the first vertex before applying the shoelace formula to
	// reduce cancellation for Scene-local coordinates far from the origin.
	origin := ring[0]
	area := 0.0
	for i := 1; i < len(ring)-1; i++ {
		ax, ay := ring[i][0]-origin[0], ring[i][1]-origin[1]
		bx, by := ring[i+1][0]-origin[0], ring[i+1][1]-origin[1]
		area += ax*by - bx*ay
	}
	return area / 2
}

func samePoint(a, b []float64) bool { return a[0] == b[0] && a[1] == b[1] }

func orientation(a, b, c []float64) float64 {
	return (b[0]-a[0])*(c[1]-a[1]) - (b[1]-a[1])*(c[0]-a[0])
}

func onSegment(a, b, p []float64) bool {
	return orientation(a,b,p) == 0 && p[0] >= math.Min(a[0],b[0]) && p[0] <= math.Max(a[0],b[0]) &&
		p[1] >= math.Min(a[1],b[1]) && p[1] <= math.Max(a[1],b[1])
}

func segmentsIntersect(a,b,c,d []float64) bool {
	o1,o2,o3,o4 := orientation(a,b,c),orientation(a,b,d),orientation(c,d,a),orientation(c,d,b)
	if ((o1 > 0 && o2 < 0) || (o1 < 0 && o2 > 0)) && ((o3 > 0 && o4 < 0) || (o3 < 0 && o4 > 0)) { return true }
	return (o1 == 0 && onSegment(a,b,c)) || (o2 == 0 && onSegment(a,b,d)) ||
		(o3 == 0 && onSegment(c,d,a)) || (o4 == 0 && onSegment(c,d,b))
}

func validateSimpleRing(ring [][]float64) error {
	if ringArea(ring) == 0 { return errors.New("polygon rings must enclose a non-zero area") }
	edges := len(ring)-1
	for i := 0; i < edges; i++ {
		prev := ring[(i+edges-1)%edges]
		curr := ring[i]
		next := ring[(i+1)%edges]
		if orientation(prev, curr, next) == 0 {
			ax, ay := prev[0]-curr[0], prev[1]-curr[1]
			bx, by := next[0]-curr[0], next[1]-curr[1]
			if ax*bx+ay*by > 0 {
				return errors.New("polygon rings must not reverse over an adjacent edge")
			}
		}
		if samePoint(ring[i],ring[i+1]) { return errors.New("polygon rings must not contain consecutive duplicate points") }
		for j:=i+1; j<edges; j++ {
			if j==i+1 || (i==0 && j==edges-1) { continue }
			if segmentsIntersect(ring[i],ring[i+1],ring[j],ring[j+1]) {
				return errors.New("polygon rings must not self-intersect")
			}
		}
	}
	return nil
}

func pointInRing(point []float64, ring [][]float64) (inside, boundary bool) {
	for i:=0; i<len(ring)-1; i++ {
		a,b:=ring[i],ring[i+1]
		if onSegment(a,b,point) { return false,true }
		if (a[1]>point[1]) != (b[1]>point[1]) {
			x := (b[0]-a[0])*(point[1]-a[1])/(b[1]-a[1])+a[0]
			if point[0] < x { inside = !inside }
		}
	}
	return inside,false
}

func ringsIntersect(a,b [][]float64) bool {
	for i:=0;i<len(a)-1;i++ { for j:=0;j<len(b)-1;j++ {
		if segmentsIntersect(a[i],a[i+1],b[j],b[j+1]) { return true }
	} }
	return false
}

func validatePolygonTopology(rings [][][]float64) error {
	for i,ring:=range rings {
		if err:=validateSimpleRing(ring); err!=nil { return err }
		if i==0 { continue }
		outer:=rings[0]
		if ringsIntersect(outer,ring) { return errors.New("polygon interior rings must not intersect the exterior ring") }
		inside,boundary:=pointInRing(ring[0],outer)
		if !inside || boundary { return errors.New("polygon interior rings must lie strictly inside the exterior ring") }
		for j:=1;j<i;j++ {
			if ringsIntersect(rings[j],ring) { return errors.New("polygon interior rings must not intersect") }
			inJ,bJ:=pointInRing(ring[0],rings[j])
			inI,bI:=pointInRing(rings[j][0],ring)
			if inJ || bJ || inI || bI { return errors.New("polygon interior rings must not overlap or contain one another") }
		}
	}
	return nil
}

func pointInPolygon(point []float64, polygon [][][]float64) bool {
	inside,boundary:=pointInRing(point,polygon[0]); if !inside || boundary { return false }
	for _,hole:=range polygon[1:] { in,b:=pointInRing(point,hole); if in || b { return false } }
	return true
}

func validateMultiPolygonTopology(polygons [][][][]float64) error {
	for i:=0;i<len(polygons);i++ { for j:=i+1;j<len(polygons);j++ {
		a,b:=polygons[i],polygons[j]
		for _,ra:=range a { for _,rb:=range b {
			if ringsIntersect(ra,rb) { return errors.New("MultiPolygon components must not intersect or touch") }
		} }
		if pointInPolygon(a[0][0],b) || pointInPolygon(b[0][0],a) {
			return errors.New("MultiPolygon components must not overlap")
		}
	} }
	return nil
}

func scanWaterBody(row interface{Scan(...any)error})(WaterBody,error){
	var item WaterBody
	var geometry []byte
	err:=row.Scan(&item.ID,&item.WorldID,&item.LayerID,&item.Type,&item.Name,&geometry,&item.Version)
	if err!=nil{return WaterBody{},err}
	if err:=json.Unmarshal(geometry,&item.Geometry);err!=nil{return WaterBody{},fmt.Errorf("decode water body geometry: %w",err)}
	return item,nil
}

func (s SQLStore) ListWaterBodies(ctx context.Context, userID, worldID, layerID, afterID string, limit int) ([]WaterBody, string, error) {
	if limit < 1 || limit > 100 { return nil, "", errors.New("water body page limit must be between 1 and 100") }
	if _, err := s.getLayerForUser(ctx, nil, userID, worldID, layerID, false); err != nil { return nil, "", err }
	var cursor any
	if afterID != "" { cursor = afterID }
	rows, err := s.DB.QueryContext(ctx, `
		SELECT id::text,world_id::text,layer_id::text,water_type,name,geometry::text,version
		FROM world_water_bodies
		WHERE world_id=$1 AND layer_id=$2 AND ($3::uuid IS NULL OR id>$3::uuid)
		ORDER BY id
		LIMIT $4
	`, worldID, layerID, cursor, limit+1)
	if err != nil { return nil, "", fmt.Errorf("list water bodies: %w", err) }
	defer rows.Close()

	const maxPageBytes = 4 << 20
	items := make([]WaterBody, 0, limit)
	pageBytes := 0
	hasMore := false
	for rows.Next() {
		item, scanErr := scanWaterBody(rows)
		if scanErr != nil { return nil, "", scanErr }
		encoded, marshalErr := json.Marshal(item.Geometry)
		if marshalErr != nil { return nil, "", fmt.Errorf("measure water body geometry: %w", marshalErr) }
		if len(items) >= limit || (len(items) > 0 && pageBytes+len(encoded) > maxPageBytes) {
			hasMore = true
			break
		}
		items = append(items, item)
		pageBytes += len(encoded)
	}
	if err := rows.Err(); err != nil { return nil, "", err }
	nextCursor := ""
	if hasMore && len(items) > 0 { nextCursor = items[len(items)-1].ID }
	return items, nextCursor, nil
}

func(s SQLStore)CreateWaterBody(ctx context.Context,userID,worldID,layerID string,input CreateWaterBodyInput)(WaterBody,error){
	input.Name=strings.TrimSpace(input.Name)
	if err:=ValidateWaterBodyInput(input);err!=nil{return WaterBody{},err}
	geometry,err:=json.Marshal(input.Geometry);if err!=nil{return WaterBody{},err}
	tx,err:=s.DB.BeginTx(ctx,nil);if err!=nil{return WaterBody{},err};defer tx.Rollback()
	if _,err:=s.getLayerForUser(ctx,tx,userID,worldID,layerID,true);err!=nil{return WaterBody{},err}
	// Serialize creates for this layer so concurrent requests cannot pass the
	// per-layer cap using the same stale COUNT result.
	if _, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtext($1), hashtext($2))`, worldID, layerID); err != nil {
		return WaterBody{}, fmt.Errorf("lock water body quota: %w", err)
	}
	var existingCount int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM world_water_bodies WHERE world_id=$1 AND layer_id=$2`, worldID, layerID).Scan(&existingCount); err != nil {
		return WaterBody{}, fmt.Errorf("count layer water bodies: %w", err)
	}
	if existingCount >= maxWaterBodiesPerLayer { return WaterBody{}, ErrWaterBodyLimit }
	item,err:=scanWaterBody(tx.QueryRowContext(ctx,`INSERT INTO world_water_bodies(world_id,layer_id,water_type,name,geometry,updated_by)
		VALUES($1,$2,$3,$4,$5::jsonb,$6)
		RETURNING id::text,world_id::text,layer_id::text,water_type,name,geometry::text,version`,
		worldID,layerID,input.Type,input.Name,string(geometry),userID))
	if err!=nil{return WaterBody{},fmt.Errorf("create water body: %w",err)}
	var afterCommit func()
	if s.LayerEvents!=nil{afterCommit,err=s.LayerEvents.PersistTerrainLayerMutation(ctx,tx,userID,worldID,layerID,
		"terrain.layer.water_body.created",item.ID,item.Version,0,0);if err!=nil{return WaterBody{},fmt.Errorf("persist water body create event: %w",err)}}
	if err:=tx.Commit();err!=nil{return WaterBody{},err};if afterCommit!=nil{afterCommit()}
	return item,nil
}

func(s SQLStore)UpdateWaterBody(ctx context.Context,userID,worldID,layerID,bodyID string,input UpdateWaterBodyInput)(WaterBody,error){
	if input.ExpectedVersion==0||input.ExpectedVersion>uint64(1)<<63-1{return WaterBody{},errors.New("expected_version must be a positive signed 64-bit integer")}
	createInput:=CreateWaterBodyInput{Type:input.Type,Name:strings.TrimSpace(input.Name),Geometry:input.Geometry}
	if err:=ValidateWaterBodyInput(createInput);err!=nil{return WaterBody{},err}
	geometry,err:=json.Marshal(input.Geometry);if err!=nil{return WaterBody{},err}
	tx,err:=s.DB.BeginTx(ctx,nil);if err!=nil{return WaterBody{},err};defer tx.Rollback()
	if _,err:=s.getLayerForUser(ctx,tx,userID,worldID,layerID,true);err!=nil{return WaterBody{},err}
	item,err:=scanWaterBody(tx.QueryRowContext(ctx,`UPDATE world_water_bodies SET water_type=$4,name=$5,geometry=$6::jsonb,
		version=version+1,updated_by=$7,updated_at=now()
		WHERE id=$1 AND world_id=$2 AND layer_id=$3 AND version=$8
		RETURNING id::text,world_id::text,layer_id::text,water_type,name,geometry::text,version`,
		bodyID,worldID,layerID,input.Type,createInput.Name,string(geometry),userID,input.ExpectedVersion))
	if errors.Is(err,sql.ErrNoRows){var exists bool;if checkErr:=tx.QueryRowContext(ctx,`SELECT EXISTS(SELECT 1 FROM world_water_bodies WHERE id=$1 AND world_id=$2 AND layer_id=$3)`,bodyID,worldID,layerID).Scan(&exists);checkErr!=nil{return WaterBody{},checkErr};if !exists{return WaterBody{},ErrNotFound};return WaterBody{},ErrVersionConflict}
	if err!=nil{return WaterBody{},fmt.Errorf("update water body: %w",err)}
	var afterCommit func()
	if s.LayerEvents!=nil{afterCommit,err=s.LayerEvents.PersistTerrainLayerMutation(ctx,tx,userID,worldID,layerID,
		"terrain.layer.water_body.updated",item.ID,item.Version,0,0);if err!=nil{return WaterBody{},fmt.Errorf("persist water body update event: %w",err)}}
	if err:=tx.Commit();err!=nil{return WaterBody{},err};if afterCommit!=nil{afterCommit()}
	return item,nil
}

func(s SQLStore)DeleteWaterBody(ctx context.Context,userID,worldID,layerID,bodyID string,expectedVersion uint64)error{
	if expectedVersion==0||expectedVersion>uint64(1)<<63-1{return errors.New("expected_version must be a positive signed 64-bit integer")}
	tx,err:=s.DB.BeginTx(ctx,nil);if err!=nil{return err};defer tx.Rollback()
	if _,err:=s.getLayerForUser(ctx,tx,userID,worldID,layerID,true);err!=nil{return err}
	var deletedVersion uint64
	err=tx.QueryRowContext(ctx,`DELETE FROM world_water_bodies WHERE id=$1 AND world_id=$2 AND layer_id=$3 AND version=$4 RETURNING version`,
		bodyID,worldID,layerID,expectedVersion).Scan(&deletedVersion)
	if errors.Is(err,sql.ErrNoRows){var exists bool;if checkErr:=tx.QueryRowContext(ctx,`SELECT EXISTS(SELECT 1 FROM world_water_bodies WHERE id=$1 AND world_id=$2 AND layer_id=$3)`,bodyID,worldID,layerID).Scan(&exists);checkErr!=nil{return checkErr};if !exists{return ErrNotFound};return ErrVersionConflict}
	if err!=nil{return fmt.Errorf("delete water body: %w",err)}
	var afterCommit func()
	if s.LayerEvents!=nil{afterCommit,err=s.LayerEvents.PersistTerrainLayerMutation(ctx,tx,userID,worldID,layerID,
		"terrain.layer.water_body.deleted",bodyID,deletedVersion+1,0,0);if err!=nil{return fmt.Errorf("persist water body delete event: %w",err)}}
	if err:=tx.Commit();err!=nil{return err};if afterCommit!=nil{afterCommit()}
	return nil
}
