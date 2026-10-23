package gateway

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/yetone/magpie/internal/provider"
)

func imageTaskField(v any, path string) any {
	for _, part := range strings.Split(path, ".") {
		obj, ok := v.(map[string]any)
		if !ok {
			return nil
		}
		v = obj[part]
	}
	return v
}

func imageTaskString(v any, path string) string {
	s, _ := imageTaskField(v, path).(string)
	return s
}

func imageTaskImages(v any, t *provider.ImageTask) []map[string]any {
	path := t.ResultPath
	if path == "" {
		path = "data"
	}
	items, ok := imageTaskField(v, path).([]any)
	if !ok {
		if s, ok := imageTaskField(v, path).(string); ok && s != "" {
			return []map[string]any{{"url": s}}
		}
		return nil
	}
	var images []map[string]any
	for _, item := range items {
		if t.ImagePath != "" {
			if s := imageTaskString(item, t.ImagePath); s != "" {
				images = append(images, map[string]any{"url": s})
			}
		} else if m, ok := item.(map[string]any); ok {
			images = append(images, m)
		}
	}
	return images
}

func imageTaskURL(base, template, id string, started any) (string, error) {
	if template == "" {
		return "", nil
	}
	if field, ok := strings.CutPrefix(template, "$."); ok {
		template = imageTaskString(started, field)
	}
	if template == "" {
		return "", nil
	}
	template = strings.ReplaceAll(template, "{id}", url.PathEscape(id))
	root, err := url.Parse(base)
	if err != nil {
		return "", err
	}
	u, err := url.Parse(template)
	if err != nil || u.User != nil || u.Fragment != "" || u.IsAbs() && (u.Scheme != root.Scheme || !strings.EqualFold(u.Host, root.Host)) || u.Host != "" && !u.IsAbs() || strings.HasPrefix(template, "//") {
		return "", fmt.Errorf("image task URL must stay at %s", root.Host)
	}
	if u.IsAbs() {
		return u.String(), nil
	}
	if strings.HasPrefix(template, "/") {
		return root.Scheme + "://" + root.Host + template, nil
	}
	return strings.TrimRight(base, "/") + "/" + template, nil
}

func (s *Server) imageTaskGet(ctx context.Context, p provider.Provider, target string) ([]byte, int, error) {
	client := *s.client
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return s.sendWithClient(ctx, &client, p, http.MethodGet, target, "", nil, true, nil)
}

func (s *Server) awaitImageTask(ctx context.Context, p provider.Provider, base string, body []byte) ([]byte, int, error) {
	t := p.ImageTask
	var started any
	if err := json.Unmarshal(body, &started); err != nil {
		return body, 200, nil
	}
	if images := imageTaskImages(started, t); len(images) > 0 {
		if (t.ResultPath == "" || t.ResultPath == "data") && t.ImagePath == "" {
			return body, 200, nil
		}
		result, _ := json.Marshal(map[string]any{"data": images, "usage": imageTaskField(started, "usage")})
		return result, 200, nil
	}
	id := imageTaskString(started, t.IDPath)
	if id == "" && !(strings.HasPrefix(t.StatusURL, "$.") && imageTaskString(started, strings.TrimPrefix(t.StatusURL, "$.")) != "") && !(strings.HasPrefix(t.ResultURL, "$.") && imageTaskString(started, strings.TrimPrefix(t.ResultURL, "$.")) != "") {
		return body, 200, nil
	}
	statusURL, err := imageTaskURL(base, t.StatusURL, id, started)
	if err != nil {
		return nil, 502, err
	}
	resultURL, err := imageTaskURL(base, t.ResultURL, id, started)
	if err != nil {
		return nil, 502, err
	}
	pollURL := statusURL
	if pollURL == "" {
		pollURL = resultURL
	}
	if pollURL == "" {
		return nil, 502, fmt.Errorf("%s returned an image task with no query URL", p.Name)
	}
	interval := time.Duration(t.Interval) * time.Second
	if interval == 0 {
		interval = 3 * time.Second
	}
	for {
		select {
		case <-ctx.Done():
			return nil, 504, fmt.Errorf("%s's image task didn't finish in %s", p.Name, givenTo(ctx, time.Now()))
		case <-time.After(interval):
		}
		b, code, err := s.imageTaskGet(ctx, p, pollURL)
		if err != nil {
			return nil, code, err
		}
		var reply any
		if err := json.Unmarshal(b, &reply); err != nil {
			return nil, 502, fmt.Errorf("%s's image task answer isn't JSON: %w", p.Name, err)
		}
		status := strings.ToLower(imageTaskString(reply, t.StatusPath))
		if status == "failed" || status == "failure" || status == "expired" || status == "canceled" || status == "cancelled" {
			return nil, 502, fmt.Errorf("%s's image task failed%s", p.Name, vendorSaid(vendorMessage(b)))
		}
		done := status == "completed" || status == "succeed" || status == "succeeded" || status == "success"
		if len(imageTaskImages(reply, t)) == 0 && done && resultURL != "" && resultURL != pollURL {
			b, code, err = s.imageTaskGet(ctx, p, resultURL)
			if err != nil {
				return nil, code, err
			}
			if err := json.Unmarshal(b, &reply); err != nil {
				return nil, 502, fmt.Errorf("%s's image result isn't JSON: %w", p.Name, err)
			}
		}
		if images := imageTaskImages(reply, t); len(images) > 0 {
			result, _ := json.Marshal(map[string]any{"data": images, "usage": imageTaskField(reply, "usage")})
			return result, 200, nil
		}
		if done {
			return nil, 502, fmt.Errorf("%s's image task finished with no image%s", p.Name, vendorSaid(vendorMessage(b)))
		}
	}
}
