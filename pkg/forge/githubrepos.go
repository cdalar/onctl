package forge

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

// Me is the user GitHub is spoken to as.
func (g *GitHub) Me(ctx context.Context) (string, error) {
	raw, err := g.do(ctx, http.MethodGet, g.API+"/user", nil)
	if err != nil {
		return "", err
	}
	var u struct {
		Login string `json:"login"`
	}
	if err := json.Unmarshal(raw, &u); err != nil || u.Login == "" {
		return "", fmt.Errorf("reading who GitHub says you are: %v", err)
	}
	return u.Login, nil
}

// CreateRepo creates owner/name, private, with a first commit (a README),
// under the user when owner is them (Me), else under the organization
// owner.
func (g *GitHub) CreateRepo(ctx context.Context, owner, name, description string) error {
	if _, _, err := splitRepo(owner + "/" + name); err != nil {
		return err
	}
	me, err := g.Me(ctx)
	if err != nil {
		return err
	}
	where := fmt.Sprintf("%s/orgs/%s/repos", g.API, url.PathEscape(owner))
	if strings.EqualFold(owner, me) {
		where = g.API + "/user/repos"
	}
	req, _ := json.Marshal(map[string]any{"name": name, "description": description, "private": true, "auto_init": true})
	_, err = g.do(ctx, http.MethodPost, where, req)
	return err
}
