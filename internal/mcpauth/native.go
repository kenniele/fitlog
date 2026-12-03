package mcpauth

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io"
	"mime"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	nativeClientPrefix = "fitlog-native-v1."
	maxClientID        = 4096
)

type oauthClient struct {
	name, hash   string
	redirectURIs []string
	public       bool
	loopback     bool
	authMethod   string
	secret       string
	refresh      bool
}

type nativeMetadata struct {
	ClientName    string   `json:"client_name"`
	RedirectURIs  []string `json:"redirect_uris"`
	GrantTypes    []string `json:"grant_types"`
	ResponseTypes []string `json:"response_types"`
	AuthMethod    string   `json:"token_endpoint_auth_method"`
}

type nativeRegistration struct {
	nativeMetadata
	Nonce string `json:"nonce"`
}

// register implements RFC 7591 for public loopback clients and web clients
// with preconfigured HTTPS callbacks. Registration alone grants no data access.
// Signed client IDs keep unauthenticated registrations out of the database
// (RFC 7591 A.5.2). No client-provided URLs are fetched by the server.
func (s *Server) register(w http.ResponseWriter, r *http.Request) {
	mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mediaType != "application/json" {
		oauthError(w, 400, "invalid_client_metadata")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 8192)
	decoder := json.NewDecoder(r.Body)
	var metadata nativeMetadata
	if err := decoder.Decode(&metadata); err != nil {
		oauthError(w, 400, "invalid_client_metadata")
		return
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		oauthError(w, 400, "invalid_client_metadata")
		return
	}
	if len(metadata.RedirectURIs) == 0 || len(metadata.RedirectURIs) > 4 {
		oauthError(w, 400, "invalid_redirect_uri")
		return
	}
	// One registration has a single redirect policy. Web callbacks match the
	// allowlist byte-for-byte; native loopback callbacks allow a variable port.
	web := s.webCallbackAllowed(metadata.RedirectURIs[0])
	for _, raw := range metadata.RedirectURIs {
		if web && s.webCallbackAllowed(raw) && !strings.Contains(raw, "#") {
			continue
		}
		if _, ok := loopbackRedirect(raw); !web && ok {
			continue
		}
		oauthError(w, 400, "invalid_redirect_uri")
		return
	}
	if metadata.AuthMethod == "" {
		metadata.AuthMethod = "none"
		if web {
			metadata.AuthMethod = "client_secret_basic" // RFC 7591 default
		}
	}
	confidential := metadata.AuthMethod == "client_secret_basic" || metadata.AuthMethod == "client_secret_post"
	if len(metadata.ClientName) > 128 || (metadata.AuthMethod != "none" && (!web || !confidential)) {
		oauthError(w, 400, "invalid_client_metadata")
		return
	}
	if metadata.ClientName == "" {
		if web {
			metadata.ClientName = "MCP web client"
		} else {
			metadata.ClientName = "MCP desktop client"
		}
	}
	if len(metadata.GrantTypes) == 0 {
		metadata.GrantTypes = []string{"authorization_code", "refresh_token"}
	}
	if len(metadata.ResponseTypes) == 0 {
		metadata.ResponseTypes = []string{"code"}
	}
	if !slices.Contains(metadata.GrantTypes, "authorization_code") || len(metadata.GrantTypes) > 2 || len(metadata.ResponseTypes) != 1 || metadata.ResponseTypes[0] != "code" {
		oauthError(w, 400, "invalid_client_metadata")
		return
	}
	for _, kind := range metadata.GrantTypes {
		if kind != "authorization_code" && kind != "refresh_token" {
			oauthError(w, 400, "invalid_client_metadata")
			return
		}
	}
	registration := nativeRegistration{nativeMetadata: metadata, Nonce: randomToken()}
	raw, _ := json.Marshal(registration)
	payload := base64.RawURLEncoding.EncodeToString(raw)
	id := nativeClientPrefix + payload + "." + s.clientMAC("fitlog-native-client-v1", payload)
	if len(id) > maxClientID {
		oauthError(w, 400, "invalid_client_metadata")
		return
	}
	response := struct {
		nativeMetadata
		ClientID     string `json:"client_id"`
		IssuedAt     int64  `json:"client_id_issued_at"`
		ClientSecret string `json:"client_secret,omitempty"`
		ExpiresAt    *int64 `json:"client_secret_expires_at,omitempty"`
	}{nativeMetadata: metadata, ClientID: id, IssuedAt: time.Now().Unix()}
	if confidential {
		response.ClientSecret = s.clientMAC("fitlog-web-client-secret-v1", id)
		response.ExpiresAt = new(int64) // RFC 7591: 0 means no expiration.
	}
	writeJSON(w, http.StatusCreated, response)
}

