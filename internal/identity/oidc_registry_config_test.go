package identity

import (
	"context"
	"testing"
)

func TestNewOIDCProviderRegistryRejectsInvalidConfigurationBeforeDiscovery(t *testing.T) {
	cases := []struct {
		name string
		configs []OIDCProviderConfig
	}{
		{name:"empty", configs:nil},
		{name:"invalid key", configs:[]OIDCProviderConfig{{Key:"Bad Key", Issuer:"https://issuer.example.test", ClientID:"client"}}},
		{name:"missing client", configs:[]OIDCProviderConfig{{Key:"primary", Issuer:"https://issuer.example.test", ClientID:" "}}},
		{name:"insecure issuer", configs:[]OIDCProviderConfig{{Key:"primary", Issuer:"http://issuer.example.test", ClientID:"client"}}},
		{name:"issuer credentials", configs:[]OIDCProviderConfig{{Key:"primary", Issuer:"https://user:pass@issuer.example.test", ClientID:"client"}}},
		{name:"issuer query", configs:[]OIDCProviderConfig{{Key:"primary", Issuer:"https://issuer.example.test?tenant=x", ClientID:"client"}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := NewOIDCProviderRegistry(context.Background(), tc.configs); err == nil {
				t.Fatal("expected invalid provider configuration to fail")
			}
		})
	}
}
