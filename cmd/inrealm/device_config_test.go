package main

import "testing"

func TestValidateDeviceAuthorizationConfig(t *testing.T) {
 tests:=[]struct{name string;device,base,issuer,client,secret,redirect string;wantErr bool}{
  {name:"disabled",wantErr:false},
  {name:"missing base",device:"viewer",wantErr:true},
  {name:"missing device client",base:"https://api.example.test",wantErr:true},
  {name:"missing oidc",device:"viewer",base:"https://api.example.test",wantErr:true},
  {name:"missing authorization code credentials",device:"viewer",base:"https://api.example.test",issuer:"https://id.example.test",client:"api",wantErr:true},
  {name:"http base",device:"viewer",base:"http://api.example.test",issuer:"https://id.example.test",client:"api",secret:"secret",redirect:"https://api.example.test/callback",wantErr:true},
  {name:"base path",device:"viewer",base:"https://api.example.test/path",issuer:"https://id.example.test",client:"api",secret:"secret",redirect:"https://api.example.test/callback",wantErr:true},
  {name:"valid",device:"viewer",base:"https://api.example.test",issuer:"https://id.example.test",client:"api",secret:"secret",redirect:"https://api.example.test/callback",wantErr:false},
 }
 for _,tt:=range tests {t.Run(tt.name,func(t *testing.T){
  err:=validateDeviceAuthorizationConfig(tt.device,tt.base,tt.issuer,tt.client,tt.secret,tt.redirect)
  if (err!=nil)!=tt.wantErr{t.Fatalf("error=%v, wantErr=%v",err,tt.wantErr)}
 })}
}