func (s *Server) clientMAC(purpose, data string) string {
	mac := hmac.New(sha256.New, []byte(s.cfg.LoginToken))
	_, _ = mac.Write([]byte(purpose + "\x00" + s.binding + "\x00" + data))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

func (s *Server) webCallbackAllowed(raw string) bool {
	return slices.Contains(s.cfg.RedirectURIs, raw) || slices.Contains(s.cfg.HostedRedirectURIs, raw)
}

func (s *Server) resolveClient(id string) (oauthClient, bool) {
	if id == s.cfg.ClientID {
		// Empty hash preserves grants issued before native clients were supported.
		return oauthClient{name: id, secret: s.cfg.ClientSecret, redirectURIs: s.cfg.RedirectURIs, refresh: true}, true
	}
	if len(id) > maxClientID || !strings.HasPrefix(id, nativeClientPrefix) {
		return oauthClient{}, false
	}
	payload, signature, ok := strings.Cut(strings.TrimPrefix(id, nativeClientPrefix), ".")
	if !ok || !hmac.Equal([]byte(signature), []byte(s.clientMAC("fitlog-native-client-v1", payload))) {
		return oauthClient{}, false
	}
	raw, err := base64.RawURLEncoding.DecodeString(payload)
	if err != nil {
		return oauthClient{}, false
	}
	var registration nativeRegistration
	if json.Unmarshal(raw, &registration) != nil || registration.Nonce == "" || len(registration.RedirectURIs) == 0 {
		return oauthClient{}, false
	}
	_, loopback := loopbackRedirect(registration.RedirectURIs[0])
	if !loopback {
		for _, callback := range registration.RedirectURIs {
			if !s.webCallbackAllowed(callback) {
				return oauthClient{}, false
			}
		}
	}
	client := oauthClient{name: registration.ClientName, hash: digest(id), redirectURIs: registration.RedirectURIs,
		authMethod: registration.AuthMethod, loopback: loopback, refresh: slices.Contains(registration.GrantTypes, "refresh_token")}
	switch registration.AuthMethod {
	case "none":
		client.public = true
	case "client_secret_basic", "client_secret_post":
		if loopback {
			return oauthClient{}, false
		}
		client.secret = s.clientMAC("fitlog-web-client-secret-v1", id)
	default:
		return oauthClient{}, false
	}
	return client, true
}

func (c oauthClient) acceptsSecret(secret string, basic bool) bool {
	// The static client historically supports either secret transport.
	if c.authMethod != "" && basic != (c.authMethod == "client_secret_basic") {
		return false
	}
	return !c.public && equal(secret, c.secret)
}

func (c oauthClient) allowsRedirect(raw string) bool {
	if !c.loopback {
		return slices.Contains(c.redirectURIs, raw)
	}
	requested, ok := loopbackRedirect(raw)
	if !ok {
		return false
	}
	for _, registered := range c.redirectURIs {
		candidate, valid := loopbackRedirect(registered)
		// RFC 8252 allows the native app to select a new listener port. Only
		// the port varies; scheme, IP literal, path and query must match exactly.
		if valid && requested == candidate {
			return true
		}
	}
	return false
}

func loopbackRedirect(raw string) (string, bool) {
	if len(raw) > 512 {
		return "", false
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "http" || u.User != nil || u.Opaque != "" || strings.Contains(raw, "#") || u.Path == "" {
		return "", false
	}
	host := u.Hostname()
	if host != "127.0.0.1" && host != "::1" {
		return "", false
	}
	if port := u.Port(); port != "" {
		number, err := strconv.Atoi(port)
		if err != nil || number < 1 || number > 65535 {
			return "", false
		}
	} else if strings.HasSuffix(u.Host, ":") {
		return "", false
	}
	canonicalHost := host
	if host == "::1" {
		canonicalHost = "[::1]"
	}
	authority := canonicalHost
	if u.Port() != "" {
		authority += ":" + u.Port()
	}
	if u.Host != authority {
		return "", false
	}
	// Remove precisely the authority port, retaining the original URI bytes.
	return "http://" + canonicalHost + strings.TrimPrefix(raw, "http://"+authority), true
}
