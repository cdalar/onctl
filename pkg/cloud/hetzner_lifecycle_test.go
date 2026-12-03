//go:build contract

package cloud

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/hetznercloud/hcloud-go/v2/hcloud"
)

// fakeHetznerLifecycle is a Hetzner API that keeps state across calls,
// enough for Pause and the listings after it: one running server, web
// (id 3, primary IPv4 9), and one powered off outside onctl, off (id 4).
// Creating an image makes a snapshot with the labels it was given;
// deleting a server removes it. It returns the calls it got, as
// "METHOD path".
func fakeHetznerLifecycle(t *testing.T) (*ProviderHetzner, func() []string) {
	t.Helper()
	page := map[string]any{"pagination": map[string]any{"page": 1, "per_page": 50, "total_entries": 1, "last_page": 1}}
	server := func(id int, name, status string) map[string]any {
		return map[string]any{
			"id": id, "name": name, "status": status, "created": "2026-01-02T03:04:05Z",
			"server_type": map[string]any{"name": "cx22", "prices": []any{}},
			"location":    map[string]any{"name": "fsn1"},
			"public_net": map[string]any{
				"ipv4": map[string]any{"id": 9, "ip": "1.2.3.4"},
				"ipv6": map[string]any{"id": 0, "ip": "2a01::/64"},
			},
			"private_net": []any{},
		}
	}
	var mu sync.Mutex
	var calls []string
	servers := map[string]map[string]any{"web": server(3, "web", "running"), "off": server(4, "off", "off")}
	var images []map[string]any
	action := map[string]any{"id": 5, "status": "success", "progress": 100, "command": "create_image"}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		calls = append(calls, r.Method+" "+r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		q := r.URL.Query()
		var out any
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/servers":
			list := []any{}
			for name, s := range servers {
				if n := q.Get("name"); n == "" || n == name {
					list = append(list, s)
				}
			}
			out = map[string]any{"servers": list, "meta": page}
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/actions/create_image"):
			var body struct {
				Labels map[string]string `json:"labels"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			img := map[string]any{"id": 7 + len(images), "type": "snapshot", "status": "available", "created": "2026-01-03T03:04:05Z", "labels": body.Labels}
			images = append(images, img)
			out = map[string]any{"image": img, "action": action}
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/actions"):
			out = map[string]any{"actions": []any{action}, "action": action, "meta": page}
		case r.Method == http.MethodGet && r.URL.Path == "/images":
			list := []any{}
			key, value, _ := strings.Cut(q.Get("label_selector"), "=")
			for _, img := range images {
				if labels, _ := img["labels"].(map[string]string); labels[key] == value {
					list = append(list, img)
				}
			}
			out = map[string]any{"images": list, "meta": page}
		case r.URL.Path == "/primary_ips" || strings.HasPrefix(r.URL.Path, "/primary_ips/"):
			ip := map[string]any{"id": 9, "ip": "1.2.3.4", "type": "ipv4", "labels": map[string]string{labelOwner: "onctl", labelSnapshot: "web"}}
			out = map[string]any{"primary_ips": []any{ip}, "primary_ip": ip, "meta": page}
		case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/servers/"):
			for name, s := range servers {
				if r.URL.Path == "/servers/"+jsonNumber(s["id"]) {
					delete(servers, name)
				}
			}
			out = map[string]any{"action": action}
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_ = json.NewEncoder(w).Encode(out)
	}))
	t.Cleanup(srv.Close)
	p := &ProviderHetzner{Client: hcloud.NewClient(hcloud.WithToken("test"), hcloud.WithEndpoint(srv.URL), hcloud.WithPollOpts(hcloud.PollOpts{BackoffFunc: hcloud.ConstantBackoff(0)}))}
	return p, func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), calls...)
	}
}

func jsonNumber(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}
