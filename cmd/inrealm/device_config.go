package main

import (
 "errors"
 "net/url"
 "strings"
)

func validateDeviceAuthorizationConfig(deviceClientID, publicBaseURL, oidcIssuer, oidcClientID, clientSecret, redirectURL string) error {
 deviceClientID = strings.TrimSpace(deviceClientID)
 publicBaseURL = strings.TrimSpace(publicBaseURL)
 oidcIssuer = strings.TrimSpace(oidcIssuer)
 oidcClientID = strings.TrimSpace(oidcClientID)
 clientSecret = strings.TrimSpace(clientSecret)
 redirectURL = strings.TrimSpace(redirectURL)
 if (deviceClientID == "") != (publicBaseURL == "") {
  return errors.New("INREALM_DEVICE_CLIENT_ID and INREALM_PUBLIC_BASE_URL must be configured together")
 }
 if deviceClientID == "" { return nil }
 if oidcIssuer == "" || oidcClientID == "" {
  return errors.New("native Viewer device authorization requires configured OIDC authentication")
 }
 if clientSecret == "" || redirectURL == "" {
  return errors.New("native Viewer device authorization requires the primary OIDC authorization-code client secret and redirect URL")
 }
 parsed, err := url.Parse(publicBaseURL)
 if err != nil || parsed == nil || parsed.Scheme != "https" || parsed.Host == "" || parsed.User != nil ||
  parsed.Path != "" || parsed.RawQuery != "" || parsed.ForceQuery || parsed.Fragment != "" {
  return errors.New("INREALM_PUBLIC_BASE_URL must be an HTTPS origin without a path, query or fragment")
 }
 return nil
}
