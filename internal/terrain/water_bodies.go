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

type WaterBodyStore interface {
	ListWaterBodies(ctx context.Context,userID,worldID,layerID string)([]WaterBody,error)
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
		var rings [][][]float64;if err:=json.Unmarshal(geometry.Coordinates,&rings);err!=nil{return errors.New("invalid Polygon coordinates")};if len(rings)==0{return errors.New("Polygon must contain an outer ring")};for _,ring:=range rings{if err:=checkRing(ring);err!=nil{return err}}
	case "MultiPolygon":
		var polygons [][][][]float64;if err:=json.Unmarshal(geometry.Coordinates,&polygons);err!=nil{return errors.New("invalid MultiPolygon coordinates")};if len(polygons)==0{return errors.New("MultiPolygon must contain at least one polygon")};for _,poly:=range polygons{if len(poly)==0{return errors.New("each polygon must contain an outer ring")};for _,ring:=range poly{if err:=checkRing(ring);err!=nil{return err}}}
	default:return fmt.Errorf("unsupported water geometry type %q",geometry.Type)
	}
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

func(s SQLStore)ListWaterBodies(ctx context.Context,userID,worldID,layerID string)([]WaterBody,error){
	if _,err:=s.getLayerForUser(ctx,nil,userID,worldID,layerID,false);err!=nil{return nil,err}
	rows,err:=s.DB.QueryContext(ctx,`SELECT id::text,world_id::text,layer_id::text,water_type,name,geometry::text,version
		FROM world_water_bodies WHERE world_id=$1 AND layer_id=$2 ORDER BY water_type,name,id`,worldID,layerID)
	if err!=nil{return nil,fmt.Errorf("list water bodies: %w",err)}
	defer rows.Close()
	items:=make([]WaterBody,0)
	for rows.Next(){item,err:=scanWaterBody(rows);if err!=nil{return nil,err};items=append(items,item)}
	if err:=rows.Err();err!=nil{return nil,err}
	return items,nil
}

func(s SQLStore)CreateWaterBody(ctx context.Context,userID,worldID,layerID string,input CreateWaterBodyInput)(WaterBody,error){
	input.Name=strings.TrimSpace(input.Name)
	if err:=ValidateWaterBodyInput(input);err!=nil{return WaterBody{},err}
	geometry,err:=json.Marshal(input.Geometry);if err!=nil{return WaterBody{},err}
	tx,err:=s.DB.BeginTx(ctx,nil);if err!=nil{return WaterBody{},err};defer tx.Rollback()
	if _,err:=s.getLayerForUser(ctx,tx,userID,worldID,layerID,true);err!=nil{return WaterBody{},err}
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
