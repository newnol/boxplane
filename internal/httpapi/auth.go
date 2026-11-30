package httpapi

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
)

// Principal is resolved exclusively from a server-side bearer credential.
// Project IDs supplied in URLs are never treated as proof of membership.
type Principal struct {
	ActorID     string              `json:"actorId"`
	Role        string              `json:"role"`
	Projects    map[string]string   `json:"projects"`              // project ID -> member|operator
	Connections map[string][]string `json:"connections,omitempty"` // project ID -> granted connection IDs
}

type TokenStore map[string]Principal

func ParseTokenStore(raw string) (TokenStore, error) {
	if strings.TrimSpace(raw) == "" {
		return nil, errors.New("BOXPLANE_TOKENS is required")
	}
	var s TokenStore
	if err := json.Unmarshal([]byte(raw), &s); err != nil {
		return nil, err
	}
	if len(s) == 0 {
		return nil, errors.New("at least one bearer credential is required")
	}
	for token, p := range s {
		if token == "" || p.ActorID == "" {
			return nil, errors.New("each credential must map to an actorId")
		}
	}
	return s, nil
}

func (s TokenStore) Principal(r *http.Request) (Principal, bool) {
	h := strings.TrimSpace(r.Header.Get("Authorization"))
	if len(h) < 8 || !strings.EqualFold(h[:7], "Bearer ") {
		return Principal{}, false
	}
	p, ok := s[strings.TrimSpace(h[7:])]
	return p, ok
}

func (p Principal) CanProject(projectID string, operator bool) bool {
	role, ok := p.Projects[projectID]
	if !ok {
		return false
	}
	return !operator || role == "operator" || p.Role == "operator"
}
